package hm

import (
	"bytes"
	"strings"
	"testing"
)

// With an empty event log, the Machines section of Now, the Machines page and the Timeline each say what is empty
// in one muted line and draw no table. The v2 Machines page keeps its spawn-gate table, which reads the config and the
// DB rather than events; what it must not draw is an agents table with no agent in it.
func TestObsEmptyMachinesAndTimeline(t *testing.T) {
	t.Parallel()
	r, _ := testRunner(t, "")
	now := pageBody(t, r, "/?tab=activity")
	sec := now[strings.Index(now, `id="machines"`):]
	if !strings.Contains(sec, "No machine has an event in this view") || strings.Contains(sec, "<table") {
		t.Errorf("Now machines section: %.400s", sec)
	}
	mp := pageBody(t, r, "/machines")
	if !strings.Contains(mp, "No session machine has sent an event yet") || !strings.Contains(mp, "docs/machines.md") ||
		strings.Contains(mp, `aria-label="Agents"`) || !strings.Contains(mp, "No agent is live, queued or ended") || !strings.Contains(mp, "This machine") {
		t.Errorf("Machines page: %.600s", mp)
	}
	// with the fixture's events the tables stay and the empty lines are gone
	fx := obsFixtureHandler(t)
	if _, body := obsGet(t, fx, "/?tab=activity"); !strings.Contains(body, "gate proofs") || strings.Contains(body, "No machine has an event") {
		t.Error("Now with events lost its machines table")
	}
	if _, body := obsGet(t, fx, "/machines"); strings.Contains(body, "No session machine has sent an event yet") {
		t.Error("Machines page with events says it is empty")
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := h.(*obsServer).tmpl.ExecuteTemplate(&b, "events", &obsPage{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "nothing to show") || strings.Contains(b.String(), "<table") {
		t.Errorf("Timeline: %s", b.String())
	}
}
