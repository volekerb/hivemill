package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHerdrNamesCLI(t *testing.T) {
	c, _ := standalone(t)
	out := c.ok("herdr", "names")
	var doc struct {
		Spaces []json.RawMessage `json:"spaces"`
	}
	// a new factory names only the boss tab: the boss chat is on by default
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Spaces) != 1 || !strings.Contains(out, `"tab-boss"`) {
		t.Fatalf("new factory names: %q, %v", out, err)
	}
	c.ok("boss", "stop")
	out = c.ok("herdr", "names")
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Spaces == nil || len(doc.Spaces) != 0 {
		t.Fatalf("empty factory names after boss stop: %q, %v", out, err)
	}
	for _, args := range [][]string{{"herdr"}, {"herdr", "start"}, {"herdr", "names", "extra"}} {
		if code, _, _ := c.run("", args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}
