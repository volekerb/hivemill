package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Owner decision 2026-12-09: the owner types no commands. A gate retry is the boss's own decision, and the boss
// proposes an owner-only command as a question with the command attached; the owner's plain approval runs it.

func TestBossGateRetryOwnDecision(t *testing.T) {
	c, db, _, take := gateRetryFixture(t)
	if code, _, errs := c.run("", "gate", "retry", "T-0001"); code != 3 || !strings.Contains(errs, "--reason") {
		t.Fatalf("boss gate retry without a reason: %d %s", code, errs)
	}
	if s := take(); s != "held" {
		t.Fatalf("a refused retry changed the run: %s", s)
	}
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--reason", "the runner host rebooted during the gate"); code != 0 {
		t.Fatalf("boss gate retry with a reason: %d %s", code, errs)
	}
	if s := take(); s != "gated" {
		t.Fatalf("the boss's retry did not retry the gate: %s", s)
	}
	var detail string
	if err := db.QueryRow("SELECT detail FROM events WHERE action='boss-decision' ORDER BY id DESC LIMIT 1").Scan(&detail); err != nil ||
		!strings.Contains(detail, "boss retried the gate of T-0001") || !strings.Contains(detail, "rebooted") {
		t.Fatalf("boss decision: %q %v", detail, err)
	}
	if ev := decisionEvent(t); !strings.Contains(ev, `"command":"gate retry"`) {
		t.Fatalf("boss.decision event: %s", ev)
	}
	alerts, _ := os.ReadFile(filepath.Join(os.Getenv("FACTORY_HOME"), "logs", "alerts.log"))
	if !strings.Contains(string(alerts), "hivemill-boss-decision") || !strings.Contains(string(alerts), "boss retried the gate of T-0001") {
		t.Fatalf("owner not alerted: %s", alerts)
	}
	// once per head: the gate timed out again at the same head (take reset the run)
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--reason", "again"); code != 3 || !strings.Contains(errs, "already retried") {
		t.Fatalf("second boss retry at the same head: %d %s", code, errs)
	}
	// only a held gate infrastructure or baseline failure
	if _, err := db.Exec(`UPDATE hm_runs SET data='{"Task":"T-0001","Project":"www","State":"held","PRURL":"https://github.com/zz-test/www/pull/1"}' WHERE task='T-0001'`); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := c.run("", "gate", "retry", "T-0001", "--reason", "try"); code != 3 || !strings.Contains(errs, "only a held gate infrastructure") {
		t.Fatalf("boss retry of a hold that is not the gate's: %d %s", code, errs)
	}
	// the planner still may not
	if _, err := db.Exec("UPDATE hm_runs SET data=? WHERE task='T-0001'", `{"Task":"T-0001","Project":"www","State":"held","PRURL":"https://github.com/zz-test/www/pull/1","LocalCI":{"head":"`+strings.Repeat("b", 40)+`","rc":124,"tail":"","timed_out":true}}`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, _ := c.run("", "gate", "retry", "T-0001", "--reason", "try"); code == 0 {
		t.Fatal("the planner retried a gate")
	}
}

