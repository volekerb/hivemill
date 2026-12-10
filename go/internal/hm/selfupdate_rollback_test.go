package hm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// suRollbackFix installs suMid over suOld with fake binaries, then gives the runner a factory DB whose alert_cmd the
// fake Sh records.
func suRollbackFix(t *testing.T) (*suFix, *[]string) {
	t.Helper()
	f := newSuFix(t, suOld)
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}); err != nil {
		t.Fatal(err)
	}
	_, s := testRunner(t, "")
	_ = s.SetCfg("alert_cmd", "true")
	f.r.Store = s
	f.r.Log = Log{Path: filepath.Join(f.state, "events.jsonl")}
	alerts := &[]string{}
	sh := f.r.Tools.Sh
	f.r.Tools.Sh = func(dir string, d time.Duration, env []string, argv ...string) (int, string) {
		if len(argv) > 2 && argv[0] == "sh" && argv[1] == "-c" {
			*alerts = append(*alerts, strings.Join(argv[4:], " | "))
			return 0, ""
		}
		return sh(dir, d, env, argv...)
	}
	return f, alerts
}

func suRecord(t *testing.T, state string) BuildRecord {
	t.Helper()
	rec, err := readBuildRecord(state)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestSelfUpdateRollback(t *testing.T) {
	f, alerts := suRollbackFix(t)
	if a, _ := f.installedBytes(t); !strings.HasPrefix(a, "new-") {
		t.Fatalf("setup: new build not installed: %q", a)
	}
	now := time.Unix(1795548325, 0)
	if err := f.r.Rollback(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Reason: "obs is down"}, now); err != nil {
		t.Fatal(err)
	}
	if a, b := f.installedBytes(t); a != "old-hm" || b != "old-guard" {
		t.Fatalf("previous build not restored: %q %q", a, b)
	}
	rec := suRecord(t, f.state)
	if rec.Installed != suOld || rec.PendingRestart || !rec.isBad(suMid) || rec.isBad(suOld) {
		t.Fatalf("build.json after rollback: %+v", rec)
	}
	if len(*alerts) != 1 {
		t.Fatalf("want one owner alert, got %d: %q", len(*alerts), *alerts)
	}
	al := (*alerts)[0]
	for _, want := range []string{f.r.RunnerID(), "obs is down", short(suMid)} {
		if !strings.Contains(al, want) {
			t.Errorf("alert lacks %q: %s", want, al)
		}
	}
	if h, _ := os.Hostname(); h != "" && strings.Contains(al, h) {
		t.Errorf("alert names the host: %s", al)
	}
	// nothing left to go back to: a second rollback refuses and alerts nothing
	if err := f.r.Rollback(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}, now); err == nil {
		t.Fatal("second rollback without a previous build succeeded")
	}
	if len(*alerts) != 1 {
		t.Fatalf("a refused rollback alerted: %q", *alerts)
	}
	if a, _ := f.installedBytes(t); a != "old-hm" {
		t.Fatal("refused rollback changed the install")
	}

	// a failed build or smoke also raises the owner alert
	g, galerts := suRollbackFix(t)
	if err := g.r.UpdatePassed(suMid); err != nil { // the last build passed: a new update may start
		t.Fatal(err)
	}
	g.smokeOut = "hivemill dev (git unknown)"
	g.runs = `[{"status":"completed","conclusion":"success","headSha":"` + suNew + `"}]`
	if err := g.r.SelfUpdate(SelfUpdateOpts{BinDir: g.bin, LibDir: g.lib}); err == nil || !strings.Contains(err.Error(), "smoke") {
		t.Fatalf("want smoke failure, got %v", err)
	}
	if len(*galerts) != 1 || !strings.Contains((*galerts)[0], g.r.RunnerID()) || !strings.Contains((*galerts)[0], "smoke") {
		t.Fatalf("failed smoke alert: %q", *galerts)
	}
}

