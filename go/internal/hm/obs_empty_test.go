package hm

import (
	"bytes"
	"strings"
	"testing"
)

// With an empty event log, the Machines section of Now, the Machines page and the Timeline each say what is empty
// in one muted line and draw no table.
func TestObsEmptyMachinesAndTimeline(t *testing.T) {
	r, _ := testRunner(t, "")
	now := pageBody(t, r, "/")
	sec := now[strings.Index(now, `id="machines"`):]
	if !strings.Contains(sec, "No machine has sent an event yet") || strings.Contains(sec, "<table") {
		t.Errorf("Now machines section: %.400s", sec)
	}
	mp := pageBody(t, r, "/machines")
	if !strings.Contains(mp, "No session machine has sent an event yet") || !strings.Contains(mp, "docs/machines.md") || strings.Contains(mp, "<table") {
		t.Errorf("Machines page: %.600s", mp)
	}
	h, err := r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := h.(*obsServer).tmpl.ExecuteTemplate(&b, "events", &obsPage{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "no timeline to show") || strings.Contains(b.String(), "<table") {
		t.Errorf("Timeline: %s", b.String())
	}
}
