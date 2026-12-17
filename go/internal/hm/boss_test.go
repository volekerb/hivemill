package hm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// bossRunner is plannerRunner with the boss's agents row and session: the runner acts as the boss.
func bossRunner(t *testing.T) (*Runner, *SQLite, *fakeHC) {
	t.Helper()
	r, s, f := plannerRunner(t, BossName)
	if err := s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
		t.Fatal(err)
	}
	_ = s.SetMeta("boss_sid", "sid-1")
	return r, s, f
}

func bossPrompt(t *testing.T, r *Runner, sid, prompt string, now time.Time) string {
	t.Helper()
	in, _ := json.Marshal(map[string]string{"session_id": sid, "hook_event_name": "UserPromptSubmit", "prompt": prompt})
	var out strings.Builder
	if err := r.BossHook(strings.NewReader(string(in)), &out, now); err != nil {
		t.Fatal(err)
	}
	var raw map[string]map[string]string
	if err := json.Unmarshal([]byte(out.String()), &raw); err != nil {
		t.Fatalf("hook output %q: %v", out.String(), err)
	}
	if raw["hookSpecificOutput"]["hookEventName"] != "UserPromptSubmit" {
		t.Fatalf("hook output %q", out.String())
	}
	return raw["hookSpecificOutput"]["additionalContext"]
}