func TestActionAskValidation(t *testing.T) {
	c, _, _, take := gateRetryFixture(t)
	c.ok("config", "task_budget_usd", "10", "--reason", "fixture")
	for _, x := range []struct{ action, want string }{
		{"release promote 5", "release build N"},
		{"gate retry T-0001", "your own decision"},
		{"task budget T-0001 30", "your own decision"},
		{"config max_seven_day_pct 99", "never a proposal"},
		{"config guard_paths x", "never a proposal"},
		{"config max_concurrent 3", "not owner-reserved"},
		{"config task_budget_usd 20", "your own decision"},
		{"merge T-0001", "yours to settle"},
		{"task requeue T-0001", "cancelled task"},
		{"resume --owner-words 'resume'", "never carries --owner-words"},
		{"task budget T-0001 60 --reason x", "never carries --reason"},
		{"run T-0001", "not an owner-only command"},
		{"'unclosed", "--action"},
		{"task update T-0001 --acceptance-file /tmp/new.md", "inline"},
		{"task update T-0001 --acceptance '1. ok' --title x", "inline"},
		{"task update T-0001 --title x", "not an owner-only command"},
	} {
		if code, _, errs := c.run("", "ask", "add", "--task", "T-0001", "--action", x.action, "a question"); code != 3 || !strings.Contains(errs, x.want) {
			t.Errorf("--action %q: %d %s (want %q)", x.action, code, errs, x.want)
		}
	}
	for _, action := range []string{"task budget T-0001 60", "hivemill config weekly_budget_usd 200", "resume", "resume --project www", "project gate www --gate 'make test'"} {
		if code, out, errs := c.run("", "ask", "add", "--task", "T-0001", "--action", action, "approve?"); code != 0 || !strings.Contains(out, "proposes: hivemill") {
			t.Errorf("--action %q: %d %s %s", action, code, out, errs)
		}
	}
	if out := c.ok("ask", "list"); !strings.Contains(out, "proposes: hivemill task budget T-0001 60") {
		t.Errorf("ask list does not show the proposal: %s", out)
	}
	// once the boss used its own retry at this head, a further gate retry is the owner's proposal
	c.ok("gate", "retry", "T-0001", "--reason", "host rebooted")
	if s := take(); s != "gated" { // and the gate timed out again at the same head
		t.Fatalf("own retry: %s", s)
	}
	if code, _, errs := c.run("", "ask", "add", "--task", "T-0001", "--action", "gate retry T-0001", "retry again?"); code != 0 {
		t.Fatalf("gate retry proposal after the boss's own retry: %d %s", code, errs)
	}
	t.Setenv("FACTORY_AGENT", "planner")
	if code, _, errs := c.run("", "ask", "add", "--action", "resume", "resume?"); code != 3 || !strings.Contains(errs, "the boss's") {
		t.Fatalf("planner --action: %d %s", code, errs)
	}
}

// approvalFixture is the gate retry fixture with proposals the boss files: each a reserved config key.
func approvalFixture(t *testing.T) (c cli, db *sql.DB, say func(string), propose func(key, value string) string, cfg func(string) string) {
	c, db, say, _ = gateRetryFixture(t)
	idRe := regexp.MustCompile(`question #(\d+) open`)
	propose = func(key, value string) string {
		t.Helper()
		out := c.ok("ask", "add", "--action", "config "+key+" "+value, "Set "+key+" to "+value+"? Reply yes to approve.")
		m := idRe.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("ask add: %s", out)
		}
		return m[1]
	}
	cfg = func(key string) string { return strings.TrimSpace(c.ok("config", key)) }
	return c, db, say, propose, cfg
}

func answerOf(t *testing.T, db *sql.DB, id string) (status, answer, by string) {
	t.Helper()
	if err := db.QueryRow("SELECT status, answer, answered_by FROM hm_asks WHERE id=?", id).Scan(&status, &answer, &by); err != nil {
		t.Fatal(err)
	}
	return
}

func TestOwnerPlainApprovalRunsSingleProposal(t *testing.T) {
	c, db, say, propose, cfg := approvalFixture(t)
	n := propose("judge_budget_usd", "7")
	say("yes")
	code, out, errs := c.run("", "ask", "answer", n, "--owner-words", "yes", "approved")
	if code != 0 || !strings.Contains(out, "its command ran") {
		t.Fatalf("answer: %d %s %s", code, out, errs)
	}
	if v := cfg("judge_budget_usd"); v != "7" {
		t.Fatalf("the approved action did not run: judge_budget_usd=%s", v)
	}
	status, answer, by := answerOf(t, db, n)
	if status != "answered" || by != "owner" || !strings.Contains(answer, `owner (via boss): "yes"`) || !strings.Contains(answer, "ran `hivemill config judge_budget_usd 7`") {
		t.Fatalf("recorded: %s %s %q", status, by, answer)
	}
	var ran string
	if err := db.QueryRow("SELECT action_ran FROM hm_asks WHERE id=?", n).Scan(&ran); err != nil || ran != answer {
		t.Fatalf("the marker of the command that ran is %q, want the recorded answer %q: %v", ran, answer, err)
	}
	alerts, _ := os.ReadFile(filepath.Join(os.Getenv("FACTORY_HOME"), "logs", "alerts.log"))
	if !strings.Contains(string(alerts), "boss recorded your answer to #"+n) || !strings.Contains(string(alerts), "ran `hivemill config judge_budget_usd 7`") {
		t.Fatalf("owner not alerted: %s", alerts)
	}
	var used string
	_ = db.QueryRow("SELECT value FROM hm_config WHERE key='meta:boss_merge_used'").Scan(&used)
	if !strings.Contains(used, " #"+n) || len(strings.Split(strings.TrimSpace(used), "\n")) != 2 {
		t.Fatalf("the message is not spent for #%s and for direct commands: %q", n, used)
	}
	// Isolate receipt reuse from the separate asked-after guard below. A real
	// clock boundary between proposals must not decide which refusal we test.
	m := propose("judge_budget_usd", "8")
	if _, err := db.Exec("UPDATE hm_asks SET asked='2000-01-01T00:00:00Z' WHERE id=?", m); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := c.run("", "ask", "answer", m, "--owner-words", "yes", "approved"); code != 3 || !strings.Contains(errs, "already approved a proposal") {
		t.Fatalf("a bare approval used twice: %d %s", code, errs)
	}
	if _, err := db.Exec("UPDATE hm_asks SET asked='2999-01-01T00:00:00Z' WHERE id=?", m); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := c.run("", "ask", "answer", m, "--owner-words", "yes", "approved"); code != 3 || !strings.Contains(errs, "asked after") {
		t.Fatalf("a proposal asked after the message: %d %s", code, errs)
	}
	if v := cfg("judge_budget_usd"); v != "7" {
		t.Fatalf("a refused approval ran: %s", v)
	}
	if status, _, _ := answerOf(t, db, m); status != "open" {
		t.Fatalf("a refused approval closed the question: %s", status)
	}
}

