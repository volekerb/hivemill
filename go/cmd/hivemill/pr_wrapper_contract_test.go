package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPRWrapperRejectsPassthroughArguments(t *testing.T) {
	for _, args := range [][]string{
		{"ready", "https://github.com/other/repo/pull/1"}, {"ready", "--repo", "other/repo"},
		{"create", "--title", "change", "--body", "-", "--repo", "other/repo"},
		{"ready", "--title", "change"}, {"create", "--title", "change", "--body", "inline"},
	} {
		var out, errs bytes.Buffer
		// Invalid flags must stop before consulting a runner or invoking GitHub.
		if rc := cmdPR(nil, args, strings.NewReader("body"), &out, &errs); rc != 2 {
			t.Fatalf("%v: rc=%d %s", args, rc, errs.String())
		}
	}
}
