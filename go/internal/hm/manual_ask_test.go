package hm

import (
	"errors"
	"strings"
	"testing"
)

const manualAcc = "1. builds - cmd:true => exit 0\n2. the logo looks right - manual: only the owner can judge taste\n" +
	"3. copy reads well - manual: the owner reads it"

// manualAsks are the task's manual-criteria questions, in any state.
func manualAsks(t *testing.T, s *SQLite, task string) []Ask {
	t.Helper()
	all, err := s.Asks("")
	if err != nil {
		t.Fatal(err)
	}
	var out []Ask
	for _, a := range all {
		if a.Task == task && strings.HasPrefix(a.Ref, manualRefPrefix) {
			out = append(out, a)
		}
	}
	return out
}

// Filing a task with manual criteria asks the owner once, listing all of them; a draft is asked at promotion.
func TestTaskAddAsksManualOnce(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id, err := s.AddTask("G-001", "zz-test manual", "spec", manualAcc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	q, created, err := r.AskManual(id)
	if err != nil || !created || q == 0 {
		t.Fatalf("ask: %d %v %v", q, created, err)
	}
	if _, created, err := r.AskManual(id); err != nil || created {
		t.Fatalf("asked twice: %v %v", created, err)
	}
	asks := manualAsks(t, s, id)
	if len(asks) != 1 || asks[0].Status != "open" {
		t.Fatalf("want one open question, got %+v", asks)
	}
	for _, want := range []string{"2. the logo looks right", "3. copy reads well", "keep", "rewrite"} {
		if !strings.Contains(asks[0].Question, want) {
			t.Fatalf("question lacks %q: %s", want, asks[0].Question)
		}
	}
	if strings.Contains(asks[0].Question, "1. builds") {
		t.Fatalf("question lists a cmd: criterion: %s", asks[0].Question)
	}
	d, err := s.AddTask("G-001", "zz-test manual draft", "spec", manualAcc, "draft", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(d); err != nil || created {
		t.Fatalf("a draft was asked: %v %v", created, err)
	}
	if err := s.UpdateTask(d, map[string]any{"status": "todo"}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(d); err != nil || !created {
		t.Fatalf("promotion did not ask: %v %v", created, err)
	}
}

// An external handoff is an outside reviewer's to check, not the owner's: no question.
func TestTaskAddSkipsExternalManual(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id, err := s.AddTask("G-001", "zz-test external", "spec",
		"1. builds - cmd:true => exit 0\n2. reviewed - manual: [external] the partner team signs off", "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if q, created, err := r.AskManual(id); err != nil || created || q != 0 {
		t.Fatalf("asked about an external handoff: %d %v %v", q, created, err)
	}
	if len(manualAsks(t, s, id)) != 0 {
		t.Fatal("a question was filed")
	}
}

// An update that keeps the manual set asks nothing; one that changes it withdraws the open question and asks anew.
func TestTaskUpdateSameManualNoAsk(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	id, err := s.AddTask("G-001", "zz-test manual", "spec", manualAcc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(id); err != nil || !created {
		t.Fatalf("ask: %v %v", created, err)
	}
	same := strings.Replace(manualAcc, "cmd:true => exit 0", "cmd:go version => exit 0", 1)
	if err := s.UpdateTask(id, map[string]any{"acceptance": same}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(id); err != nil || created {
		t.Fatalf("same manual set asked again: %v %v", created, err)
	}
	if asks := manualAsks(t, s, id); len(asks) != 1 || asks[0].Status != "open" {
		t.Fatalf("want the one open question, got %+v", asks)
	}
	if err := s.UpdateTask(id, map[string]any{"acceptance": same + "\n4. sounds right - manual: the owner listens"}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(id); err != nil || !created {
		t.Fatalf("a new manual set was not asked: %v %v", created, err)
	}
	asks := manualAsks(t, s, id)
	if len(asks) != 2 || asks[0].Status != "withdrawn" || asks[1].Status != "open" || !strings.Contains(asks[1].Question, "4. sounds right") {
		t.Fatalf("want the old question withdrawn and a new one open, got %+v", asks)
	}
}

// `rewrite` sends the task back to draft, and promoting it again asks again; `keep` leaves it todo.
func TestManualAskRewriteDrafts(t *testing.T) {
	r, s, _ := plannerRunner(t, "")
	keep, err := s.AddTask("G-001", "zz-test keep", "spec", manualAcc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	q, _, err := r.AskManual(keep)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(q, true, "keep"); err != nil {
		t.Fatal(err)
	}
	if tk, _ := s.Task(keep); tk.Status != "todo" {
		t.Fatalf("keep changed the task: %s", tk.Status)
	}
	id, err := s.AddTask("G-001", "zz-test rewrite", "spec", manualAcc, "todo", "[]", 1)
	if err != nil {
		t.Fatal(err)
	}
	q, _, err = r.AskManual(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AskClose(q, true, "Rewrite: make 3 a test"); err != nil {
		t.Fatal(err)
	}
	if tk, _ := s.Task(id); tk.Status != "draft" {
		t.Fatalf("rewrite left the task %s", tk.Status)
	}
	if err := s.UpdateTask(id, map[string]any{"status": "todo"}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := r.AskManual(id); err != nil || !created {
		t.Fatalf("promoted again unchanged, not asked: %v %v", created, err)
	}
	// a task past todo is not drafted under its PR: the answer is refused and the question stays open
	if err := s.UpdateTask(id, map[string]any{"status": "in_review"}); err != nil {
		t.Fatal(err)
	}
	open := manualAsks(t, s, id)
	last := open[len(open)-1]
	if err := r.AskClose(last.ID, true, "rewrite"); !errors.Is(err, ErrRefused) {
		t.Fatalf("rewrite of an in_review task: %v", err)
	}
	if a, _ := s.Ask(last.ID); a.Status != "open" {
		t.Fatalf("refused answer closed the question: %+v", a)
	}
}
