package hm

import (
	"encoding/json"
	"testing"
)

// T-2503: every role settings template keeps the 5m prompt cache TTLs and the 60 percent compaction
// override, so an edit cannot raise the cost of every session unnoticed.
func TestRoleSettingsCostLimits(t *testing.T) {
	for _, name := range []string{"boss.json.in", "planner.json.in", "task.json.in", "task-judge.json.in"} {
		raw, err := Asset(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var d struct {
			PromptCacheTtl         string `json:"promptCacheTtl"`
			SubagentPromptCacheTtl string `json:"subagentPromptCacheTtl"`
			Env                    map[string]string
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if d.PromptCacheTtl != "5m" {
			t.Errorf("%s: promptCacheTtl = %q, want 5m", name, d.PromptCacheTtl)
		}
		if d.SubagentPromptCacheTtl != "5m" {
			t.Errorf("%s: subagentPromptCacheTtl = %q, want 5m", name, d.SubagentPromptCacheTtl)
		}
		if got := d.Env["CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"]; got != "60" {
			t.Errorf("%s: env CLAUDE_AUTOCOMPACT_PCT_OVERRIDE = %q, want 60", name, got)
		}
	}
}
