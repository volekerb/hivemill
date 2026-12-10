package hm

import (
	"strings"
	"testing"
	"time"
)

func slotSetup(t *testing.T, red bool, holdWhy string) (*Runner, *SQLite) {
	t.Helper()
	r, s := testRunner(t, "runner")
	if red {
		_ = s.SetRedMain("zz-test/www", map[string]any{"task": "T-FIX", "by": "x"})
		_ = s.SetFactoryCfg("red_main_freeze", "1")
	}
	_ = s.PutRun(&Run{Task: "T-HOLD", Project: "www", Repo: "zz-test/www", State: Merging, MergeHold: holdWhy})
	_ = s.SetMeta("refresh_slot:zz-test/www", "T-HOLD "+time.Now().UTC().Format(time.RFC3339))
	return r, s
}

func TestRefreshSlotFixTaskRefreshesOnRedMain(t *testing.T) {
	r, s := slotSetup(t, true, "hold: main is red; merges wait for a green push run")
	if h := r.refreshHolder(&Run{Task: "T-FIX", Repo: "zz-test/www"}); h != "" {
		t.Fatalf("fix task waits for %q", h)
	}
	if !strings.HasPrefix(s.Meta("refresh_slot:zz-test/www"), "T-FIX ") {
		t.Fatal("fix task did not take the slot")
	}
}

func TestRefreshSlotRedMainWaiterReleases(t *testing.T) {
	r, s := slotSetup(t, true, "hold: main is red; merges wait for a green push run")
	if h := r.refreshHolder(&Run{Task: "T-NEXT", Repo: "zz-test/www"}); h != "" {
		t.Fatalf("next run waits for %q", h)
	}
	if !strings.HasPrefix(s.Meta("refresh_slot:zz-test/www"), "T-NEXT ") {
		t.Fatal("next run did not take the slot")
	}
}

func TestRefreshSlotGreenMainUnchanged(t *testing.T) {
	r, s := slotSetup(t, false, "hold: main is red; merges wait for a green push run")
	if h := r.refreshHolder(&Run{Task: "T-NEXT", Repo: "zz-test/www"}); h != "T-HOLD" {
		t.Fatalf("holder = %q, want T-HOLD", h)
	}
	_ = s.SetMeta("refresh_slot:zz-test/www", "T-HOLD "+time.Now().Add(-refreshSlotTTL-time.Minute).UTC().Format(time.RFC3339))
	if h := r.refreshHolder(&Run{Task: "T-NEXT", Repo: "zz-test/www"}); h != "" {
		t.Fatalf("expired slot still held by %q", h)
	}
}