func TestBossSessionPermissions(t *testing.T) {
	r, s, f := plannerRunner(t, "")
	if err := s.SetCfg("boss_model", "claude-fable-5"); err == nil {
		t.Fatal("boss_model accepted a Fable model")
	}
	_ = s.SetMeta("boss_sid", "old-sid")
	saveTranscript(t, r, "old-sid")
	f.terms = []Terminal{{Name: BossName, Agent: "claude-code", Status: "idle"}} // ready, not yet live
	if err := r.BossStart(); err != nil {
		t.Fatal(err)
	}
	if f.count("send") != 0 {
		t.Fatalf("the boss got a kickoff: %v", f.calls)
	}
	var run []string
	for _, c := range f.calls {
		if c[0] == "run" {
			run = c
		}
	}
	joined := strings.Join(run, " ")
	for _, want := range []string{"--name boss", "--cwd " + filepath.Join(r.Env.StateDir(), "boss"), "herdr.space=hivemill", "herdr.tab=tab-boss"} {
		if !strings.Contains(joined, want) {
			t.Errorf("hc run lacks %q: %s", want, joined)
		}
	}
	script, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "spawn", "boss.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FACTORY_AGENT=boss", "FACTORY_ROLE=boss", "--model claude-opus-5-5", "--effort medium", "--resume old-sid",
		filepath.Join(r.Env.StateDir(), "settings", "boss.json")} {
		if !strings.Contains(string(script), want) {
			t.Errorf("spawn script lacks %q", want)
		}
	}
	if s.AgentRole(BossName) != BossName || s.Meta("boss") != "on" {
		t.Fatalf("agents role %q, meta boss %q", s.AgentRole(BossName), s.Meta("boss"))
	}
	// the hook keeps the session id current, so quotes are checked against the live session
	r.Env.Actor = BossName
	if err := r.SessionHook(strings.NewReader(`{"session_id":"new-sid"}`)); err != nil || s.Meta("boss_sid") != "new-sid" {
		t.Fatalf("session hook: %v, boss_sid %q", err, s.Meta("boss_sid"))
	}
	settings, err := os.ReadFile(filepath.Join(r.Env.StateDir(), "settings", "boss.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permissions struct{ Deny, Allow []string }
		Env         map[string]string
		Hooks       map[string][]struct {
			Matcher string
			Hooks   []struct{ Command string }
		}
	}
	if err := json.Unmarshal(settings, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Env["FACTORY_ROLE"] != "boss" || !slices.Contains(doc.Permissions.Allow, "Bash(hivemill:*)") || !slices.Contains(doc.Permissions.Allow, "Read") {
		t.Errorf("env %v allow %v", doc.Env, doc.Permissions.Allow)
	}
	hook := func(event, matcher string) string {
		for _, h := range doc.Hooks[event] {
			if h.Matcher == matcher && len(h.Hooks) == 1 {
				return h.Hooks[0].Command
			}
		}
		return ""
	}
	for _, c := range [][3]string{{"PreToolUse", "Bash", "hivemill boss guard"}, {"PreToolUse", "Edit|Write|MultiEdit|NotebookEdit", "hivemill boss guard"},
		{"UserPromptSubmit", "", "hivemill boss hook"}, {"SessionStart", "", "hivemill run hook-session"}} {
		if !strings.HasSuffix(hook(c[0], c[1]), c[2]) {
			t.Errorf("%s %q hook is %q, want %s", c[0], c[1], hook(c[0], c[1]), c[2])
		}
	}
	names, err := r.HerdrNames()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sp := range names {
		for _, tab := range sp.Tabs {
			found = found || (sp.ID == "hivemill" && tab.Terminal == BossName && tab.Name == BossName)
		}
	}
	if !found {
		t.Errorf("no hivemill/boss tab in %+v", names)
	}
}

func TestBossOwnerAnswerNeedsRecordedWords(t *testing.T) {
	r, s, _ := bossRunner(t)
	t0 := time.Now()
	bossPrompt(t, r, "sid-1", "Approve 22,   the error text is minor", t0)
	bossPrompt(t, r, "sid-other", "release build 9", t0) // not the current boss session: not recorded
	bossPrompt(t, r, "sid-1", "b", t0)
	ev, _ := os.ReadFile(r.Log.Path)
	if !strings.Contains(string(ev), `"owner.said"`) || !strings.Contains(string(ev), `"sha256"`) || strings.Contains(string(ev), "release build 9") {
		t.Fatalf("owner.said events: %s", ev)
	}
	for _, c := range []struct {
		words string
		now   time.Time
		ok    bool
	}{
		{"approve 22, the ERROR text", t0, true},
		{"b", t0, true}, // a short quote that is the whole prompt
		{"approve twenty-two", t0, false},
		{"approve 22, the error text is fine", t0, false},
		{"release build 9", t0, false},
		{"e", t0, false}, // a short substring
		{"approve 22, the error text", t0.Add(31 * time.Minute), false},
		{"", t0, false},
	} {
		r.OwnerWords = ""
		err := r.AcceptOwnerWords(c.words, c.now)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, ErrRefused)) {
			t.Errorf("%q: %v, want ok=%v", c.words, err, c.ok)
		}
	}
	_ = s.SetMeta("boss_sid", "sid-2") // a new session: the old session's words are not a quote
	r.OwnerWords = ""
	if err := r.AcceptOwnerWords("approve 22", t0); err == nil {
		t.Fatal("a quote from another session was accepted")
	}
	_ = s.SetMeta("boss_sid", "sid-1")
	// another role's hook records nothing
	r.Env.Actor = PlannerName
	if err := r.BossHook(strings.NewReader(`{"session_id":"sid-1","prompt":"release build 9"}`), &strings.Builder{}, t0); err == nil {
		t.Fatal("the planner's hook was accepted as the boss's")
	}

	r.Env.Actor = "runner"
	id, err := r.AskAdd(Ask{Project: "www", Question: "merge the login page?"})
	if err != nil {
		t.Fatal(err)
	}
	r.Env.Actor = BossName
	if err := r.AcceptOwnerWords("approve 22, the error text", t0); err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(id, true, "approved, the owner accepts the error text"); err != nil {
		t.Fatal(err)
	}
	a, err := s.Ask(id)
	if err != nil {
		t.Fatal(err)
	}
	if a.AnsweredBy != "owner" || a.Answer != `owner (via boss): "approve 22, the error text" approved, the owner accepts the error text` {
		t.Fatalf("answer %q by %s", a.Answer, a.AnsweredBy)
	}
	ev, _ = os.ReadFile(r.Log.Path)
	if !strings.Contains(string(ev), `"via":"boss"`) {
		t.Fatalf("ask.answered lacks via=boss: %s", ev)
	}
	alerts, _ := os.ReadFile(r.Env.AlertLog())
	if !strings.Contains(string(alerts), fmt.Sprintf("boss recorded your answer to #%d", id)) {
		t.Fatalf("alert log: %s", alerts)
	}
	// without the owner's words the answer is the boss's own
	r.OwnerWords, r.Env.Actor = "", "runner"
	id2, _ := r.AskAdd(Ask{Project: "www", Question: "ship it?"})
	r.Env.Actor = BossName
	if err := r.AskClose(id2, true, "yes"); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Ask(id2); a.AnsweredBy != BossName || a.Answer != "yes" {
		t.Fatalf("boss answer %+v", a)
	}
}