func TestSelfUpdateAutoRollback(t *testing.T) {
	o := func(f *suFix) SelfUpdateOpts { return SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib} }

	// three daemon starts without a completed pass
	f, alerts := suRollbackFix(t)
	at, _ := time.Parse(time.RFC3339, suRecord(t, f.state).At)
	now := at.Add(time.Minute)
	for i := 1; i <= 2; i++ {
		if rolled, err := f.r.UpdateHealth(o(f), now, true); err != nil || rolled {
			t.Fatalf("start %d: rolled %v err %v", i, rolled, err)
		}
		if rec := suRecord(t, f.state); rec.Starts != i || !rec.PendingRestart {
			t.Fatalf("start %d: %+v", i, rec)
		}
	}
	if rolled, err := f.r.UpdateHealth(o(f), now, true); err != nil || !rolled {
		t.Fatalf("third start: rolled %v err %v", rolled, err)
	}
	if a, _ := f.installedBytes(t); a != "old-hm" {
		t.Fatalf("third start did not restore: %q", a)
	}
	if rec := suRecord(t, f.state); !rec.isBad(suMid) || rec.PendingRestart || len(*alerts) != 1 || !strings.Contains((*alerts)[0], "3 daemon starts") {
		t.Fatalf("after third start: %+v %q", rec, *alerts)
	}

	// update_health_min passes without a completed pass (health --alert: no start counted)
	g, galerts := suRollbackFix(t)
	_ = g.r.Store.SetCfg("update_health_min", "5")
	if rolled, _ := g.r.UpdateHealth(o(g), at.Add(4*time.Minute), false); rolled {
		t.Fatal("rolled back before update_health_min")
	}
	if rolled, err := g.r.UpdateHealth(o(g), at.Add(time.Hour), false); err != nil || !rolled {
		t.Fatalf("past update_health_min: rolled %v err %v", rolled, err)
	}
	if a, _ := g.installedBytes(t); a != "old-hm" || len(*galerts) != 1 || !strings.Contains((*galerts)[0], "update_health_min") {
		t.Fatalf("time rollback: %q %q", a, *galerts)
	}

	// the minutes count from the first daemon start, not the install: a late restart is not rolled back at once
	k, kalerts := suRollbackFix(t)
	_ = k.r.Store.SetCfg("update_health_min", "5")
	late := at.Add(time.Hour)
	if rolled, err := k.r.UpdateHealth(o(k), late, true); err != nil || rolled {
		t.Fatalf("late first start: rolled %v err %v", rolled, err)
	}
	if rolled, _ := k.r.UpdateHealth(o(k), late.Add(30*time.Minute), false); rolled {
		t.Fatal("health --alert rolled back a build its daemon started (the daemon judges it)")
	}
	k.r.inDaemon = true // the daemon's check after a pass that did not complete
	if rolled, _ := k.r.UpdateHealth(o(k), late.Add(4*time.Minute), false); rolled {
		t.Fatal("rolled back 4 minutes after the first start")
	}
	if rolled, err := k.r.UpdateHealth(o(k), late.Add(6*time.Minute), false); err != nil || !rolled || len(*kalerts) != 1 {
		t.Fatalf("6 minutes after the first start: rolled %v err %v alerts %q", rolled, err, *kalerts)
	}
	if k.r.UpdateReplaced(suOld) || !k.r.UpdateReplaced(suMid) {
		t.Fatal("UpdateReplaced does not see the rollback")
	}

	// a later start gets its own window: time with no daemon running is no failure
	w, _ := suRollbackFix(t)
	_ = w.r.Store.SetCfg("update_health_min", "5")
	if rolled, err := w.r.UpdateHealth(o(w), at.Add(time.Minute), true); err != nil || rolled {
		t.Fatalf("first start: rolled %v err %v", rolled, err)
	}
	if rolled, err := w.r.UpdateHealth(o(w), at.Add(2*time.Hour), true); err != nil || rolled {
		t.Fatalf("second start after a long stop: rolled %v err %v", rolled, err)
	}

	// an old daemon still finishing good passes after the install holds the clock back
	hb, _ := suRollbackFix(t)
	_ = hb.r.Store.SetCfg("update_health_min", "5")
	_ = hb.r.Heartbeat(at.Add(time.Hour))
	if rolled, _ := hb.r.UpdateHealth(o(hb), at.Add(time.Hour+4*time.Minute), false); rolled {
		t.Fatal("rolled back while the old daemon was passing")
	}
	if rolled, err := hb.r.UpdateHealth(o(hb), at.Add(time.Hour+6*time.Minute), false); err != nil || !rolled {
		t.Fatalf("6 minutes after the last good pass: rolled %v err %v", rolled, err)
	}

	// update_health_min 0 turns the time limit off
	z, _ := suRollbackFix(t)
	_ = z.r.Store.SetCfg("update_health_min", "0")
	if rolled, err := z.r.UpdateHealth(o(z), at.Add(48*time.Hour), false); err != nil || rolled {
		t.Fatalf("update_health_min 0: rolled %v err %v", rolled, err)
	}

	// off turns it off too
	_ = z.r.Store.SetCfg("update_health_min", "off")
	if rolled, err := z.r.UpdateHealth(o(z), at.Add(48*time.Hour), false); err != nil || rolled {
		t.Fatalf("update_health_min off: rolled %v err %v", rolled, err)
	}

	// a stale update.lock (its process is gone) does not block a rollback
	if err := os.WriteFile(filepath.Join(z.state, "update.lock"), []byte("999999999\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := z.r.Rollback(o(z), at.Add(48*time.Hour)); err != nil {
		t.Fatalf("rollback behind a stale lock: %v", err)
	}

	// a corrupt build.json is an error, never a silent rollback or a lost bad list
	c, _ := suRollbackFix(t)
	if err := os.WriteFile(filepath.Join(c.state, "build.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := c.r.UpdateHealth(o(c), at.Add(time.Hour), true); err == nil {
		t.Fatal("corrupt build.json: no error from UpdateHealth")
	}
	if err := c.r.SelfUpdate(o(c)); err == nil {
		t.Fatal("corrupt build.json: update went ahead")
	}

	// one completed pass clears pending_restart: later starts and time roll nothing back
	h, halerts := suRollbackFix(t)
	if rolled, _ := h.r.UpdateHealth(o(h), now, true); rolled {
		t.Fatal("first start rolled back")
	}
	if err := h.r.UpdatePassed(suOld); !errors.Is(err, ErrUpdateReplaced) { // a pass of another build clears nothing
		t.Fatalf("pass of another build: %v", err)
	}
	if !suRecord(t, h.state).PendingRestart {
		t.Fatal("a pass of another build cleared pending_restart")
	}
	if err := h.r.UpdatePassed(suMid); err != nil {
		t.Fatal(err)
	}
	if rec := suRecord(t, h.state); rec.PendingRestart || rec.Starts != 0 {
		t.Fatalf("completed pass left %+v", rec)
	}
	for i := 0; i < 4; i++ {
		if rolled, err := h.r.UpdateHealth(o(h), at.Add(24*time.Hour), true); rolled || err != nil {
			t.Fatalf("healthy build rolled back: %v %v", rolled, err)
		}
	}
	if a, _ := h.installedBytes(t); !strings.HasPrefix(a, "new-") || len(*halerts) != 0 {
		t.Fatalf("healthy build changed: %q %q", a, *halerts)
	}
}

func TestSelfUpdateSkipsBadWhilePending(t *testing.T) {
	// a second update while the last build has not passed keeps the proven previous build as previous
	f, _ := suRollbackFix(t)
	f.runs = `[{"status":"completed","conclusion":"success","headSha":"` + suNew + `"}]`
	f.smokeOut = "hivemill dev (git " + suNew[:12] + ")"
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}); err != nil {
		t.Fatal(err)
	}
	if rec := suRecord(t, f.state); rec.Installed != suNew || rec.Previous != suOld || !rec.PendingRestart {
		t.Fatalf("pending update: %+v", rec)
	}
	if err := f.r.Rollback(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.installedBytes(t); a != "old-hm" {
		t.Fatalf("rollback did not reach the proven build: %q", a)
	}
}

