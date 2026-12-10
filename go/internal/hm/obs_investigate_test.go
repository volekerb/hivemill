package hm

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func investigationFixture() (*obsPage, *TraceV1, time.Time) {
	tr := &TraceV1{Trace: Trace{Steps: []TraceStep{step(0, "task.dispatched", "", "dispatched"), step(3, "gate.passed", "task", "gate passed"), step(5, "ci.red", "task", "CI red"), step(6, "prompt.sent", "task", "prompt sent: ci prompts/T-1/002.txt")}}, Prompts: map[int]*TracePrompt{3: {Text: "Repair the failing check", Chars: 24}}}
	p := &obsPage{Task: &ObsTask{Key: "box-a/T-1"}, Sel: url.Values{}, Theme: "light", Days: 30}
	now := time.Date(2026, 11, 27, 9, 10, 0, 0, time.UTC)
	return p, tr, now
}

func TestInvestigationSelectionAndUnknownEvidence(t *testing.T) {
	p, tr, now := investigationFixture()
	v := buildInvestigation(p, tr, now)
	if v.Selected.Kind != "ci.red" {
		t.Fatalf("default selection: %+v", v.Selected)
	}
	id := investigationID(tr.Steps[3])
	p.Sel.Set("step", id)
	v = buildInvestigation(p, tr, now)
	if v.Selected.Prompt == nil || v.Selected.Attempt != 1 {
		t.Fatal("prompt or attempt lost")
	}
	tr.Steps = append(tr.Steps, step(7, "gate.passed", "task", "gate passed"))
	if got := buildInvestigation(p, tr, now).Selected; got == nil || got.ID != id {
		t.Fatal("appending events changed selection")
	}
	p.Sel.Set("step", "gone")
	if v = buildInvestigation(p, tr, now); !v.Missing || v.Selected != nil {
		t.Fatal("unknown selection silently substituted")
	}
}

func TestInvestigationTimingAndCostCoverage(t *testing.T) {
	p, tr, now := investigationFixture()
	p.Sessions = []*ObsSession{{ID: "known", CostKnown: true, Usage: SessUsage{USD: 1.5}}, {ID: "missing"}}
	v := buildInvestigation(p, tr, now)
	if len(v.Lanes) != 2 || v.Lanes[0].Spans[0].Width != 300 || v.Lanes[1].Spans[0].Width != 700 {
		t.Fatalf("stage residence: %+v", v.Lanes)
	}
	if v.Known != 1 || v.USD != 1.5 {
		t.Fatalf("coverage: %+v", v)
	}
	tr.UsageRead = ObsUsageRead{Refreshing: true}
	if v = buildInvestigation(p, tr, now); v.Known != 0 || v.USD != 0 {
		t.Fatal("pending read counted as priced")
	}
	tr.Steps[1].TS = "broken"
	if v = buildInvestigation(p, tr, now); len(v.Lanes) != 0 || !strings.Contains(v.TimingNote, "unavailable") {
		t.Fatal("invalid timing drew spans")
	}
}

func TestInvestigationBoundedStepsAndTheme(t *testing.T) {
	p, tr, now := investigationFixture()
	for i := 7; i < 150; i++ {
		tr.Steps = append(tr.Steps, step(i, "gate.deferred", "task", "waiting"))
	}
	p.Sel.Set("offset", "90")
	v := buildInvestigation(p, tr, now.Add(4*time.Hour))
	if len(v.Steps) > 60 || v.Previous == "" {
		t.Fatal("step list unbounded or unpageable")
	}
	p.Sel.Set("view", "investigate")
	p.Sel.Set("step", "evidence")
	u, _ := url.Parse(p.ThemeQ("dark"))
	if u.Query().Get("step") != "evidence" || u.Query().Get("view") != "investigate" {
		t.Fatal("theme lost selection")
	}
}

func TestInvestigationPageAndSafePrompt(t *testing.T) {
	r, _ := summaryRunner(t)
	body := pageBody(t, r, "/task?k=box-a%2FT-4&view=investigate&theme=light")
	for _, want := range []string{`<section class="investigation" aria-label="Task investigation">`, `Selected step / evidence`, `Stage residence from recorded transitions`, `Full task history &amp; decisions`, `Machine resources &amp; capacity`, `Model-priced estimates, not actual billed spend`, `aria-label="Work"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, `investigation-page`) {
		t.Error("the investigate view scopes its own look; every page shares one")
	}
	missing := pageBody(t, r, "/task?k=box-a%2FT-4&view=investigate&step=gone")
	if !strings.Contains(missing, "Selected evidence is unavailable") {
		t.Fatal("missing selected evidence not reported")
	}
	if strings.Contains(body, `<script`) || strings.Contains(body, `style="`) {
		t.Fatal("investigation broke no-script/no-inline-style contract")
	}
}

func TestInvestigationRetainsPromptRedaction(t *testing.T) {
	_, get := redactFixture(t, func(dir string) string {
		f := filepath.Join(dir, "terms.txt")
		if err := os.WriteFile(f, []byte("Acme Corp"), 0600); err != nil {
			t.Fatal(err)
		}
		return f
	})
	var tr TraceV1
	if err := json.Unmarshal([]byte(get("/api/obs/v1/task?k=box-a%2FT-4")), &tr); err != nil {
		t.Fatal(err)
	}
	for _, st := range tr.Steps {
		if st.Kind == "prompt.sent" {
			body := get("/task?k=box-a%2FT-4&view=investigate&step=" + investigationID(st))
			if strings.Contains(strings.ToLower(body), "acme") || !strings.Contains(body, "[redacted]") {
				t.Fatal("inspector bypassed prompt redaction")
			}
			return
		}
	}
	t.Fatal("fixture did not contain prompt")
}