func TestBossAnswerApprovesT3OnlyWithOwnerWords(t *testing.T) {
	t3 := func(by, answer string) (*Run, *SQLite) {
		r, s, run := held(t, landHead, "not yet")
		run.MergeHold = "T3 hard limits: guard path" // with the judge's HOLD: only the owner's approval takes it on
		if _, err := s.db.Exec(`UPDATE hm_asks SET answer=?, answered_by=?, approved_head='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`, answer, by); err != nil {
			t.Fatal(err)
		}
		r.checkHeld(run)
		return run, s
	}
	run, s := t3(BossName, "approved, small and tested")
	if run.State == Merging {
		t.Fatal("a boss answer without the owner's words approved a T3 hard limit")
	}
	var st string
	if err := s.db.QueryRow(`SELECT status FROM hm_asks`).Scan(&st); err != nil || st != "open" {
		t.Fatalf("the boss's T3 approval was not reopened for the owner: %q %v", st, err)
	}
	run, s = t3("owner", OwnerViaBoss("yes merge 22", "approved, the owner said merge it"))
	if run.State != Merging {
		t.Fatalf("an owner decision the boss recorded did not approve: %s %q", run.State, run.MergeHold)
	}
	if err := s.db.QueryRow(`SELECT status FROM hm_asks`).Scan(&st); err != nil || st != "answered" {
		t.Fatalf("the owner's recorded answer was reopened: %q %v", st, err)
	}
	// a judge HOLD is the boss's to approve, like the planner's
	r, s2, hr := held(t, landHead, "not yet")
	if _, err := s2.db.Exec(`UPDATE hm_asks SET answer='approved, reason: small', answered_by=?, approved_head='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`, BossName); err != nil {
		t.Fatal(err)
	}
	r.checkHeld(hr)
	if hr.State != Merging {
		t.Fatalf("a boss approval of a judge HOLD: %s", hr.State)
	}
	// a release needs "release build N" in the owner's own quoted words
	for _, c := range []struct {
		answer string
		ok     bool
	}{
		{OwnerViaBoss("ok", "release build 7"), false},
		{OwnerViaBoss("yes, release build 7", "go ahead"), true},
	} {
		if got := ReleaseAllowed([]Ask{{Status: "answered", AnsweredBy: "owner", Answer: c.answer}}, "7"); got != c.ok {
			t.Errorf("%q: release %v, want %v", c.answer, got, c.ok)
		}
	}
	if ReleaseAllowed([]Ask{{Status: "answered", AnsweredBy: BossName, Answer: "release build 7"}}, "7") {
		t.Error("the boss's own answer released")
	}
}

func TestRunnerNeverPromptsBoss(t *testing.T) {
	r, s, f := bossRunner(t)
	if err := r.Prompt(BossName, "hello"); err == nil || !errors.Is(err, ErrRefused) {
		t.Fatalf("Prompt(boss): %v", err)
	}
	if _, err := r.StartSession(nil, Launch{Role: BossName, Name: BossName, Kickoff: "do things"}); err == nil {
		t.Fatal("a boss launch with a kickoff was accepted")
	}
	// the daemon's planner step and a whole pass with the boss on and its terminal gone: neither touches the boss
	// (only BossKeep reopens it, and never with a prompt: boss_keep_test.go)
	_ = s.SetMeta("boss", "on")
	_ = s.SetMeta("planner", "on")
	f.terms = []Terminal{{Name: PlannerName, State: "live", Agent: "claude-code", Status: "idle"}}
	r.PlannerPass(time.Now())
	r.PlannerPass(time.Now().Add(time.Hour))
	if err := r.Pass(true); err != nil { // one whole daemon pass
		t.Logf("pass: %v", err)
	}
	for _, c := range f.calls {
		if slices.Contains(c, BossName) {
			t.Errorf("the runner touched the boss: %v", c)
		}
	}
}

