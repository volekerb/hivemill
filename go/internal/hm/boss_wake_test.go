package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	bossScreenEmpty = "✻ Worked for 7s\n" +
		"──────────────────────────────────────────────\n" +
		"❯ \n" +
		"──────────────────────────────────────────────\n" +
		"  Opus 5.5  boss  ·  ctx 48% left\n" +
		"  ⏵⏵ auto mode on (shift+tab to cycle)\n"
	bossScreenDraft = "──────────────────────────────────────────────\n" +
		"❯ approve 12, and also\n" +
		"──────────────────────────────────────────────\n"
	bossScreenDialog = "  ❯ 1. What's on main now (Recommended)\n    2. Open PRs too\n" +
		"  ↑/↓ to navigate · Enter to select · Esc to cancel\n"
)

// wakeRunner is bossRunner with the boss terminal live and idle at an empty input line.
func wakeRunner(t *testing.T) (*Runner, *SQLite, *fakeHC) {
	t.Helper()
	r, s, f := bossRunner(t)
	f.terms = []Terminal{{Name: BossName, State: "live", Agent: "claude-code", Status: "idle"}}
	f.screens = map[string]string{BossName: bossScreenEmpty}
	return r, s, f
}

// bossSends are the texts typed into the boss.
func bossSends(f *fakeHC) []string {
	var out []string
	for _, c := range f.calls {
		if c[0] == "send" && slices.Contains(c, BossName) {
			out = append(out, c[len(c)-1])
			if slices.Contains(c, "--force") {
				panic("a boss wake used --force")
			}
		}
	}
	return out
}

func addAsk(t *testing.T, r *Runner, q string) int64 {
	t.Helper()
	actor := r.Env.Actor
	r.Env.Actor = "runner"
	defer func() { r.Env.Actor = actor }()
	id, err := r.AskAdd(Ask{Project: "www", Question: q})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBossWakeDedupeAndBatch(t *testing.T) {
	r, s, f := wakeRunner(t)
	now := time.Unix(1_800_000_000, 0)
	a1 := addAsk(t, r, "which colour?")
	a2 := addAsk(t, r, "which font?")
	_ = s.PutRun(&Run{Task: "T-0003", Goal: "G-001", Project: "www", State: Held, JudgeHead: "abc123",
		MergeHold: "tier T3: the owner merges"})
	if !r.BossWake(now) {
		t.Fatalf("no wake for the backlog: pending %q", s.Meta("boss_wake_pending"))
	}
	sent := bossSends(f)
	if len(sent) != 1 {
		t.Fatalf("one note for all items, got %q", sent)
	}
	note := sent[0]
	for _, want := range []string{BossWakeMarker, fmt.Sprintf("#%d,#%d", a1, a2), "T-0003", "--reason", "owner-only"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q: %q", want, note)
		}
	}
	if strings.Contains(note, "colour") || strings.Contains(note, "font") {
		t.Errorf("the note carries question text: %q", note)
	}
	// delivered, not yet acked: no repeat inside the ack window, gap or no gap
	if r.BossWake(now.Add(10 * time.Minute)) {
		t.Fatal("an unacked item was typed again inside the ack window")
	}
	// the hook sees the note: acked, never again
	bossPrompt(t, r, "sid-1", note, now.Add(11*time.Minute))
	if r.BossWake(now.Add(time.Hour)) || len(bossSends(f)) != 1 {
		t.Fatalf("an acked item was typed again: %q", bossSends(f))
	}
	// a new ask is news: only it goes out, after the gap
	a3 := addAsk(t, r, "which logo?")
	if !r.BossWake(now.Add(time.Hour + time.Minute)) {
		t.Fatal("no wake for a new ask")
	}
	last := bossSends(f)[1]
	if !strings.Contains(last, fmt.Sprintf("#%d", a3)) || strings.Contains(last, fmt.Sprintf("#%d", a1)) || strings.Contains(last, "T-0003") {
		t.Fatalf("second note: %q", last)
	}
	// rate limit: a new item inside the gap waits
	addAsk(t, r, "which slogan?")
	if r.BossWake(now.Add(time.Hour + 2*time.Minute)) {
		t.Fatal("woke inside the gap")
	}
	if !strings.Contains(s.Meta("boss_wake_pending"), "next note after") {
		t.Fatalf("pending: %q", s.Meta("boss_wake_pending"))
	}
	// a held run at a new head is a new hold
	bossPrompt(t, r, "sid-1", last, now.Add(time.Hour+3*time.Minute))
	_ = s.PutRun(&Run{Task: "T-0003", Goal: "G-001", Project: "www", State: Held, JudgeHead: "def456",
		MergeHold: "tier T3: the owner merges"})
	if !r.BossWake(now.Add(2*time.Hour)) || !strings.Contains(bossSends(f)[2], "T-0003") {
		t.Fatalf("no note for the new head: %q", bossSends(f))
	}
}

