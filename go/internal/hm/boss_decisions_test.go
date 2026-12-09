package hm

import (
	"errors"
	"strings"
	"testing"
)

func TestManualAmendment(t *testing.T) {
	const old = "Context.\n1. builds - cmd:make => exit 0\n2. label read - manual: VoiceOver capture"
	for _, c := range []struct {
		next, why string
	}{
		{"Context.\n1. builds - cmd:make => exit 0\n2. label read - manual: runtime accessibility check", ""},
		{"Context.\n1. builds - cmd:make => exit 1\n2. label read - manual: VoiceOver capture", "not manual:"},
		{"Other context.\n1. builds - cmd:make => exit 0\n2. label read - manual: runtime check", "text around"},
		{"Context.\n1. builds - cmd:make => exit 0", "adding or removing"},
		{"Context.\n1. builds - cmd:make => exit 0\n3. label read - manual: runtime check", "renumbering"},
		{"Context.\n1. builds - cmd:make => exit 0\n2. label read - test:TestLabel", "stays manual:"},
		{old, "changes no manual"},
	} {
		changes, why := manualAmendment(old, c.next)
		if c.why == "" && (why != "" || len(changes) != 1 || changes[0].ID != 2 || !strings.Contains(changes[0].Old, "VoiceOver")) {
			t.Errorf("%q: %q %+v", c.next, why, changes)
		}
		if c.why != "" && !strings.Contains(why, c.why) {
			t.Errorf("%q: %q, want %q", c.next, why, c.why)
		}
	}
	// the item form: a line that is no item is not a criterion, so it may not change either
	bullets := "- builds - cmd:make => exit 0\n- label read - manual: VoiceOver capture\nnote: keep"
	if _, why := manualAmendment(bullets, strings.Replace(bullets, "keep", "skip the build", 1)); !strings.Contains(why, "text around") {
		t.Errorf("item form note: %q", why)
	}
	if _, why := manualAmendment(bullets, strings.Replace(bullets, "VoiceOver capture", "runtime check", 1)); why != "" {
		t.Errorf("item form amendment: %q", why)
	}
}

func TestBossAddsChecks(t *testing.T) {
	for _, c := range []struct {
		old, next []string
		file      bool
		err       error
		why       string
	}{
		{[]string{"a"}, []string{"a", "b"}, false, nil, ""},
		{[]string{"a"}, []string{"b", "a"}, true, errors.New("x"), ""}, // the config list already wins over a file
		{[]string{"a", "b"}, []string{"a", "c"}, false, nil, "drops"},
		{[]string{"a"}, nil, false, nil, "drops"},
		{[]string{"a"}, []string{"a"}, false, nil, "adds no check"},
		{nil, []string{"a"}, false, nil, ""},
		{nil, []string{"a"}, true, nil, "which a config list would replace"},
		{nil, []string{"a"}, false, errors.New("no origin"), "cannot read"},
	} {
		if why := bossAddsChecks(c.old, c.next, c.file, c.err); (c.why == "") != (why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%q -> %q: %q, want %q", c.old, c.next, why, c.why)
		}
	}
}

func TestBossBudgetDefault40(t *testing.T) {
	r, s := testRunner(t, BossName)
	if err := s.AgentLive(BossName, BossName, BossName, "", "", "claude-opus-5-5", "sid-1", "/tmp", "{}"); err != nil {
		t.Fatal(err)
	}
	if why := r.BossBudgetWhy("", "40"); why != "" {
		t.Fatalf("40 at the default ceiling: %s", why)
	}
	if why := r.BossBudgetWhy("", "40.01"); !strings.Contains(why, "boss_budget_max_usd ($40.00)") {
		t.Fatalf("above the default ceiling: %q", why)
	}
}