func TestBossBriefCursor(t *testing.T) {
	r, _, _ := bossRunner(t)
	now := time.Now()
	first := bossPrompt(t, r, "sid-1", "hi", now)
	if !strings.Contains(first, "state: drain off") || !strings.Contains(first, "planner off") {
		t.Fatalf("first delta: %q", first)
	}
	if got := bossPrompt(t, r, "sid-1", "anything new?", now); got != "factory: 0 asks open, nothing new" {
		t.Fatalf("no change: %q", got)
	}
	r.Env.Actor = "runner"
	id, err := r.AskAdd(Ask{Project: "www", Question: strings.Repeat("which colour for the header? ", 10)})
	if err != nil {
		t.Fatal(err)
	}
	r.Env.Actor = BossName
	got := r.BriefDelta(now)
	if !strings.Contains(got, fmt.Sprintf("ask #%d www:", id)) || strings.Contains(got, "state:") || strings.Count(got, "\n") != 1 {
		t.Fatalf("delta after a new ask: %q", got)
	}
	if line := strings.Split(got, "\n")[1]; len(line) > 130 {
		t.Errorf("ask line not cut to 100 chars: %d %q", len(line), line)
	}
	if got := r.BriefDelta(now); got != "factory: 1 asks open, nothing new" {
		t.Fatalf("after the cursor moved: %q", got)
	}
	r.Env.Actor = "runner"
	for i := 0; i < 40; i++ {
		if _, err := r.AskAdd(Ask{Project: "www", Question: fmt.Sprintf("question %d: %s", i, strings.Repeat("x", 120))}); err != nil {
			t.Fatal(err)
		}
	}
	if b := BriefText(r.Brief(now)); len(b) > briefMax || !strings.Contains(b, "more (`hivemill brief`") {
		t.Fatalf("brief of %d chars: %q", len(b), b)
	}
	if d := r.BriefDelta(now); len(d) > briefMax+120 {
		t.Fatalf("delta of %d chars", len(d))
	}
}

func TestBossSettingsDenyAdminMerge(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("../../../roles/hivemill/" + name)
		if err != nil {
			t.Skip("no repo checkout around this package")
		}
		return string(b)
	}
	boss := read("boss.json.in")
	for _, want := range []string{`"Bash(gh pr merge:*)"`, `"Bash(* --admin*)"`, `"Bash(gh * --admin*)"`, `"Bash(sqlite3:*)"`, `"Bash(git push:*)"`,
		`"Bash(git commit:*)"`, `"Bash(hc send:*)"`, `"Bash(hc run:*)"`, `"Bash(hc kill:*)"`, `"Bash(herdr pane send:*)"`, `"Edit"`, `"Write"`} {
		if !strings.Contains(boss, want) {
			t.Errorf("boss settings miss %s", want)
		}
	}
	for _, name := range []string{"task.json.in", "task-judge.json.in", "planner.json.in"} {
		if !strings.Contains(read(name), `"Bash(hc send:*)"`) {
			t.Errorf("%s does not deny hc send", name)
		}
	}
	for _, cmd := range []string{"gh pr merge 5 --squash", "gh pr merge 5 --admin", "env gh pr merge 5", "/usr/bin/gh pr merge 5",
		"gh pr edit 5 --admin", "gh api -X PUT repos/o/r/pulls/5/merge", "git push origin HEAD", "git -C /x commit -m y",
		"cd /x && git commit -am y", "sqlite3 db .tables", `python3 -c "import sqlite3"`, "hc send planner hi", "true; hc run x sh",
		"hc kill planner", "herdr pane send 1 hi", "hivemill boss hook", `echo '{}' | hivemill boss hook`, "hivemill boss start",
		"tail -5 state/hivemill/events.jsonl", "cat db/factory.db"} {
		if BossBash(cmd) == "" {
			t.Errorf("%s allowed", cmd)
		}
	}
	for _, cmd := range []string{"hivemill ask list", "gh pr view 5", "git log --oneline -5", "git -C /x status",
		"hivemill ask answer 3 --owner-words 'approve 3' 'approved, the owner said so'", "hivemill planner wake 'owner: add a csv export'",
		"hivemill brief", "hivemill task add --goal G-001 --title x --spec y --acceptance-file - <<'EOF'"} {
		if why := BossBash(cmd); why != "" {
			t.Errorf("%s refused: %s", cmd, why)
		}
	}
	for tool, block := range map[string]bool{"Edit": true, "Write": true, "NotebookEdit": true, "Read": false, "Grep": false} {
		in := fmt.Sprintf(`{"tool_name":%q,"tool_input":{"file_path":"/x"}}`, tool)
		if got := BossGuard(strings.NewReader(in)) != ""; got != block {
			t.Errorf("%s: blocked %v, want %v", tool, got, block)
		}
	}
	if BossGuard(strings.NewReader("not json")) == "" {
		t.Error("an unreadable hook input was allowed")
	}
}