func TestOwnerPlainApprovalBindsNumbersAndAll(t *testing.T) {
	c, db, say, propose, cfg := approvalFixture(t)
	a := propose("judge_budget_usd", "7")
	b := propose("weekly_budget_usd", "300")
	// several open: a bare approval binds nothing
	say("yes")
	if code, _, errs := c.run("", "ask", "answer", a, "--owner-words", "yes", "approved"); code != 3 || !strings.Contains(errs, "must name the number") {
		t.Fatalf("bare yes with two open: %d %s", code, errs)
	}
	// a number binds that one only
	say("approve " + b)
	if code, _, errs := c.run("", "ask", "answer", a, "--owner-words", "approve "+b, "approved"); code != 3 || !strings.Contains(errs, "approves #"+b) {
		t.Fatalf("answer of #%s on approve %s: %d %s", a, b, code, errs)
	}
	if code, _, errs := c.run("", "ask", "answer", b, "--owner-words", "approve "+b, "approved"); code != 0 {
		t.Fatalf("answer of #%s on approve %s: %d %s", b, b, code, errs)
	}
	if cfg("weekly_budget_usd") != "300" || cfg("judge_budget_usd") == "7" {
		t.Fatalf("approve %s ran the wrong action: weekly %s judge %s", b, cfg("weekly_budget_usd"), cfg("judge_budget_usd"))
	}
	// a number that is no open proposal refuses the whole message
	say("approve " + a + " and 999")
	if code, _, errs := c.run("", "ask", "answer", a, "--owner-words", "approve "+a+" and 999", "approved"); code != 3 || !strings.Contains(errs, "999") {
		t.Fatalf("approve with an unknown number: %d %s", code, errs)
	}
	// "all" binds every open proposal asked before the message, each once
	d := propose("project_daily_budget_usd", "25")
	future := propose("judge_budget_usd", "9")
	if _, err := db.Exec("UPDATE hm_asks SET asked='2999-01-01T00:00:00Z' WHERE id=?", future); err != nil {
		t.Fatal(err)
	}
	say("ok so: yes to all")
	for _, id := range []string{a, d} {
		if code, _, errs := c.run("", "ask", "answer", id, "--owner-words", "yes to all", "approved"); code != 0 {
			t.Fatalf("answer of #%s on yes to all: %d %s", id, code, errs)
		}
	}
	if cfg("judge_budget_usd") != "7" || cfg("project_daily_budget_usd") != "25" {
		t.Fatalf("yes to all: judge %s daily %s", cfg("judge_budget_usd"), cfg("project_daily_budget_usd"))
	}
	if code, _, errs := c.run("", "ask", "answer", future, "--owner-words", "yes to all", "approved"); code != 3 || !strings.Contains(errs, "approves") {
		t.Fatalf("all bound a proposal asked after the message: %d %s", code, errs)
	}
	if code, _, _ := c.run("", "ask", "answer", a, "--owner-words", "yes to all", "approved"); code == 0 {
		t.Fatal("one message approved a question twice")
	}
}