func TestSelfUpdateSkipsBad(t *testing.T) {
	f, _ := suRollbackFix(t)
	if err := f.r.Rollback(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib}, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.instVer = suOld // the installed binary is the old build again
	f.calls = nil
	var out strings.Builder
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "marked bad") {
		t.Fatalf("output %q", out.String())
	}
	if a, _ := f.installedBytes(t); a != "old-hm" {
		t.Fatalf("bad commit installed again: %q", a)
	}
	for _, c := range f.calls {
		if strings.Contains(c, " build ") {
			t.Fatalf("bad commit built again: %s", c)
		}
	}

	// a newer green commit is installed, and the bad list is kept
	f.runs = `[{"status":"completed","conclusion":"success","headSha":"` + suNew + `"},{"status":"completed","conclusion":"success","headSha":"` + suMid + `"}]`
	f.smokeOut = "hivemill dev (git " + suNew[:12] + ")"
	out.Reset()
	if err := f.r.SelfUpdate(SelfUpdateOpts{BinDir: f.bin, LibDir: f.lib, Out: &out}); err != nil {
		t.Fatal(err)
	}
	if a, _ := f.installedBytes(t); !strings.HasPrefix(a, "new-") {
		t.Fatalf("newer green commit not installed: %q (%s)", a, out.String())
	}
	if rec := suRecord(t, f.state); rec.Installed != suNew || !rec.PendingRestart || !rec.isBad(suMid) {
		t.Fatalf("build.json: %+v", rec)
	}
}
