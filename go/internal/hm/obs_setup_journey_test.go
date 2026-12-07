package hm

import (
	"net/http"
	"strings"
	"testing"
)

func TestObsFirstProjectJourneyHasOneCompleteSetupGuide(t *testing.T) {
	t.Parallel()
	c := newConsoleRig(t)
	for _, table := range []string{"tasks", "goals", "projects"} {
		if _, err := c.sq.db.Exec("DELETE FROM " + table); err != nil {
			t.Fatal(err)
		}
	}
	const guide = `href="https://github.com/volekerb/hivemill/blob/main/docs/first-project.md"`
	for _, path := range []string{"/settings/projects", "/tasks", "/goals"} {
		t.Run(path, func(t *testing.T) {
			w := c.do(http.MethodGet, path, nil, "", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
			body := w.Body.String()
			if strings.Count(body, guide) != 1 {
				t.Errorf("%s must expose one complete setup guide without signing in", path)
			}
			if !strings.Contains(body, "Open setup guide") {
				t.Errorf("%s setup link has no clear action", path)
			}
			if strings.Contains(body, `hivemill task add --goal G-001 --title`) {
				t.Error("incomplete task command omits required spec and acceptance")
			}
			for _, intro := range []string{"Matches each task’s latest recorded activity.", "activity first.", "Tasks grouped by state", "Open prompts and actions for any started task", "Goals that wait for you come first."} {
				if strings.Contains(body, intro) {
					t.Errorf("empty %s describes a nonexistent list: %q", path, intro)
				}
			}
		})
	}
	// An explicit filter still needs its context even when the factory is empty.
	for _, tc := range []struct{ path, intro string }{
		{"/tasks?days=7", "Matches each task’s latest recorded activity."},
		{"/tasks?q=missing", "Open prompts and actions for any started task"},
		{"/goals?show=needs", "Goals that wait for you come first."},
		{"/goals?project=missing", "Goals that wait for you come first."},
	} {
		w := c.do(http.MethodGet, tc.path, nil, "", nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), tc.intro) {
			t.Errorf("filtered %s lost its list or range context", tc.path)
		}
	}
}
