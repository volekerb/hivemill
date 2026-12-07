package hm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A changed backlog is not the same cohort as the PRs that happened to merge.
// Keep the activity ratio available without presenting it as product quality.
func TestObsQualityNamesActivityAndSmallSamples(t *testing.T) {
	now := time.Now().UTC()
	evs := qualityTask(now.AddDate(0, 0, -40).Format("2006-01-02"), "T-1", "alpha", true, "judge.verdict")
	evs = append(evs, qualityTask(now.Format("2006-01-02"), "T-2", "alpha", true, "ci.red")...)
	evs = append(evs, qualityTask(now.Format("2006-01-02"), "T-3", "alpha", false, "gate.blocked", "gate.blocked")...)
	_, _, h := insightHandler(t, evs...)
	_, api := obsGet(t, h, "/api/obs/quality")
	var v struct {
		Quality QualityPage `json:"quality"`
	}
	if err := json.Unmarshal([]byte(api), &v); err != nil {
		t.Fatal(err)
	}
	if q := v.Quality; q.Merged != 1 || q.Tiles[0].Value != "100%" || q.Tiles[1].Value != "2.00" || q.Tiles[3].Value != "1.00" {
		t.Fatalf("presentation must retain measured counts: %+v", q)
	}
	body := insightPage(t, h, "/quality", "Quality")
	for _, want := range []string{"Delivery and rework activity", "Merged without judge rejection", "1 of 1 merged PRs", "Gate + judge activity per merge", "2 events / 1 merged PR", "Events can belong to unmerged work", "up 100 pts vs the previous 30 days (1 merged PR)", "Red CI rounds per merged PR"} {
		if !strings.Contains(body, want) {
			t.Errorf("quality activity lacks %q", want)
		}
	}
	for _, wrong := range []string{"Is the work getting better?", ", better", ", worse", `class="sub ok"`, `class="gauge is-`, "below 50%", "75% or more", "First-try merge rate"} {
		if strings.Contains(body, wrong) {
			t.Errorf("quality overstates the sample with %q", wrong)
		}
	}
}

func TestObsSettingsDistinguishesEffectiveAndInactiveConfiguration(t *testing.T) {
	c := newConsoleRig(t)
	roleDir := filepath.Join(c.r.Env.Home, "roles", "hivemill")
	if err := os.MkdirAll(roleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roleDir, "task.json.in"), []byte(`{"mcpServers":{"lookup":{"command":"lookup-mcp","env":{"TOKEN":"private-marker"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	body := c.do("GET", "/settings/mcp", nil, "", nil).Body.String()
	for _, want := range []string{"No MCP servers are loaded into runner-launched sessions.", "Effective session configuration", `<details id="ms-h">`, "Advanced: declared servers (inactive)", "These declarations are not loaded", "Not loaded", "lookup"} {
		if !strings.Contains(body, want) {
			t.Errorf("MCP capability state lacks %q", want)
		}
	}
	for _, wrong := range []string{"Editing here: later", "private-marker", `<form method="post"`} {
		if strings.Contains(body, wrong) {
			t.Errorf("MCP capability page exposes %q", wrong)
		}
	}
	machines := c.do("GET", "/settings/machines", nil, "", nil).Body.String()
	if !strings.Contains(machines, `<a href="/settings/machines" aria-current="true">Machines</a>`) || strings.Contains(machines, "later") || !strings.Contains(machines, "Environment variables are not recorded or editable here.") {
		t.Error("machine settings must describe supported controls and current limitations")
	}
}

func TestObsQualityMissingComparisonNamesPreviousRange(t *testing.T) {
	_, _, h := insightHandler(t, qualityTask(time.Now().UTC().Format("2006-01-02"), "T-1", "alpha", true)...)
	body := insightPage(t, h, "/quality", "Quality")
	if strings.Count(body, "No merges in the previous 30 days; comparison unavailable.") != 1 || !strings.Contains(body, "1 of 1 merged PRs") {
		t.Fatal("current merges and the missing previous comparison must remain distinct")
	}
}

func TestObsSpendUnknownWindowIsNotMeasuredZero(t *testing.T) {
	h, r := obsFixture(t)
	spendWrite(t, filepath.Join(r.Env.UserHome, ".claude", "usage-limits.json"), map[string]any{
		"seven_day_pct": 0, "updated_at": time.Now().Unix(),
	})
	_, page := obsGet(t, h, "/spend")
	lim := spendPart(t, page, `<section class="panel sp-limits"`, "</section>")
	five := spendPart(t, lim, `<span class="k">5-hour usage</span>`, `<div class="meter">`)
	week := spendPart(t, lim, `<span class="k">Weekly usage</span>`, `</div>`)
	if strings.Contains(five, "<meter") || strings.Contains(five, `class="mticks"`) || strings.Contains(five, `chip ok`) {
		t.Errorf("unknown reading is encoded as capacity: %s", five)
	}
	if !strings.Contains(five, `class="nobar"`) || !strings.Contains(five, "no reading") || !strings.Contains(five, "Check usage settings") || !strings.Contains(five, "reload") {
		t.Errorf("unknown reading lacks its distinct state and recovery: %s", five)
	}
	if !strings.Contains(week, `<meter `) || !strings.Contains(week, `value="0" aria-label="Weekly usage">0%</meter>`) || !strings.Contains(week, `<span class="chip ok">OK</span>`) || strings.Contains(week, `class="nobar"`) {
		t.Errorf("an observed zero is a valid meter reading: %s", week)
	}
}