func TestOwnerPlainAnswerWithoutApproval(t *testing.T) {
	c, db, say, propose, cfg := approvalFixture(t)
	before := cfg("judge_budget_usd")
	n := propose("judge_budget_usd", "7")
	// a condition, hedge or question is no approval: refused, the question stays open
	for _, said := range []string{"approve it if CI passes", "do it?", "maybe yes", "yes, but later"} {
		say(said)
		if code, _, errs := c.run("", "ask", "answer", n, "--owner-words", said, "approved"); code != 3 || !strings.Contains(errs, "not a plain approval") {
			t.Fatalf("%q: %d %s", said, code, errs)
		}
	}
	// a negation turns it down: the answer may not say approved, and nothing runs
	say("don't do it")
	if code, _, errs := c.run("", "ask", "answer", n, "--owner-words", "don't do it", "approved"); code != 3 || !strings.Contains(errs, "does not approve") {
		t.Fatalf("negation answered approved: %d %s", code, errs)
	}
	if code, _, errs := c.run("", "ask", "answer", n, "--owner-words", "don't do it", "declined: keep the judge budget"); code != 0 {
		t.Fatalf("negation answer: %d %s", code, errs)
	}
	if v := cfg("judge_budget_usd"); v != before {
		t.Fatalf("a declined proposal ran: %s", v)
	}
	if status, answer, by := answerOf(t, db, n); status != "answered" || by != "owner" || strings.Contains(answer, "ran `") {
		t.Fatalf("declined: %s %s %q", status, by, answer)
	}
	// "no" and "change X" answer without running
	m := propose("weekly_budget_usd", "300")
	say("no")
	if code, _, errs := c.run("", "ask", "answer", m, "--owner-words", "no", "declined"); code != 0 {
		t.Fatalf("no: %d %s", code, errs)
	}
	k := propose("weekly_budget_usd", "400")
	say("change it to 350 first")
	if code, _, errs := c.run("", "ask", "answer", k, "--owner-words", "change it to 350 first", "owner wants 350"); code != 0 {
		t.Fatalf("change X: %d %s", code, errs)
	}
	if v := cfg("weekly_budget_usd"); v == "300" || v == "400" {
		t.Fatalf("a non-approving answer ran: %s", v)
	}
	// a quote that is not the whole approval binds nothing
	j := propose("weekly_budget_usd", "500")
	say("yes, go ahead now")
	if code, _, errs := c.run("", "ask", "answer", j, "--owner-words", "go ahead now", "approved"); code != 3 || !strings.Contains(errs, "whole latest message") {
		t.Fatalf("part of the approval: %d %s", code, errs)
	}
}

func TestOwnerApprovalDirectWordsUnchanged(t *testing.T) {
	// a question without an action is answered with the owner's words as before
	c, db, say, _, _ := approvalFixture(t)
	out := c.ok("ask", "add", "--task", "T-0001", "--owner-item", "3", "Which colour?")
	id := regexp.MustCompile(`#(\d+)`).FindStringSubmatch(out)[1]
	say("blue please")
	c.ok("ask", "answer", id, "--owner-words", "blue please", "blue")
	if status, answer, by := answerOf(t, db, id); status != "answered" || by != "owner" || answer != `owner (via boss): "blue please" blue` {
		t.Fatalf("plain question: %s %s %q", status, by, answer)
	}
}

func TestOwnerApprovalRunsBudgetAndGateRetry(t *testing.T) {
	c, db, say, take := gateRetryFixture(t)
	c.ok("config", "task_budget_usd", "10", "--reason", "fixture")
	out := c.ok("ask", "add", "--task", "T-0001", "--action", "task budget T-0001 60", "Raise this task's budget to $60? Reply yes to approve.")
	n := regexp.MustCompile(`#(\d+)`).FindStringSubmatch(out)[1]
	say("yes")
	c.ok("ask", "answer", n, "--owner-words", "yes", "approved")
	if line := c.ok("task", "show", "T-0001"); !strings.Contains(line, "$60.00 per-task, set by owner (via boss)") {
		t.Fatalf("the approved budget did not run: %s", line)
	}
	// a gate retry the boss already used at this head goes to the owner as a proposal
	c.ok("gate", "retry", "T-0001", "--reason", "host rebooted")
	if s := take(); s != "gated" {
		t.Fatalf("own retry: %s", s)
	}
	out = c.ok("ask", "add", "--task", "T-0001", "--action", "gate retry T-0001", "The gate timed out twice at this head; retry once more? Reply yes to approve.")
	m := regexp.MustCompile(`#(\d+)`).FindStringSubmatch(out)[1]
	say("approve " + m)
	c.ok("ask", "answer", m, "--owner-words", "approve "+m, "approved")
	if s := take(); s != "gated" {
		t.Fatalf("the approved gate retry did not run: %s", s)
	}
	var data string
	_ = db.QueryRow("SELECT detail FROM events WHERE action='boss-decision' ORDER BY id DESC LIMIT 1").Scan(&data)
	if !strings.Contains(data, "host rebooted") {
		t.Fatalf("own retry decision: %q", data)
	}
}

