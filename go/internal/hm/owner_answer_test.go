package hm

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// Owner decision 2026-12-10: one "approve all" settles every open hold it covers, instead of being used up by the
// first one. The boss answers each covered question with the same quote (`hivemill ask answer N --owner-words`).

// answerFix files n open questions asked a minute ago and returns their ids.
func answerFix(t *testing.T, n int) (*Runner, *SQLite, []int64) {
	t.Helper()
	r, s, _ := bossRunner(t)
	r.Env.Actor = "runner"
	var ids []int64
	for i := 0; i < n; i++ {
		id, err := r.AskAdd(Ask{Project: "www", Ref: fmt.Sprintf("held:T-%d:1", 10+i), Question: fmt.Sprintf("T-%d is held for you", 10+i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	backdate(t, s)
	return r, s, ids
}

func backdate(t *testing.T, s *SQLite) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE hm_asks SET asked=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
}

// ownerSays records the owner's message in the boss pane and makes the boss quote it whole.
func ownerSays(t *testing.T, r *Runner, text string) {
	t.Helper()
	now := time.Now()
	r.recordOwnerSaid("sid-1", text, now)
	r.Env.Actor, r.OwnerWords, r.OwnerWordsSHA = BossName, "", ""
	if err := r.AcceptOwnerWords(text, now); err != nil {
		t.Fatal(err)
	}
}

func answerOK(t *testing.T, r *Runner, id int64) {
	t.Helper()
	if err := r.AskClose(id, true, "approved"); err != nil {
		t.Fatalf("question #%d: %v", id, err)
	}
	a, err := r.Store.(*SQLite).Ask(id)
	if err != nil || a.Status != "answered" || a.AnsweredBy != "owner" {
		t.Fatalf("question #%d: %+v %v", id, a, err)
	}
}

func answerRefused(t *testing.T, r *Runner, id int64, why string) {
	t.Helper()
	err := r.AskClose(id, true, "approved")
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), why) {
		t.Fatalf("question #%d: %v, want a refusal with %q", id, err, why)
	}
	if a, err := r.Store.(*SQLite).Ask(id); err != nil || a.Status != "open" {
		t.Fatalf("a refused answer closed question #%d: %+v %v", id, a, err)
	}
}

func TestOwnerAnswerApproveAll(t *testing.T) {
	t.Run("approve all 3 settles each of three holds once", func(t *testing.T) {
		r, s, ids := answerFix(t, 3)
		ownerSays(t, r, "approve all 3")
		for _, id := range ids {
			answerOK(t, r, id)
		}
		used := s.Meta(ownerMergeUsed)
		said := r.ownerSaidID(r.OwnerWordsSHA)
		for _, id := range ids {
			if !strings.Contains(used, fmt.Sprintf("%s #%d", said, id)) {
				t.Fatalf("question #%d not recorded as settled by the message: %q", id, used)
			}
		}
		if !r.ownerMessageUsed(said) {
			t.Fatal("the message is not spent for direct commands")
		}
	})
	t.Run("yes to all and approve all settle every open hold", func(t *testing.T) {
		for _, text := range []string{"yes to all", "approve all", "ok, approve all."} {
			r, _, ids := answerFix(t, 2)
			ownerSays(t, r, text)
			for _, id := range ids {
				answerOK(t, r, id)
			}
		}
	})
	t.Run("approve all 4 with three open refuses", func(t *testing.T) {
		r, _, ids := answerFix(t, 3)
		ownerSays(t, r, "approve all 4")
		for _, id := range ids {
			answerRefused(t, r, id, "while 3 questions were open")
		}
	})
	t.Run("both with three open refuses", func(t *testing.T) {
		r, _, ids := answerFix(t, 3)
		ownerSays(t, r, "approve both")
		answerRefused(t, r, ids[0], "\"both\" while 3")
	})
	t.Run("named numbers settle exactly those", func(t *testing.T) {
		r, _, ids := answerFix(t, 3)
		ownerSays(t, r, fmt.Sprintf("approve %d and %d", ids[0], ids[2]))
		answerOK(t, r, ids[0])
		answerRefused(t, r, ids[1], "not this question")
		answerOK(t, r, ids[2])
	})
	t.Run("hash numbers settle exactly those", func(t *testing.T) {
		r, _, ids := answerFix(t, 3)
		ownerSays(t, r, fmt.Sprintf("approve #%d, #%d", ids[1], ids[2]))
		answerRefused(t, r, ids[0], "not this question")
		answerOK(t, r, ids[1])
		answerOK(t, r, ids[2])
	})
	t.Run("a bare approval settles one question", func(t *testing.T) {
		for _, text := range []string{"approved", "yes", "merge it"} {
			r, _, ids := answerFix(t, 2)
			ownerSays(t, r, text)
			answerOK(t, r, ids[0])
			answerRefused(t, r, ids[1], "already settled another question")
		}
	})
	t.Run("a longer approval settles one question", func(t *testing.T) {
		r, _, ids := answerFix(t, 2)
		ownerSays(t, r, "Approve 22, the error text is minor")
		answerOK(t, r, ids[0])
		answerRefused(t, r, ids[1], "already settled another question")
	})
	t.Run("the same message twice on one question refuses", func(t *testing.T) {
		r, s, ids := answerFix(t, 2)
		ownerSays(t, r, "approve all")
		answerOK(t, r, ids[0])
		if _, err := s.db.Exec(`UPDATE hm_asks SET status='open' WHERE id=?`, ids[0]); err != nil { // asked again
			t.Fatal(err)
		}
		answerRefused(t, r, ids[0], "already settled this question")
	})
	t.Run("a question asked after the message is not covered by all", func(t *testing.T) {
		r, s, ids := answerFix(t, 2)
		ownerSays(t, r, "approve all")
		r.Env.Actor = "runner"
		late, err := r.AskAdd(Ask{Project: "www", Ref: "held:T-99:1", Question: "T-99 is held for you"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE hm_asks SET asked=? WHERE id=?`, time.Now().Add(time.Minute).UTC().Format(time.RFC3339), late); err != nil {
			t.Fatal(err)
		}
		r.Env.Actor = BossName
		answerOK(t, r, ids[0])
		answerRefused(t, r, late, "asked after the owner's message")
		answerOK(t, r, ids[1])
	})
	t.Run("a negation or condition approves nothing", func(t *testing.T) {
		for _, text := range []string{"approve all but 2", "don't approve", "approve all if CI passes", "approve all?", "no, wait"} {
			r, _, ids := answerFix(t, 3)
			ownerSays(t, r, text)
			answerRefused(t, r, ids[0], "no plain approval")
		}
	})
	t.Run("a message the owner typed after stops reuse", func(t *testing.T) {
		r, _, ids := answerFix(t, 2)
		ownerSays(t, r, "approve all")
		sha := r.OwnerWordsSHA
		answerOK(t, r, ids[0])
		r.recordOwnerSaid("sid-1", "wait", time.Now())
		r.OwnerWords, r.OwnerWordsSHA = "approve all", sha
		answerRefused(t, r, ids[1], "typed again")
	})
	t.Run("a message used by a direct command is spent", func(t *testing.T) {
		r, _, ids := answerFix(t, 2)
		ownerSays(t, r, "approve all")
		if err := r.useOwnerMessage(r.ownerSaidID(r.OwnerWordsSHA)); err != nil {
			t.Fatal(err)
		}
		answerRefused(t, r, ids[0], "already used for another command")
	})
	t.Run("a held run's PR number names its question", func(t *testing.T) {
		r, s, ids := answerFix(t, 2)
		run := &Run{Task: "T-10", Project: "www", Round: 1, State: Held, PRURL: "https://github.com/zz-test/www/pull/1712"}
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE hm_asks SET ref=? WHERE id=?`, heldRef(run), ids[0]); err != nil {
			t.Fatal(err)
		}
		ownerSays(t, r, "merge 1712")
		answerRefused(t, r, ids[1], "not this question")
		answerOK(t, r, ids[0])
	})
	t.Run("a number that is no open question refuses the whole message", func(t *testing.T) {
		r, _, ids := answerFix(t, 2)
		ownerSays(t, r, fmt.Sprintf("approve %d and 999", ids[0]))
		answerRefused(t, r, ids[0], "names 999, which is no question open")
	})
	t.Run("a number that is a question and another hold's PR refuses", func(t *testing.T) {
		r, s, ids := answerFix(t, 2)
		run := &Run{Task: "T-11", Project: "app", Round: 1, State: Held, PRURL: fmt.Sprintf("https://github.com/zz-test/app/pull/%d", ids[0])}
		if err := s.PutRun(run); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`UPDATE hm_asks SET ref=? WHERE id=?`, heldRef(run), ids[1]); err != nil {
			t.Fatal(err)
		}
		ownerSays(t, r, fmt.Sprintf("approve %d", ids[0]))
		answerRefused(t, r, ids[0], "fits 2 open questions")
		answerRefused(t, r, ids[1], "fits 2 open questions")
	})
	t.Run("a non-approving answer spends nothing", func(t *testing.T) {
		r, s, ids := answerFix(t, 2)
		ownerSays(t, r, "don't approve, fix the error text")
		if err := r.AskClose(ids[0], true, "fix the error text first"); err != nil {
			t.Fatal(err)
		}
		if s.Meta(ownerMergeUsed) != "" {
			t.Fatalf("a non-approving answer spent the message: %q", s.Meta(ownerMergeUsed))
		}
	})
}

func TestOwnerAnswerAllKeepsT3Rule(t *testing.T) {
	setup := func(t *testing.T, text string) (*carryFixture, int64) {
		c := newLimitHold(t)
		if err := c.s.SetMeta("boss_sid", "sid-1"); err != nil {
			t.Fatal(err)
		}
		backdate(t, c.s)
		ownerSays(t, c.r, text)
		open, err := c.s.Asks("open")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range open {
			if a.Ref == heldRef(c.run) {
				return c, a.ID
			}
		}
		t.Fatalf("no held question in %+v", open)
		return nil, 0
	}
	c, id := setup(t, "yes to all")
	if err := c.r.AskClose(id, true, "approved"); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "T3 hard limit") {
		t.Fatalf("\"yes to all\" settled a T3 hard limit: %v", err)
	}
	c, id = setup(t, "approve all")
	if err := c.r.AskClose(id, true, "approved"); err != nil {
		t.Fatalf("\"approve all\" did not settle a T3 hard limit: %v", err)
	}
}