func TestBossWakeRedelivers(t *testing.T) {
	r, s, f := wakeRunner(t)
	now := time.Unix(1_800_000_000, 0)
	id := addAsk(t, r, "which colour?")
	for i := 0; i < bossWakeMaxAttempts; i++ {
		at := now.Add(time.Duration(i) * (bossWakeAck + time.Minute))
		if !r.BossWake(at) {
			t.Fatalf("delivery %d did not go out: %q", i+1, s.Meta("boss_wake_pending"))
		}
	}
	if r.BossWake(now.Add(time.Duration(bossWakeMaxAttempts) * (bossWakeAck + time.Minute))) {
		t.Fatal("typed past the attempt limit")
	}
	if n := len(bossSends(f)); n != bossWakeMaxAttempts {
		t.Fatalf("%d sends", n)
	}
	// a new boss session has not seen any note: the open item goes out again
	if err := r.noteBossSession("sid-2"); err != nil {
		t.Fatal(err)
	}
	if !r.BossWake(now.Add(10 * time.Hour)) {
		t.Fatal("no redelivery to a new session")
	}
	// an answered ask is no longer an item: its row closes and nothing is typed
	if err := s.CloseAsk(id, "answered", "blue", BossName); err != nil {
		t.Fatal(err)
	}
	if r.BossWake(now.Add(20 * time.Hour)) {
		t.Fatal("woke for an answered ask")
	}
	if work, _ := s.openBossWork(); len(work) != 0 {
		t.Fatalf("open rows after the answer: %+v", work)
	}
	// the hook of a session that is not the current one acks nothing
	addAsk(t, r, "which font?")
	if !r.BossWake(now.Add(21 * time.Hour)) {
		t.Fatal("no wake")
	}
	note := bossSends(f)[len(bossSends(f))-1]
	bossPrompt(t, r, "sid-old", note, now.Add(21*time.Hour+time.Minute))
	if !r.BossWake(now.Add(21*time.Hour + bossWakeAck + 2*time.Minute)) {
		t.Fatal("an ack from another session counted")
	}
}

func TestBossWakeIdleOnly(t *testing.T) {
	r, s, f := wakeRunner(t)
	now := time.Unix(1_800_000_000, 0)
	addAsk(t, r, "which colour?")
	for _, c := range []struct {
		name, status, screen string
		agent                string
	}{
		{"turn in progress", "working", bossScreenEmpty, "claude-code"},
		{"dialog open", "blocked", bossScreenDialog, "claude-code"},
		{"idle with a dialog on screen", "idle", bossScreenDialog, "claude-code"},
		{"owner mid-typing", "idle", bossScreenDraft, "claude-code"},
		{"screen unreadable", "idle", "", "claude-code"},
		{"not claude", "idle", bossScreenEmpty, "zsh"},
	} {
		f.terms = []Terminal{{Name: BossName, State: "live", Agent: c.agent, Status: c.status}}
		f.screens[BossName] = c.screen
		if r.BossWake(now) {
			t.Errorf("%s: woke the boss", c.name)
		}
		if s.Meta("boss_wake_pending") == "" {
			t.Errorf("%s: no pending reason", c.name)
		}
	}
	f.terms = nil // no boss terminal
	if r.BossWake(now) {
		t.Error("woke a missing boss")
	}
	if n := len(bossSends(f)); n != 0 {
		t.Fatalf("typed into a busy boss: %d", n)
	}
	f.terms = []Terminal{{Name: BossName, State: "live", Agent: "claude-code", Status: "done"}}
	f.screens[BossName] = bossScreenEmpty
	if !r.BossWake(now) {
		t.Fatalf("an idle boss with an empty input line was not woken: %q", s.Meta("boss_wake_pending"))
	}
	if !BossInputEmpty("╭──────────────────╮\n│ >                │\n╰──────────────────╯\n") {
		t.Error("the boxed empty input line is not empty")
	}
	if BossInputEmpty("──────────────────\n❯ line one\n  line two\n──────────────────\n") {
		t.Error("a two-line draft reads as empty")
	}
	labeled := "────────────────────────────── boss ─\n❯\u00a0\n──────────────────────────────────────\n  Opus  boss\n"
	if !BossInputEmpty(labeled) {
		t.Error("an empty input line under a rule labeled with the session name is not empty")
	}
	if BossInputEmpty(strings.Replace(labeled, "❯\u00a0", "❯ approve 12", 1)) {
		t.Error("a draft under a labeled rule reads as empty")
	}
	if isRule("── a ── b ──────────────") || isRule("boss ──────────────") || isRule("──────────── "+strings.Repeat("x", 41)+" ─") {
		t.Error("a line with two labels, a leading label or a long label reads as a rule")
	}
}

