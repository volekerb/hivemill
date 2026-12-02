package main

import (
	"bytes"
	"testing"
)

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"--mode", "bad"}, {"--mode", "head", "unexpected"}, {"--unknown"}} {
		var out, errs bytes.Buffer
		if code := command(args, &out, &errs); code != 2 || errs.Len() == 0 {
			t.Fatalf("%v: %d %q", args, code, errs.String())
		}
	}
}
