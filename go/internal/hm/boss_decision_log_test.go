package hm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// writeBossEvent appends one event at ts to the runner's event log.
func writeBossEvent(t *testing.T, r *Runner, ts time.Time, kind, task string, data map[string]any) {
	t.Helper()
	b, err := json.Marshal(Event{TS: ts.Format(time.RFC3339), Event: kind, TaskID: task, Harness: Harness, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(r.Log.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	fh, err := os.OpenFile(r.Log.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	if _, err := fh.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
}

// writeBossDecisions writes one boss gate retry and one boss budget raise at at, plus the same decisions taken on the
// owner's words, which are not the boss's own.
func writeBossDecisions(t *testing.T, r *Runner, at time.Time) {
	t.Helper()
	writeBossEvent(t, r, at, "ci_gate.boss_retry", "T-0101", map[string]any{"head": "abcdef1234567890", "by": BossName, "reason": "zz-test runner flake"})
	writeBossEvent(t, r, at.Add(time.Minute), "task.budget", "T-0102", map[string]any{"usd": 12.5, "task_budget_usd": 8.0, "by": BossName, "reason": "zz-test big refactor"})
	writeBossEvent(t, r, at.Add(2*time.Minute), "ci_gate.owner_retry", "T-0201", map[string]any{"head": "1111111", "by": ownerViaBoss, "sha256": "x"})
	writeBossEvent(t, r, at.Add(3*time.Minute), "task.budget", "T-0202", map[string]any{"usd": 30.0, "by": ownerViaBoss, "sha256": "x"})
	writeBossEvent(t, r, at.Add(4*time.Minute), "task.budget", "T-0203", map[string]any{"usd": 40.0, "by": "owner"})
}

func TestDigestListsBossDecisions(t *testing.T) {
	r, _, _ := plannerRunner(t, "")
	day := time.Date(2026, 11, 24, 0, 0, 0, 0, time.Now().Location())
	d, err := r.BuildDigest(day.Add(15 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if md := d.Markdown(time.Now()); !strings.Contains(md, "## Boss decisions (0)\nnone\n") {
		t.Fatalf("an empty day does not say none:\n%s", md)
	}
	writeBossDecisions(t, r, day.Add(10*time.Hour))
	writeBossEvent(t, r, day.Add(-time.Hour), "task.budget", "T-0190", map[string]any{"usd": 9.0, "by": BossName, "reason": "day before"})
	d, err = r.BuildDigest(day.Add(15 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Boss) != 2 {
		t.Fatalf("boss decisions of the day: %+v", d.Boss)
	}
	md := d.Markdown(time.Now())
	for _, want := range []string{"## Boss decisions (2)",
		"boss gate retry T-0101 at abcdef1: zz-test runner flake; to reverse before it merges: `hivemill run stop T-0101`, then `hivemill task cancel T-0101` (closes its PR) or `hivemill task update T-0101 --reserve 'WHY'`",
		"boss budget T-0102 $12.50: zz-test big refactor; to reverse before it merges (a budget only rises): `hivemill run stop T-0102`, then `hivemill task cancel T-0102` (closes its PR) or `hivemill task update T-0102 --reserve 'WHY'`"} {
		if !strings.Contains(md, want) {
			t.Errorf("digest lacks %q:\n%s", want, md)
		}
	}
	for _, not := range []string{"T-0190", "T-0201", "T-0202", "T-0203"} {
		if strings.Contains(md, not) {
			t.Errorf("digest lists %s:\n%s", not, md)
		}
	}
}

func TestBriefListsBossDecisions(t *testing.T) {
	r, _, _ := bossRunner(t)
	now := time.Now()
	writeBossEvent(t, r, now.Add(-30*time.Hour), "ci_gate.boss_retry", "T-0190", map[string]any{"head": "0000000", "by": BossName, "reason": "too old"})
	writeBossDecisions(t, r, now.Add(-2*time.Hour))
	got := strings.Join(r.Brief(now), "\n")
	for _, want := range []string{
		"boss gate retry T-0101 at abcdef1: zz-test runner flake; to reverse before it merges: `hivemill run stop T-0101`",
		"boss budget T-0102 $12.50: zz-test big refactor; to reverse before it merges (a budget only rises): `hivemill run stop T-0102`"} {
		if !strings.Contains(got, want) {
			t.Errorf("brief lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"T-0190", "T-0201", "T-0202", "T-0203"} {
		if strings.Contains(got, not) {
			t.Errorf("brief lists %s:\n%s", not, got)
		}
	}
}

func TestBossDecisionsExcludeOwnerWords(t *testing.T) {
	r, _, _ := plannerRunner(t, "")
	now := time.Now()
	writeBossDecisions(t, r, now.Add(-time.Hour))
	got, err := r.BossDecisions(now.Add(-2 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("decisions: %+v", got)
	}
	if g := got[0]; g.Task != "T-0101" || g.Kind != "gate retry" || g.Head != "abcdef1234567890" || g.Reason != "zz-test runner flake" {
		t.Errorf("gate retry: %+v", g)
	}
	if g := got[1]; g.Task != "T-0102" || g.Kind != "budget" || g.USD != 12.5 || g.Reason != "zz-test big refactor" {
		t.Errorf("budget: %+v", g)
	}
	for _, g := range got {
		if strings.HasPrefix(g.Task, "T-02") {
			t.Errorf("a decision on the owner's words is listed: %+v", g)
		}
	}
	if later, _ := r.BossDecisions(now); len(later) != 0 {
		t.Errorf("decisions since now: %+v", later)
	}
}

// TestBossDecisionsReadTheLogTail: a log larger than the first window still yields every decision since the time, and
// none from before it.
func TestBossDecisionsReadTheLogTail(t *testing.T) {
	r, _, _ := plannerRunner(t, "")
	now := time.Now()
	writeBossEvent(t, r, now.Add(-72*time.Hour), "task.budget", "T-0190", map[string]any{"usd": 9.0, "by": BossName, "reason": "too old"})
	pad := strings.Repeat("x", 4096)
	for i := 0; i < 600; i++ { // about 2.5 MiB before the window opens
		writeBossEvent(t, r, now.Add(-48*time.Hour), "task.dispatched", "T-0300", map[string]any{"pad": pad})
	}
	writeBossDecisions(t, r, now.Add(-time.Hour))
	for i := 0; i < 400; i++ { // about 1.6 MiB inside the window, after the decisions
		writeBossEvent(t, r, now.Add(-time.Minute), "task.dispatched", "T-0301", map[string]any{"pad": pad})
	}
	got, err := r.BossDecisions(now.Add(-24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Task != "T-0101" || got[1].Task != "T-0102" {
		t.Fatalf("decisions: %+v", got)
	}
	if all, _ := r.BossDecisions(time.Time{}); len(all) != 3 || all[0].Task != "T-0190" {
		t.Fatalf("decisions since the start: %+v", all)
	}
}

func TestBossDecisionsWindowOlderNeedsManyOldLines(t *testing.T) {
	now := time.Now()
	line := func(at time.Time) string {
		return fmt.Sprintf(`{"ts":%q,"event":"task.dispatched","task":"T-0300"}`, at.UTC().Format(time.RFC3339)) + "\n"
	}
	cutoff := now.Add(-25 * time.Hour)
	skewed := line(now.Add(-72*time.Hour)) + line(now.Add(-time.Hour)) + line(now.Add(-time.Hour))
	if windowOlder([]byte(skewed), cutoff) {
		t.Fatal("one old line among recent ones ended the scan")
	}
	old := strings.Repeat(line(now.Add(-72*time.Hour)), 40) + line(now.Add(-time.Hour))
	if !windowOlder([]byte(old), cutoff) {
		t.Fatal("32 old lines did not end the scan")
	}
}

func TestBriefDeltaShowsCutLinesLater(t *testing.T) {
	r, _, _ := bossRunner(t)
	now := time.Now()
	r.BriefDelta(now) // the cursor starts at the quiet brief
	for i := 0; i < 8; i++ {
		writeBossEvent(t, r, now.Add(-time.Hour), "task.budget", fmt.Sprintf("T-04%02d", i),
			map[string]any{"usd": 10.0, "by": BossName, "reason": strings.Repeat("zz-test long reason ", 5)})
	}
	shown := map[string]bool{}
	first := r.BriefDelta(now)
	if !strings.Contains(first, " more (") {
		t.Fatalf("8 decisions fit under the cap; the test needs longer lines:\n%s", first)
	}
	for delta, round := first, 0; round < 4; delta, round = r.BriefDelta(now), round+1 {
		for i := 0; i < 8; i++ {
			if task := fmt.Sprintf("T-04%02d", i); strings.Contains(delta, "budget "+task+" ") {
				shown[task] = true
			}
		}
	}
	if len(shown) != 8 {
		t.Fatalf("deltas showed %d of 8 boss decisions: %v", len(shown), shown)
	}
}

func TestBriefTextCutsAnOverlongFirstLine(t *testing.T) {
	long := strings.Repeat("é", briefMax)
	got := BriefText([]string{long, strings.Repeat("n", 100)})
	if !strings.HasSuffix(got, "…\n+1 more (`hivemill brief`, `hivemill ask list`)") || len(got) > briefMax || !utf8.ValidString(got) {
		t.Fatalf("brief of an overlong line (%d chars): %q…", len(got), got[:40])
	}
	if briefFit([]string{long, strings.Repeat("n", 100)}) != 1 {
		t.Fatal("the overlong first line does not count as shown")
	}
}