func TestBossWakeOffSwitch(t *testing.T) {
	r, s, f := wakeRunner(t)
	now := time.Unix(1_800_000_000, 0)
	addAsk(t, r, "which colour?")
	if Defaults["boss_wake"] != "on" {
		t.Fatalf("default %q", Defaults["boss_wake"])
	}
	if !BossConfigReserved("boss_wake") {
		t.Fatal("boss_wake is not owner-reserved")
	}
	if err := s.SetCfg("boss_wake", "sometimes"); err == nil {
		t.Fatal("boss_wake took a value other than on or off")
	}
	if err := s.SetCfg("boss_wake", "off"); err != nil {
		t.Fatal(err)
	}
	if r.BossWake(now) || f.count("send") != 0 || f.count("read") != 0 {
		t.Fatalf("boss_wake off still woke or read the boss: %v", f.calls)
	}
	_ = s.SetCfg("boss_wake", "on")
	_ = s.SetMeta("boss", "off")
	if r.BossWake(now) || f.count("send") != 0 {
		t.Fatal("a stopped boss was woken")
	}
	_ = s.SetMeta("boss", "on")
	if !r.BossWake(now) {
		t.Fatal("boss_wake on: no wake")
	}
}

// The wake note is the daemon's: it never becomes owner words, whether typed alone or pasted into an owner's draft.
func TestBossWakeNeverOwnerWords(t *testing.T) {
	r, s, f := wakeRunner(t)
	now := time.Unix(1_800_000_000, 0)
	for i := 0; i < 25; i++ {
		addAsk(t, r, fmt.Sprintf("question %d", i))
	}
	_ = s.PutRun(&Run{Task: "T-0003", Goal: "G-001", Project: "www", State: Held, JudgeHead: "abc123",
		MergeHold: "tier T3: the owner merges"})
	if !r.BossWake(now) {
		t.Fatal("no wake")
	}
	note := bossSends(f)[0]
	if !strings.Contains(note, "more in the next note") {
		t.Fatalf("25 items not cut: %q", note)
	}
	if ownerWordsApprove(note) || ownerApproveRe.MatchString(note) || approvalRe.MatchString(note) {
		t.Fatalf("the note holds an approving word: %q", note)
	}
	said := func() []string {
		var out []string
		for _, x := range r.ownerSaid() {
			out = append(out, x.Text)
		}
		return out
	}
	bossPrompt(t, r, "sid-1", "hold 7, it needs a test", now) // a real owner prompt is recorded
	before := s.Meta("boss_said")
	if len(said()) != 1 {
		t.Fatalf("owner prompt not recorded: %q", said())
	}
	at := now.Add(time.Minute)
	for _, p := range []string{
		note,                              // the note alone
		"approve 12 and merge it " + note, // pasted into an owner's draft
		note + " approve 12, merge it",    // or the owner typed after it
		strings.ToUpper(strings.ReplaceAll(note, " ", "\n  ")), // re-wrapped, other case
	} {
		ctx := bossPrompt(t, r, "sid-1", p, at)
		if !strings.Contains(ctx, "daemon wake note, not the owner's words") {
			t.Errorf("no daemon-wake note in the context for %q: %q", p, ctx)
		}
		if s.Meta("boss_said") != before {
			t.Fatalf("a prompt holding the wake note was recorded as owner words: %q", said())
		}
		for _, q := range []string{p, note, "approve 12 and merge it", "Settle those within your authority", BossWakeMarker} {
			if err := r.AcceptOwnerWords(q, at); err == nil || !errors.Is(err, ErrRefused) {
				t.Errorf("--owner-words %q accepted after a wake prompt", q)
			}
		}
	}
	// a stored record that holds the marker (an older binary, a hand edit) is never quotable either
	b, _ := json.Marshal(append(r.ownerSaid(), ownerSaid{SID: "sid-1", TS: at.UTC().Format(time.RFC3339), Text: "approve 12 " + note}))
	_ = s.SetMeta("boss_said", string(b))
	if err := r.AcceptOwnerWords("approve 12", at); err == nil {
		t.Fatal("a stored record holding the wake note was quotable")
	}
	if err := r.AcceptOwnerWords("hold 7, it needs a test", at); err != nil {
		t.Fatalf("the owner's own prompt is no longer quotable: %v", err)
	}
	// the only typed path into the boss refuses anything that is not a wake note
	for _, text := range []string{"approve 12", "x " + BossWakeMarker, BossWakeMarker + " id=1: a\napprove 12"} {
		if err := r.sendBossWake(text); err == nil {
			t.Errorf("sendBossWake typed %q", text)
		}
	}
	if err := r.Prompt(BossName, note); !errors.Is(err, ErrRefused) {
		t.Fatalf("Prompt(boss) is no longer refused: %v", err)
	}
}