// The acceptance change of a task with a run is the owner's: the boss proposes it with the new criteria inline, and the
// owner's plain approval runs it (the boss role named it a proposal before the CLI took one).
func TestOwnerApprovalRunsAcceptanceChange(t *testing.T) {
	c, _, say, _ := gateRetryFixture(t)
	crit := "1. The report lists every task. cmd: test -s docs/report.md => exit 0"
	if code, _, errs := c.run("", "task", "update", "T-0001", "--acceptance", crit); code != 3 || !strings.Contains(errs, "which has a run") {
		t.Fatalf("the boss changed a run task's acceptance alone: %d %s", code, errs)
	}
	out := c.ok("ask", "add", "--task", "T-0001", "--action", "task update T-0001 --acceptance '"+crit+"'", "Rewrite T-0001's check in the exit-code form? Reply yes to approve.")
	if !strings.Contains(out, "proposes: hivemill task update T-0001") {
		t.Fatalf("proposal: %s", out)
	}
	n := regexp.MustCompile(`#(\d+)`).FindStringSubmatch(out)[1]
	say("allow and run")
	c.ok("ask", "answer", n, "--owner-words", "allow and run", "approved")
	if show := c.ok("task", "show", "T-0001"); !strings.Contains(show, "test -s docs/report.md") {
		t.Fatalf("the approved acceptance change did not run: %s", show)
	}
}

// Owner decision 2026-12-10: one "approve all" settles every open hold it covers. The boss answers each covered
// question with the same quote; a question without an action is settled, never run.
func TestOwnerApproveAllSettlesEveryPlainQuestion(t *testing.T) {
	c, db, say, _, _ := approvalFixture(t)
	idRe := regexp.MustCompile(`question #(\d+) open`)
	t.Setenv("FACTORY_AGENT", "planner") // the boss never answers its own question
	var ids []string
	for _, q := range []string{"T-0001 is held: merge?", "T-0002 is held: merge?", "T-0003 is held: merge?"} {
		m := idRe.FindStringSubmatch(c.ok("ask", "add", q))
		if m == nil {
			t.Fatalf("ask add %q", q)
		}
		ids = append(ids, m[1])
	}
	t.Setenv("FACTORY_AGENT", "boss")
	if _, err := db.Exec("UPDATE hm_asks SET asked='2000-01-01T00:00:00Z'"); err != nil {
		t.Fatal(err)
	}
	say("approve all 4")
	if code, _, errs := c.run("", "ask", "answer", ids[0], "--owner-words", "approve all 4", "approved"); code != 3 || !strings.Contains(errs, "while 3 questions were open") {
		t.Fatalf("approve all 4 with three open: %d %s", code, errs)
	}
	say("approve all 3")
	for _, id := range ids {
		if code, out, errs := c.run("", "ask", "answer", id, "--owner-words", "approve all 3", "approved"); code != 0 {
			t.Fatalf("answer of #%s on approve all 3: %d %s %s", id, code, out, errs)
		}
		if status, answer, by := answerOf(t, db, id); status != "answered" || by != "owner" || !strings.Contains(answer, `owner (via boss): "approve all 3"`) {
			t.Fatalf("#%s recorded: %s %s %q", id, status, by, answer)
		}
	}
	var used string
	_ = db.QueryRow("SELECT value FROM hm_config WHERE key='meta:boss_merge_used'").Scan(&used)
	for _, id := range ids {
		if !strings.Contains(used, " #"+id) {
			t.Fatalf("#%s is not recorded as settled by the message: %q", id, used)
		}
	}
	if _, err := db.Exec("UPDATE hm_asks SET status='open' WHERE id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := c.run("", "ask", "answer", ids[0], "--owner-words", "approve all 3", "approved"); code != 3 || !strings.Contains(errs, "already settled this question") {
		t.Fatalf("one message settled a question twice: %d %s", code, errs)
	}
}
