package hm

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

// machineRow is the Machines table row of one machine in the Now page's HTML.
func machineRow(t *testing.T, body, machine string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<tr><td><a href="[^"]*">` + regexp.QuoteMeta(machine) + `</a></td>.*?</tr>`).FindString(body)
	if m == "" {
		t.Fatalf("no Machines row for %s", machine)
	}
	return m
}

func TestObsMachinesFreshness(t *testing.T) {
	h := obsFixtureHandler(t)
	srv := h.(*obsServer)
	_, raw := obsGet(t, h, "/api/obs/now")
	var api struct {
		Page struct {
			Machines []struct {
				Machine, Last, Pulled string
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &api); err != nil {
		t.Fatal(err)
	}
	last := map[string]time.Time{}
	for _, m := range api.Page.Machines {
		last[m.Machine] = parseTS(m.Last)
	}
	a, b := last["box-a"], last["box-b"]
	if a.IsZero() || b.IsZero() {
		t.Fatalf("fixture machines: %v", last)
	}
	// The clock sits 5 minutes after the newer log and well past the limit after the older one.
	newer, older := "box-b", "box-a"
	if a.After(b) {
		newer, older = older, newer
	}
	clock := last[newer].Add(5 * time.Minute)
	if last[older].After(clock.Add(-obsStaleAfter - time.Minute)) {
		t.Fatal("fixture logs are too close to tell fresh from stale")
	}
	srv.now = func() time.Time { return clock }
	for _, theme := range []string{"light", "dark"} {
		_, body := obsGet(t, h, "/?tab=activity&theme="+theme)
		if !strings.Contains(body, `data-theme="`+theme+`"`) {
			t.Errorf("theme %s not applied", theme)
		}
		fresh, stale := machineRow(t, body, newer), machineRow(t, body, older)
		if !strings.Contains(fresh, "5m ago") || strings.Contains(fresh, "stale") {
			t.Errorf("%s: fresh row %s", theme, fresh)
		}
		if !strings.Contains(stale, " ago") || strings.Count(stale, "stale") < 1 || !strings.Contains(stale, `<span class="warn">stale</span>`) {
			t.Errorf("%s: stale row %s", theme, stale)
		}
		// A row with no time (the own log has no pulled time) shows "-" and no age in that cell.
		for _, row := range []string{fresh, stale} {
			cells := regexp.MustCompile(`<td[^>]*>.*?</td>`).FindAllString(row, -1)
			for _, c := range cells[2:4] {
				if strings.Contains(c, ">-<") || strings.HasSuffix(c, "-</td>") {
					if strings.Contains(c, "ago") || strings.Contains(c, "stale") {
						t.Errorf("%s: empty cell has an age: %s", theme, c)
					}
				}
			}
		}
	}
}

func TestObsFreshnessEmpty(t *testing.T) {
	if age, stale := obsFreshness("", time.Now()); age != "" || stale {
		t.Errorf("empty time: %q %v", age, stale)
	}
	now := time.Now().Truncate(time.Second)
	if _, stale := obsFreshness(now.Add(-obsStaleAfter).Format(time.RFC3339), now); stale {
		t.Error("exactly at the limit is not stale")
	}
	if _, stale := obsFreshness(now.Add(-obsStaleAfter-time.Minute).Format(time.RFC3339), now); !stale {
		t.Error("past the limit is stale")
	}
}
