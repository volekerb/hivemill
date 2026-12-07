package hm

import (
	"encoding/json"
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
	// approving words that name another question, ask to hold it, or say not to merge are refused too
	for _, w := range []string{fmt.Sprintf("approve %d", a.ID+100), fmt.Sprintf("hold %d fix the merge script first", a.ID), "don't merge it yet",
		"don’t merge it yet", "can't ship this", fmt.Sprintf("approve %d but hold the deploy", a.ID), "fix the merge script first",
		fmt.Sprintf("merge %d", a.ID+1), "approve T-2290", "yes, fix the merge script first", "merge after the guard fix lands", "okay"} {
		r.OwnerWords, r.OwnerWordsSHA = w, ""
		if err := r.AskClose(a.ID, true, "approved"); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v, want refused", w, err)
		}
		if got, _ := s.Ask(a.ID); got.Status != "open" {
			t.Fatalf("%q: the refused answer was stored: %+v", w, got)
		}
	}
	// an approving fragment quoted from a message that refuses is refused too
	said := fmt.Sprintf("do not approve %d yet, wait for the guard fix", a.ID)
	r.OwnerWords, r.OwnerWordsSHA = fmt.Sprintf("approve %d", a.ID), "frag"
	setOwnerSaid(t, s, ownerSaid{Text: said, SHA256: "frag"})
	if err := r.AskClose(a.ID, true, "approved"); !errors.Is(err, ErrRefused) {
		t.Errorf("fragment of %q: %v, want refused", said, err)
	}
	// the owner's whole message must be that approval: a question, a condition, a withdrawal, another question whose
	// number starts with this one, or anything else around it is refused
	for _, said := range []string{fmt.Sprintf("approve %d after the guard fix lands", a.ID), fmt.Sprintf("approve %d for staging only", a.ID),
		fmt.Sprintf("Approve %d. But only after the guard fix lands.", a.ID), fmt.Sprintf("Approve %d. Thanks. Actually no, hold it until CI is green.", a.ID),
		fmt.Sprintf("Should I approve %d?", a.ID), fmt.Sprintf("approve %d?", a.ID), fmt.Sprintf("Approve %d. Actually, close the PR instead.", a.ID),
		fmt.Sprintf("approve %d1", a.ID), fmt.Sprintf("approve %d approve %d", a.ID, a.ID+1)} {
		setOwnerSaid(t, s, ownerSaid{Text: said, SHA256: "frag"})
		if err := r.AskClose(a.ID, true, "approved"); !errors.Is(err, ErrRefused) {
			t.Errorf("fragment of %q: %v, want refused", said, err)
		}
	}
	// the message the quote came from must be found: words with no recorded message are refused
	r.OwnerWordsSHA = "gone"
	if err := r.AskClose(a.ID, true, "approved"); !errors.Is(err, ErrRefused) {
		t.Errorf("unrecorded message: %v, want refused", err)
	}
	r.OwnerWordsSHA = "frag"
	setOwnerSaid(t, s, ownerSaid{Text: fmt.Sprintf("Yes, approve  #%d, thanks.", a.ID), SHA256: "frag"})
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
	if err := r.AskClose(a.ID, true, "approved, the owner said approve"); err != nil { // courtesy words around it are fine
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

// setOwnerSaid records the owner prompts the boss can quote.
func setOwnerSaid(t *testing.T, s *SQLite, said ...ownerSaid) {
	t.Helper()
	b, err := json.Marshal(said)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("boss_said", string(b)); err != nil {
		t.Fatal(err)
	}
}
