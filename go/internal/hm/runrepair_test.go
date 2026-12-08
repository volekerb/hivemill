package hm

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const repairTime = "2026-01-02T03:04:05Z"

func repairFixture(t *testing.T) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s := testRunner(t, "owner")
	s.Now = func() time.Time { at, _ := time.Parse(time.RFC3339, repairTime); return at }
	run := &Run{Task: "T-0001", Goal: "G-001", Project: "www", Repo: "zz-test/www", Base: "main", Branch: "factory/t-0001",
		State: Gated, Round: 2, Dispatched: "2026-01-01T00:00:00Z", PRURL: "https://github.com/zz-test/www/pull/41", LastBlock: strings.Repeat("damaged-tail-", 20)}
	if err := s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	if err := s.TaskPR(run.Task, run.PRURL, ""); err != nil {
		t.Fatal(err)
	}
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if len(args) < 3 || args[0] != "pr" || args[1] != "view" || args[2] != run.PRURL {
			t.Fatalf("repair performed an unexpected GitHub action: %v", args)
		}
		return 1, "", "unavailable"
	}
	return r, s, run
}

func damageRepairRow(t *testing.T, s *SQLite, run *Run) []byte {
	t.Helper()
	b, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	i := bytes.Index(b, []byte("damaged-tail-"))
	if i < 0 {
		t.Fatal("missing damage marker")
	}
	clear(b[i:])
	if _, err := s.db.Exec("UPDATE hm_runs SET data=?,updated=? WHERE task=?", string(b), strings.Repeat("\x00", len(repairTime)), run.Task); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRunRepairZeroedDatabaseBytes(t *testing.T) {
	r, s, run := repairFixture(t)
	row, err := s.damagedRun(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Reproduce damage below SQLite: overwrite the TEXT cell's suffix and updated
	// bytes in the closed DB, keeping its record lengths and page structure intact.
	path := r.Env.DBPath()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(b, []byte(row.data)) != 1 {
		t.Fatal("fixture must have one inline run cell")
	}
	start := bytes.Index(b, []byte(row.data))
	cut := strings.Index(row.data, "damaged-tail-")
	end := start + len(row.data)
	if cut < 0 || !bytes.Equal(b[end:end+len(row.updated)], []byte(row.updated)) {
		t.Fatal("fixture cell layout differs")
	}
	clear(b[start+cut : end+len(row.updated)])
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err = OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r.Store = s
	s.Now = func() time.Time { at, _ := time.Parse(time.RFC3339, repairTime); return at }
	if _, err := s.Run(run.Task); err == nil {
		t.Fatal("zeroed row unexpectedly decoded")
	}
	before, err := s.damagedRun(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	result, err := r.RepairRun(run.Task, false)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(result.Evidence, "data.bin"))
	if err != nil || !bytes.Equal(saved, []byte(before.data)) {
		t.Fatal("exact damaged bytes were not preserved", err)
	}
	for _, path := range []string{result.Evidence, filepath.Join(result.Evidence, "data.bin"), filepath.Join(result.Evidence, "row.json")} {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm()&0o077 != 0 {
			t.Fatal("repair evidence is not private", err)
		}
	}
	got, err := s.Run(run.Task)
	if err != nil || got.State != Failed || !got.RepairPending || got.FailReason != repairedRunReason || got.Round != 2 || got.PRURL != run.PRURL || got.LastBlock != "" {
		t.Fatal("complete fields were not safely recovered", err)
	}
	if again, err := r.RepairRun(run.Task, false); !errors.Is(err, ErrRefused) || again != nil {
		t.Fatal("already-decoded row was repaired twice", err)
	}
	rows, _ := filepath.Glob(filepath.Join(r.atticDir(), "run-repair-*"))
	if len(rows) != 1 {
		t.Fatal("a second attempt created more evidence", len(rows))
	}
	events, err := r.Log.Read()
	if err != nil || len(events) != 1 || events[0].Event != "run.repaired" {
		t.Fatal("missing or duplicate repair event", events, err)
	}
}

func TestRunRepairDryRunAndLocks(t *testing.T) {
	r, s, run := repairFixture(t)
	bad := damageRepairRow(t, s, run)
	for _, name := range []string{"daemon", "pass", "pass-www", "dispatch", run.Task} {
		l := r.lock(name, false)
		if l == nil {
			t.Fatal("fixture lock", name)
		}
		for _, dry := range []bool{false, true} {
			if _, err := r.RepairRun(run.Task, dry); !errors.Is(err, ErrRefused) {
				t.Errorf("repair with %s held, dry=%v: %v", name, dry, err)
			}
		}
		l.Close()
	}
	writeForeignLock(t, r, time.Minute)
	if _, err := r.RepairRun(run.Task, true); !errors.Is(err, ErrRefused) {
		t.Fatal("fresh foreign daemon was not refused", err)
	}
	if err := os.Remove(r.Env.DaemonLockPath()); err != nil {
		t.Fatal(err)
	}
	result, err := r.RepairRun(run.Task, true)
	if err != nil || result.State != Failed || !result.DryRun || result.Evidence != "" {
		t.Fatal(result, err)
	}
	row, err := s.damagedRun(run.Task)
	if err != nil || !bytes.Equal([]byte(row.data), bad) {
		t.Fatal("dry run changed the damaged row", err)
	}
	if _, err := os.Stat(r.atticDir()); !os.IsNotExist(err) {
		t.Fatal("dry run created repair evidence", err)
	}
	events, _ := r.Log.Read()
	task, _ := s.Task(run.Task)
	if len(events) != 0 || task.Status != "in_progress" {
		t.Fatal("dry run changed events or task status")
	}
}

func TestRunRepairConfirmedMergeOnlyRecordsBookkeeping(t *testing.T) {
	r, s, run := repairFixture(t)
	damageRepairRow(t, s, run)
	r.Tools.HC = func(...string) (int, string, string) { t.Fatal("repair touched sessions"); return 1, "", "" }
	r.Tools.Git = func(string, ...string) (int, string, string) { t.Fatal("repair ran git or proofs"); return 1, "", "" }
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if len(args) < 3 || args[0] != "pr" || args[1] != "view" {
			t.Fatalf("repair changed GitHub: %v", args)
		}
		return 0, `{"number":41,"state":"MERGED","isCrossRepository":false,"headRefName":"factory/t-0001","url":"https://github.com/zz-test/www/pull/41","mergeCommit":{"oid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"mergedAt":"2026-01-02T01:00:00Z"}`, ""
	}
	result, err := r.RepairRun(run.Task, false)
	if err != nil || result.State != Merged {
		t.Fatal(result, err)
	}
	got, err := s.Run(run.Task)
	if err != nil {
		t.Fatal(err)
	}
	ended, timeErr := time.Parse(time.RFC3339, got.Ended)
	if timeErr != nil || got.Outcome != "merged" || got.MergeSHA != strings.Repeat("b", 40) || got.Merged != "2026-01-02T01:00:00Z" || !ended.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || got.RepairPending {
		t.Fatalf("merged fields differ from finish: outcome=%q sha=%q merged=%q ended=%q pending=%v error=%v", got.Outcome, got.MergeSHA, got.Merged, got.Ended, got.RepairPending, err)
	}
	task, _ := s.Task(run.Task)
	if task.Status != "done" || s.LastEvent(run.Task, "merged") == "" {
		t.Fatal("missing merged task bookkeeping")
	}
	events, _ := r.Log.Read()
	if len(events) != 2 || events[0].Event != "run.repaired" || events[1].Event != "pr.merged" {
		t.Fatal("merge events", events)
	}
}

func TestRunRepairKeepsAskAndPRUntilOwnerRetry(t *testing.T) {
	r, s, run := repairFixture(t)
	run.TierApproved = strings.Repeat("a", 40)
	damageRepairRow(t, s, run)
	id, _, err := s.AddAsk(Ask{Task: run.Task, Project: "www", Ref: "held:T-0001:2", Question: "Owner decision?"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.saveRetry(run.Task, retryMark{Of: run.Dispatched, N: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RepairRun(run.Task, false); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Ask(id)
	if a.Status != "open" || a.Answer != "" || a.ApprovedHead != "" {
		t.Fatal("repair answered or withdrew the open question")
	}
	got, _ := s.Run(run.Task)
	if got.TierApproved != "" {
		t.Fatal("repair retained an approval")
	}
	r.Tools.GH = func(string, ...string) (int, string, string) {
		t.Fatal("pending repair closed or changed its PR")
		return 1, "", ""
	}
	got.Ended = "2025-01-01T00:00:00Z"
	if err := s.PutRun(got); err != nil {
		t.Fatal(err)
	}
	r.sweepPRs()
	if err := s.TaskStatus(run.Task, "todo", ""); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(run.Task); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "was repaired") {
		t.Fatal("a task-status change bypassed owner retry", err)
	}
	if err := s.TaskStatus(run.Task, "blocked", "owner"); err != nil {
		t.Fatal(err)
	}
	r.Env.Actor = "planner"
	r.Tools.GH = func(_ string, args ...string) (int, string, string) { // retry first reads whether the PR merged
		if len(args) < 2 || args[0] != "pr" || (args[1] != "list" && args[1] != "view") {
			t.Fatalf("refused retry changed GitHub: %v", args)
		}
		if args[1] == "list" {
			return 0, "", ""
		}
		return 0, `{"number":1,"state":"OPEN"}`, ""
	}
	if _, err := r.Retry(run.Task, ""); !errors.Is(err, ErrRefused) {
		t.Fatal("planner retried repaired run", err)
	}
	r.Env.Actor = "owner"
	r.Tools.GH = func(_ string, args ...string) (int, string, string) {
		if len(args) < 2 || args[0] != "pr" || (args[1] != "list" && args[1] != "view") {
			t.Fatalf("owner retry changed GitHub: %v", args)
		}
		if args[1] == "view" {
			return 0, `{"number":1,"state":"CLOSED"}`, ""
		}
		return 0, "CLOSED", ""
	}
	if _, err := r.Retry(run.Task, ""); !errors.Is(err, ErrRefused) {
		t.Fatal("owner retry would recreate a closed PR", err)
	}
	r.Tools.GH = func(string, ...string) (int, string, string) { return 0, "OPEN", "" }
	if _, err := r.Retry(run.Task, "inspect the recovered prefix"); err != nil {
		t.Fatal("owner could not retry in place", err)
	}
	got, _ = s.Run(run.Task)
	task, _ := s.Task(run.Task)
	if got.RepairPending || task.Status != "todo" || got.PRURL != run.PRURL || got.Branch != run.Branch {
		t.Fatal("owner retry did not retain the same branch and PR")
	}
}

func TestRunRepairRefusalsPreserveEvidence(t *testing.T) {
	for _, data := range []string{`null`, `{"Task":"T-0002","State":"ci","History":[`, `{"Task":"T-0001","Round":"bad"}`, `{"Task":"T-0001","Task":"T-0001","History":[`} {
		r, s, run := repairFixture(t)
		if _, err := s.db.Exec("UPDATE hm_runs SET data=? WHERE task=?", data, run.Task); err != nil {
			t.Fatal(err)
		}
		if _, err := r.RepairRun(run.Task, false); !errors.Is(err, ErrRefused) {
			t.Fatalf("unsafe prefix accepted: %v", err)
		}
		row, _ := s.damagedRun(run.Task)
		if row.data != data {
			t.Fatal("refusal altered evidence")
		}
	}
	r, s, run := repairFixture(t)
	bad := damageRepairRow(t, s, run)
	if err := os.MkdirAll(r.Env.StateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.atticDir(), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.RepairRun(run.Task, false); err == nil {
		t.Fatal("repair continued without preserving original bytes")
	}
	row, _ := s.damagedRun(run.Task)
	if !bytes.Equal([]byte(row.data), bad) {
		t.Fatal("evidence failure changed the run")
	}
}
