package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openAskOf(t *testing.T, s *SQLite) Ask {
	t.Helper()
	asks, err := s.Asks("open")
	if err != nil || len(asks) != 1 {
		t.Fatalf("open asks %v %v", asks, err)
	}
	return asks[0]
}

func heldFor(t *testing.T, hold string, mut func(*Run)) (*Runner, *SQLite, *Run) {
	t.Helper()
	r, s, run := landRunner(t, "OPEN", landHead)
	run.State, run.PRURL, run.Head, run.JudgeHead, run.MergeHold = Held, landPR, landHead, landHead, hold
	if mut != nil {
		mut(run)
	}
	putRuns(t, s, run)
	return r, s, run
}

// A held run goes to the boss unless it is the owner's: a tier hold, a refresh-limit hold, a judge HOLD and a T3 limit
// of rules e, f and g were the owner's before; a T3 limit of rules a-d (or one that cannot be read) still is.
func TestHeldAskRoute(t *testing.T) {
	for _, c := range []struct {
		name, hold string
		mut        func(*Run)
		to         string
		item       int
	}{
		{"tier hold", "tier T3 is above " + MaxMechTier + "; the owner merges", nil, AskToBoss, 0},
		{"judge HOLD", "judge HOLD", nil, AskToBoss, 0},
		{"T3 rules e and f", "T3 hard limits: e) PR state: draft; f) merge guard file", nil, AskToBoss, 0},
		{"T3 rule a", "T3 hard limits: a) deny rule removed", nil, AskToOwner, 2},
		{"T3 rules e and b", "T3 hard limits: e) PR state; b) guard test removed", nil, AskToOwner, 2},
		{"T3 unreadable", "T3 hard limits: guard path", nil, AskToOwner, 2},
		{"hand-off wait", "waits for the outside reviewer", func(x *Run) { x.Handoff = landHead }, AskToPlanner, 0},
	} {
		r, s, run := heldFor(t, c.hold, c.mut)
		r.fileHeldAsk(s, run, run.MergeHold)
		a := openAskOf(t, s)
		if a.ToWho() != c.to || a.OwnerItem != c.item {
			t.Errorf("%s: to %q item %d, want %q item %d", c.name, a.To, a.OwnerItem, c.to, c.item)
		}
	}
}

// The gate hold is the boss's, the judge-budget hold names its reserved key (item 5), a release failure its item 3, and
// the manual-criteria question is the planner's.
func TestOtherAskKindsRoute(t *testing.T) {
	r, s, run := heldFor(t, "gate infrastructure failure", nil)
	r.gateHeldAsk(s, run, "gate infrastructure failure")
	if a := openAskOf(t, s); a.ToWho() != AskToBoss {
		t.Errorf("gate hold to %q", a.To)
	}
	r, s, run = heldFor(t, "judge budget", nil)
	r.judgeBudgetAsk(s, run, "judge budget")
	if a := openAskOf(t, s); a.ToWho() != AskToOwner || a.OwnerItem != 5 {
		t.Errorf("judge budget hold to %q item %d", a.To, a.OwnerItem)
	}
}

