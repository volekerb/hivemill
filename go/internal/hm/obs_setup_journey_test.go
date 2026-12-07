package hm

import (
	"net/http"
	"strings"
	"testing"
)

func TestObsFirstProjectJourneyHasOneCompleteSetupGuide(t *testing.T) {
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
		})
	}
}
