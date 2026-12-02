package hm

import (
	"fmt"
	"strings"
	"testing"
)

func TestPRTransitionReadFailsClosed(t *testing.T) {
	good := `{"data":{"repository":{"pullRequest":{"state":"CLOSED","timelineItems":{"filteredCount":1,"nodes":[{"__typename":"ClosedEvent","id":"close-1"}]}}}}}`
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"closed", good, true},
		{"new open", `{"data":{"repository":{"pullRequest":{"state":"OPEN","timelineItems":{"filteredCount":0,"nodes":[]}}}}}`, true},
		{"invalid JSON", "{", false}, {"absent repository", `{"data":{"repository":null}}`, false},
		{"partial errors", strings.Replace(good, `{"data":`, `{"errors":[{"message":"partial"}],"data":`, 1), false},
		{"missing count", strings.Replace(good, `"filteredCount":1,`, "", 1), false},
		{"missing id", strings.Replace(good, `"close-1"`, `""`, 1), false},
		{"inconsistent state", strings.Replace(good, `"CLOSED"`, `"OPEN"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tool := Tools{GH: func(_ string, args ...string) (int, string, string) {
				if len(args) != 4 || args[0] != "api" || args[1] != "graphql" || !strings.Contains(args[3], "CLOSED_EVENT,REOPENED_EVENT") {
					t.Fatalf("unexpected query %v", args)
				}
				return 0, tc.body, ""
			}}
			_, err := readPRTransition(tool, "https://github.com/zz-test/www/pull/1")
			if (err == nil) != tc.valid {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestPRTransitionRejectsInterveningCycles(t *testing.T) {
	read := func(state string, count int, kind, id string) *prTransition {
		nodes := "[]"
		if count > 0 {
			nodes = fmt.Sprintf(`[{"__typename":%q,"id":%q}]`, kind, id)
		}
		body := fmt.Sprintf(`{"data":{"repository":{"pullRequest":{"state":%q,"timelineItems":{"filteredCount":%d,"nodes":%s}}}}}`, state, count, nodes)
		got, err := readPRTransition(Tools{GH: func(string, ...string) (int, string, string) { return 0, body, "" }}, "https://github.com/zz-test/www/pull/1")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := read("OPEN", 0, "", "")
	if !read("CLOSED", 1, "ClosedEvent", "ours").oneCloseAfter(before) {
		t.Fatal("single closure rejected")
	}
	if read("CLOSED", 3, "ClosedEvent", "human").oneCloseAfter(before) {
		t.Fatal("intervening cycle accepted")
	}
	reopened := read("OPEN", 2, "ReopenedEvent", "reopened")
	if !read("CLOSED", 3, "ClosedEvent", "new-close").oneCloseAfter(reopened) {
		t.Fatal("later own closure rejected")
	}
}
