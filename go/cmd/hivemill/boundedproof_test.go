package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestBoundedProofCLI(t *testing.T) {
	t.Setenv("FACTORY_AGENT", "")
	var out, errs bytes.Buffer
	began := time.Now()
	rc := Main([]string{"gate", "exec", "200ms", "--", "bash", "-c", "sleep 30 & wait"}, strings.NewReader(""), &out, &errs)
	if rc != 124 || time.Since(began) > 3*time.Second {
		t.Fatalf("rc %d, elapsed %s, %s", rc, time.Since(began), errs.String())
	}
	// Required project commands use the ordinary proof ceiling, not the shorter baseline budget.
	if rc := Main([]string{"gate", "exec", "15m", "--", "true"}, strings.NewReader(""), &out, &errs); rc != 0 {
		t.Fatalf("normal proof ceiling refused: rc %d, %s", rc, errs.String())
	}
	if rc := Main([]string{"gate", "exec", "15m1s", "--", "true"}, strings.NewReader(""), &out, &errs); rc != 2 {
		t.Fatalf("proof ceiling not enforced: rc %d", rc)
	}
	for _, actor := range []string{"planner", "coder-t-1", "director"} {
		t.Setenv("FACTORY_AGENT", actor)
		if rc := Main([]string{"gate", "exec", "1s", "--", "true"}, strings.NewReader(""), &out, &errs); rc != 3 {
			t.Fatalf("actor %s rc %d", actor, rc)
		}
	}
}
