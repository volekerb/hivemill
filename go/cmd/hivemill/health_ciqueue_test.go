package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"factory/go/internal/hm"
)

func TestHealthListsCIQueue(t *testing.T) {
	c, home := standalone(t)
	env := hm.Env{Home: home, UserHome: t.TempDir()}
	r, err := hm.NewRunner(env, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Store.Close()
	if err := r.Heartbeat(time.Now()); err != nil {
		t.Fatal(err)
	}
	_, before, _ := c.run("", "health")
	if strings.Contains(before, "local CI") {
		t.Fatalf("no job, no line:\n%s", before)
	}

	dir := filepath.Join(env.StateDir(), "localci")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	queued := time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
	for name, body := range map[string]string{
		"T-0001": `{"Task":"T-0001","Queued":"` + queued + `","Reason":"slots full on this machine: 1/1 running (T-0009)"}`,
		"T-0002": `{"Task":"T-0002","Machine":"w1","Queued":"` + queued + `","Reason":"machine down: no route"}`,
		"T-0003": `{"Task":"T-0003","Machine":"w1","Queued":"` + queued + `","Started":"` + queued + `"}`,
		"T-0004": `{"Task":"T-0004","Machine":"w1","Queued":"` + queued + `","Failed":"bad clone","StartFailed":true,"Reason":"start failed: bad clone"}`,
		// started on this machine, and its process is gone
		"T-0005": `{"Task":"T-0005","Dir":"` + filepath.Join(dir, "none") + `","Queued":"` + queued + `","Started":"` + queued + `"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, out, errs := c.run("", "health")
	lines := strings.Split(out, "\n")
	if len(lines) < 6 || !strings.HasPrefix(lines[0], "last good pass ") || !strings.HasSuffix(lines[0], " ago; drain false") {
		t.Fatalf("output:\n%s%s", out, errs)
	}
	for i, want := range [][2]string{
		{"local CI: T-0001 on this machine queued 1h0m", ": slots full on this machine: 1/1 running (T-0009)"},
		{"local CI: T-0002 on w1 queued 1h0m", ": machine down: no route"},
		{"local CI: T-0003 on w1 running 1h0m", "s"},
		{"local CI: T-0004 on w1 queued 1h0m", ": start failed: bad clone"},
		{"local CI: T-0005 on this machine queued 1h0m", ": gone without a result; waiting for the next look"},
	} {
		if l := lines[i+1]; !strings.HasPrefix(l, want[0]) || !strings.HasSuffix(l, want[1]) {
			t.Errorf("line %d: %q", i+1, l)
		}
	}
}
