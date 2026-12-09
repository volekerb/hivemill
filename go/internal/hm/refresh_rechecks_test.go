package hm

import (
	"strings"
	"testing"
	"time"
)

func TestRefreshSlotSurvivesRechecks(t *testing.T) {
	for _, state := range []string{Working, Gated, Judging, Judged, Merging, Held, Failed, Cancelled, Merged} {
		t.Run(state, func(t *testing.T) {
			r, s := testRunner(t, "")
			holder := &Run{Task: "T-0001", Repo: "zz-test/www", State: state}
			if err := s.PutRun(holder); err != nil {
				t.Fatal(err)
			}
			if err := s.SetMeta("refresh_slot:zz-test/www", holder.Task+" "+nowISO()); err != nil {
				t.Fatal(err)
			}
			next := &Run{Task: "T-0002", Repo: holder.Repo, State: Merging}
			got := r.refreshHolder(next)
			if Active(state) && got != holder.Task {
				t.Fatalf("%s lost the refresh slot: %q", state, got)
			}
			if !Active(state) && got != "" {
				t.Fatalf("finished or held run keeps slot: %q", got)
			}
		})
	}
}

func TestMergeWaitsForRefreshedHeadRechecks(t *testing.T) {
	f := newT3(t, t3Clean)
	holder := &Run{Task: "T-0009", Repo: f.run.Repo, State: Gated}
	if err := f.r.Store.PutRun(holder); err != nil {
		t.Fatal(err)
	}
	if err := f.r.Store.SetMeta("refresh_slot:"+strings.ToLower(holder.Repo), holder.Task+" "+nowISO()); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if len(f.merges) != 0 || !strings.Contains(f.run.MergeHold, holder.Task) {
		t.Fatalf("another PR moved the base during rechecks: merges %v hold %q", f.merges, f.run.MergeHold)
	}
	holder.State = Merged
	if err := f.r.Store.PutRun(holder); err != nil {
		t.Fatal(err)
	}
	f.r.Merge(f.run)
	if len(f.merges) != 1 {
		t.Fatalf("completed holder blocks next merge: %q", f.run.MergeHold)
	}
}

func TestCIQueuePrioritizesRefreshRechecks(t *testing.T) {
	f := newLocalCIFake(t, "none", "true")
	holder := &Run{Task: "T-0002", Repo: "zz-test/www", State: Gated}
	other := &Run{Task: "T-0003", Repo: holder.Repo, State: Merging}
	for _, run := range []*Run{holder, other} {
		if err := f.s.PutRun(run); err != nil {
			t.Fatal(err)
		}
	}
	key := "refresh_slot:" + holder.Repo
	if err := f.s.SetMeta(key, holder.Task+" "+nowISO()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := &ciJob{Task: holder.Task, Rank: 1, Order: now}
	b := &ciJob{Task: other.Task, Rank: 0, Order: now.Add(-time.Hour)}
	if got := ciSortedTasks(f, b, a); got != holder.Task+" "+other.Task {
		t.Fatalf("holder waits behind another merge: %s", got)
	}
	if err := f.s.SetMeta(key, holder.Task+" "+now.Add(-refreshSlotTTL-time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if got := ciSortedTasks(f, a, b); got != other.Task+" "+holder.Task {
		t.Fatalf("expired holder retains priority: %s", got)
	}
	if got := f.r.refreshHolder(other); got != "" {
		t.Fatalf("expired slot blocks progress: %s", got)
	}
}

func TestRefreshRechecksYieldToRedMainFix(t *testing.T) {
	r, s := testRunner(t, "")
	holder := &Run{Task: "T-0001", Repo: "zz-test/www", State: Gated}
	if err := s.PutRun(holder); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta("refresh_slot:"+holder.Repo, holder.Task+" "+nowISO()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRedMain(holder.Repo, map[string]any{"task": "T-0003"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFactoryCfg("red_main_freeze", "1"); err != nil {
		t.Fatal(err)
	}
	if got := r.refreshHolder(&Run{Task: "T-0002", Repo: holder.Repo}); got != holder.Task {
		t.Fatalf("ordinary task took repair slot: %q", got)
	}
	if got := r.refreshHolder(&Run{Task: "T-0003", Repo: holder.Repo}); got != "" {
		t.Fatalf("red-main fix waits for %q", got)
	}
}