func TestBossBashServicesKillsAndGitOptions(t *testing.T) {
	refused := []string{
		"systemctl restart hivemill", "systemctl --user stop x", "sudo systemctl enable x", "systemctl", "launchctl unload x", "launchctl kickstart x",
		"pkill -f hivemill", "killall hivemill", "kill -9 -1234", "kill 0", "kill -- -1234",
		"kill -9 -1", "kill -- -1", "kill -s term -1", "git diff --out=/x", "git --config-env=core.pager=v log", "git -c core.gitproxy=x ls-remote r",
		"git diff --output=/x", "git log --ext-diff", "git -C /x show -O/x", "git grep --open-files-in-pager=x y", "git diff --no-index a b",
		"git --git-dir /x --no-pager commit -m y", "git --git-dir /x push origin HEAD", "git -c core.pager=x log", "git ls-remote --upload-pack=x r",
	}
	for _, cmd := range refused {
		if why := BossBash(cmd); why == "" {
			t.Errorf("%s allowed", cmd)
		}
	}
	allowed := []string{
		"systemctl status hivemill", "systemctl --user is-active x", "systemctl list-timers", "systemctl cat x", "launchctl list", "launchctl print gui/1/x",
		"kill 1234", "kill -9 1234", "kill -TERM 1234",
		"git log --oneline -5", "git --git-dir /x --no-pager log", "git --work-tree /w -C /x status", "git diff --stat", "hivemill planner wake 'x'",
	}
	for _, cmd := range allowed {
		if why := BossBash(cmd); why != "" {
			t.Errorf("%s refused: %s", cmd, why)
		}
	}
	if why := plannerCommand([]string{"git", "diff", "--output=/x"}); why == "" {
		t.Error("planner allowed a git option that writes")
	}
}

func TestBossT3ApprovalNeedsApprovingOwnerWords(t *testing.T) {
	for _, c := range []struct {
		words string
		merge bool
	}{{"what's open?", false}, {"approve 1432", true}, {"yes", true}} {
		r, s, run := held(t, landHead, "not yet")
		run.MergeHold = "T3 hard limits: guard path"
		if _, err := s.db.Exec(`UPDATE hm_asks SET answer=?, answered_by='owner', approved_head='aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'`, OwnerViaBoss(c.words, "approved")); err != nil {
			t.Fatal(err)
		}
		r.checkHeld(run)
		if (run.State == Merging) != c.merge {
			t.Errorf("%q: run %s, want merge=%v", c.words, run.State, c.merge)
		}
		var st string
		_ = s.db.QueryRow(`SELECT status FROM hm_asks`).Scan(&st)
		if want := map[bool]string{true: "answered", false: "open"}[c.merge]; st != want {
			t.Errorf("%q: ask %s, want %s", c.words, st, want)
		}
	}
}
