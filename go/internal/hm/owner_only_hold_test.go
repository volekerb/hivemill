package hm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// t3Held is a run held on a T3 hard limit with its owner question filed, not yet answered.
func t3Held(t *testing.T) (*Runner, *SQLite, *Run, Ask) {
	t.Helper()
	r, s, run := landRunner(t, "OPEN", landHead)
	run.State, run.PRURL, run.Head, run.JudgeHead, run.MergeHold = Held, landPR, landHead, landHead, "T3 hard limits: guard path"
	putRuns(t, s, run)
	if err := s.Verdict(run.Task, landPR, landHead, "fail", "HOLD", "judge"); err != nil {
		t.Fatal(err)
	}
	r.fileHeldAsk(s, run, run.MergeHold)
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("asks %v %v", asks, err)
	}
	return r, s, run, asks[0]
}

func TestOwnerOnlyHoldAskWording(t *testing.T) {
	_, _, _, a := t3Held(t)
	if !strings.Contains(a.Question, fmt.Sprintf(`"approve %d"`, a.ID)) || !strings.Contains(a.Question, fmt.Sprintf(`"hold %d `, a.ID)) ||
		!strings.Contains(a.Question, "T3 hard limit") || strings.Contains(a.Question, heldAskSlot) {
		t.Errorf("the T3 hold question does not ask for an approving word on its own number: %q", a.Question)
	}
	if regexp.MustCompile(`(?i)(^|[\s(])["']?[ab]["']?\s*(\)|:|=|or\b)|\b(reply|answer)\s+["']?[ab]["']?(\s|$|[.,])`).MatchString(a.Question) {
		t.Errorf("the T3 hold question offers lettered options: %q", a.Question)
	}
	// a judge HOLD keeps its own wording
	_, s, _ := held(t, landHead, "not yet")
	var q string
	if err := s.db.QueryRow(`SELECT question FROM hm_asks`).Scan(&q); err != nil || !strings.Contains(q, "Answer approved to merge it") {
		t.Errorf("judge HOLD question %q %v", q, err)
	}
}

func TestOwnerWordsRefusesNonApproving(t *testing.T) {
	r, s, run, a := t3Held(t)
	r.Env.Actor = BossName
	r.OwnerWords = "a" // what the owner typed for a lettered option
	err := r.AskClose(a.ID, true, "approved, the owner chose a")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), fmt.Sprintf("approve %d", a.ID)) {
		t.Fatalf("non-approving owner words on a T3 hold: %v", err)
	}
	if got, _ := s.Ask(a.ID); got.Status != "open" || got.Answer != "" {
		t.Fatalf("the refused answer was stored: %+v", got)
	}
	// other words that fail ownerWordsApprove are refused too
	for _, w := range []string{"b", "okay", "hold it", "wait for the guard fix", "option a please"} {
		r.OwnerWords = w
		if err := r.AskClose(a.ID, true, "approved"); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v, want refused", w, err)
		}
		if got, _ := s.Ask(a.ID); got.Status != "open" {
			t.Fatalf("%q: the refused answer was stored: %+v", w, got)
		}
	}
	// owner words that pass ownerWordsApprove settle an owner-only hold as before, not only the form "approve N"
	for _, w := range []string{"approved, merge it", fmt.Sprintf("yes, approve %d", a.ID+2)} {
		rw, sw, runw, aw := t3Held(t)
		rw.Env.Actor, rw.OwnerWords = BossName, w
		if err := rw.AskClose(aw.ID, true, "approved"); err != nil {
			t.Fatalf("%q: %v", w, err)
		}
		if got, _ := sw.Ask(aw.ID); got.Status != "answered" || got.AnsweredBy != "owner" {
			t.Fatalf("%q: %+v", w, got)
		}
		rw.checkHeld(runw)
		if runw.State != Merging {
			t.Fatalf("%q did not settle the T3 hold: %s %q", w, runw.State, runw.MergeHold)
		}
	}
	// a non-approving answer with the same words is recorded as before
	r2, s2, _, a2 := t3Held(t)
	r2.Env.Actor, r2.OwnerWords = BossName, "b"
	if err := r2.AskClose(a2.ID, true, "change the guard test first"); err != nil {
		t.Fatalf("a non-approving answer was refused: %v", err)
	}
	if got, _ := s2.Ask(a2.ID); got.Status != "answered" {
		t.Fatalf("non-approving answer: %+v", got)
	}
	// an approving owner word is accepted and settles the hold
	r.OwnerWords = fmt.Sprintf("approve %d", a.ID)
	if err := r.AskClose(a.ID, true, "approved, the owner said approve"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Ask(a.ID); got.Status != "answered" || got.AnsweredBy != "owner" {
		t.Fatalf("approving answer: %+v", got)
	}
	r.checkHeld(run)
	if run.State != Merging {
		t.Fatalf("the owner's approval did not settle the T3 hold: %s %q", run.State, run.MergeHold)
	}
	// a question that is not an owner-only hold records the boss's quote as before
	r3, s3, _ := held(t, landHead, "not yet")
	r3.Env.Actor = "runner"
	id, err := r3.AskAdd(Ask{Project: "www", Question: "pick a or b?"})
	if err != nil {
		t.Fatal(err)
	}
	r3.Env.Actor, r3.OwnerWords = BossName, "a"
	if err := r3.AskClose(id, true, "approved, option a"); err != nil {
		t.Fatalf("an ordinary question was refused: %v", err)
	}
	if got, _ := s3.Ask(id); got.Status != "answered" {
		t.Fatalf("ordinary question: %+v", got)
	}
}
