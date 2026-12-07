package citools

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/walltime_jobs.json is the recorded `gh run view 44058493935 --json jobs` (v0.5.0), without steps and URLs.
func walltimeFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/walltime_jobs.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseWalltimeRecordedRun(t *testing.T) {
	got, err := parseWalltime(walltimeFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	want := walltime{Jobs: 26, Sum: 9367 * time.Second, Longest: 1227 * time.Second, Name: "unittest-shard (7)"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseWalltimeSkipsAndRefusals(t *testing.T) {
	// A skipped job can end before it starts; it must not lower the sum.
	got, err := parseWalltime([]byte(`{"jobs":[
		{"name":"a","conclusion":"success","startedAt":"2026-01-01T00:00:00Z","completedAt":"2026-01-01T00:01:00Z"},
		{"name":"b","conclusion":"skipped","startedAt":"2026-01-01T00:00:05Z","completedAt":"2026-01-01T00:00:04Z"}]}`))
	if err != nil || got.Jobs != 1 || got.Sum != time.Minute {
		t.Fatalf("got %+v, %v", got, err)
	}
	for name, data := range map[string]string{
		"not json":   `x`,
		"no jobs":    `{"jobs":[]}`,
		"unfinished": `{"jobs":[{"name":"a","conclusion":"","startedAt":"2026-01-01T00:00:00Z","completedAt":"0001-01-01T00:00:00Z"}]}`,
	} {
		if _, err := parseWalltime([]byte(data)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestWalltimeMain(t *testing.T) {
	fixture := walltimeFixture(t)
	var calls []string
	fake := func(list string) commandFunc {
		return func(name string, args ...string) ([]byte, error) {
			call := name + " " + strings.Join(args, " ")
			calls = append(calls, call)
			switch {
			case call == "git rev-parse --verify v0.5.0^{commit}":
				return []byte("abc123\n"), nil
			case strings.HasPrefix(call, "gh run list "):
				return []byte(list), nil
			case call == "gh run view 7 --json jobs":
				return fixture, nil
			}
			return nil, errors.New("unexpected " + call)
		}
	}

	var stdout, stderr bytes.Buffer
	if code := walltimeMain([]string{"v0.5.0"}, &stdout, &stderr, fake(`[{"databaseId":7}]`)); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	want := "commit=abc123\nrun=7\njobs=26\nsum=156.1 min\ncritical_path=20.4 min (unittest-shard (7))\n"
	if stdout.String() != want {
		t.Fatalf("stdout %q, want %q", stdout.String(), want)
	}
	if list := "gh run list --workflow tests.yml --commit abc123 --event push --status success --limit 1 --json databaseId"; calls[1] != list {
		t.Fatalf("list call %q, want %q", calls[1], list)
	}

	stdout.Reset()
	stderr.Reset()
	if code := walltimeMain([]string{"v0.5.0"}, &stdout, &stderr, fake(`[]`)); code != 1 || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), "no successful tests.yml push run for abc123") {
		t.Fatalf("no run: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	for _, args := range [][]string{nil, {""}, {"--help"}, {"a", "b"}} {
		if code := walltimeMain(args, &stdout, &stderr, fake(`[]`)); code != 2 {
			t.Errorf("args %q: exit %d, want 2", args, code)
		}
	}
}