// Only an ask to the owner reaches the owner's ask alert; the digest lists the rest apart.
func TestOwnerSurfacesSkipBossAsks(t *testing.T) {
	r, s := testRunner(t, "")
	if _, _, err := s.AddAsk(Ask{Question: "zz-boss-q", AskedBy: "runner", To: AskToBoss}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAsk(Ask{Question: "to the owner", AskedBy: "runner", To: AskToOwner, OwnerItem: 3}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddAsk(Ask{Question: "legacy row", AskedBy: "runner"}); err != nil {
		t.Fatal(err)
	}
	// every ask is old enough for the alert
	_ = s.SetCfg("ask_alert_h", "1")
	var found bool
	for _, a := range r.OwnerChecks(time.Now().Add(48 * time.Hour)) {
		if a.Kind == "hivemill-asks" {
			found = true
			if strings.Contains(a.Text, "zz-boss-q") || !strings.Contains(a.Text, "to the owner") || !strings.Contains(a.Text, "legacy row") {
				t.Errorf("owner alert: %q", a.Text)
			}
		}
	}
	if !found {
		t.Fatal("no ask alert")
	}
	d := &Digest{}
	open, _ := s.Asks("open")
	d.Asks = ownerAsks(open)
	for _, a := range open {
		if a.ToWho() != AskToOwner {
			d.BossAsks = append(d.BossAsks, a)
		}
	}
	md := d.Markdown(time.Now())
	if !strings.Contains(md, "## Open for the boss and the planner (1)") || !strings.Contains(md, "to boss") ||
		!strings.Contains(md, "to owner (list item 3)") {
		t.Errorf("digest:\n%s", md)
	}
}

// `ask add` by an agent: the planner's goes to the boss; an owner-addressed question must name an item of the owner
// list; the boss does not ask itself.
func TestAskAddRouting(t *testing.T) {
	r, s := testRunner(t, PlannerName)
	if _, err := r.AskAdd(Ask{Project: "www", Question: "which of two options?"}); err != nil {
		t.Fatal(err)
	}
	if a := openAskOf(t, s); a.ToWho() != AskToBoss || a.OwnerItem != 0 {
		t.Fatalf("planner default: %+v", a)
	}
	if _, err := r.AskAdd(Ask{Project: "www", Question: "nit?", To: AskToOwner}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "owner list") {
		t.Fatalf("the planner asked the owner without an item: %v", err)
	}
	if _, err := r.AskAdd(Ask{Project: "www", Question: "nit?", To: AskToOwner, OwnerItem: 9}); !errors.Is(err, ErrRefused) {
		t.Fatalf("item 9: %v", err)
	}
	if _, err := r.AskAdd(Ask{Project: "www", Question: "may I add the vendor SDK?", To: AskToOwner, OwnerItem: 3}); err != nil {
		t.Fatalf("an owner list item reaches the owner: %v", err)
	}
	asks, _ := s.Asks("open")
	if last := asks[len(asks)-1]; last.ToWho() != AskToOwner || last.OwnerItem != 3 {
		t.Fatalf("owner ask: %+v", last)
	}

	b, bs, _ := bossRunner(t)
	if _, err := b.AskAdd(Ask{Project: "www", Question: "pick one?"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("the boss asked the owner without an item: %v", err)
	}
	if _, err := b.AskAdd(Ask{Project: "www", Question: "pick one?", To: AskToBoss}); !errors.Is(err, ErrRefused) {
		t.Fatalf("the boss asked itself: %v", err)
	}
	if _, err := b.AskAdd(Ask{Project: "www", Question: "release 7?", OwnerItem: 3}); err != nil {
		t.Fatal(err)
	}
	if a := openAskOf(t, bs); a.ToWho() != AskToOwner || a.OwnerItem != 3 {
		t.Fatalf("boss owner ask: %+v", a)
	}
	// a proposal's command names its item: merge of an owner-only hold is item 2
	if got := actionOwnerItem([]string{"merge", "T-0001"}); got != 2 {
		t.Errorf("merge item %d", got)
	}
	if got := actionOwnerItem([]string{"resume"}); got != 4 {
		t.Errorf("resume item %d", got)
	}
}

// The role files state the one owner list; both copies stay identical.
func TestRolesCarryOwnerList(t *testing.T) {
	for _, name := range []string{"boss.md", "planner.md"} {
		a, err := Asset(name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "roles", "hivemill", name))
		if err != nil {
			t.Skip("no repo checkout around this package")
		}
		if string(a) != string(b) {
			t.Errorf("%s differs between assets and roles/hivemill", name)
		}
		if !strings.Contains(string(a), "When unsure, decide") {
			t.Errorf("%s lacks the decide-log-digest rule", name)
		}
	}
	boss, _ := Asset("boss.md")
	for i, item := range OwnerList {
		_ = item
		if !strings.Contains(string(boss), strings.Join([]string{string(rune('1' + i)), "."}, "")) {
			t.Errorf("boss.md lacks list item %d", i+1)
		}
	}
	planner, _ := Asset("planner.md")
	if !strings.Contains(string(planner), "a review command") {
		t.Error("planner.md lacks the keep-draft rule for a project with a review command")
	}
}

// A question to the boss or the planner is worded by addressee, not as the owner's.
func TestHeldAskWordedByAddressee(t *testing.T) {
	for hold, want := range map[string]string{"judge HOLD": "is held for the boss: ", "T3 hard limits: a) deny rule removed": "is held for you: "} {
		r, s, run := heldFor(t, hold, nil)
		r.fileHeldAsk(s, run, run.MergeHold)
		if q := openAskOf(t, s).Question; !strings.Contains(q, want) {
			t.Errorf("%q: %q lacks %q", hold, q, want)
		}
	}
}
