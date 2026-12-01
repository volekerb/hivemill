package publish

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func frozen(t *testing.T, e env, value string) {
	t.Helper()
	dir := filepath.Join(e.home, "factory/db")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE config (key TEXT PRIMARY KEY, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO config VALUES ('frozen_repos',?)", value); err != nil {
		t.Fatal(err)
	}
}

func TestPublishRefusesBeforeAnyMutation(t *testing.T) {
	for _, kind := range []string{"frozen", "malformed frozen", "corrupt db", "bad slug", "broken metadata", "scrub"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t)
			gh, log := stub(t, e, `{"private":false,"fork":false}`)
			args := []string{"--repo", "acme/public", "--gh", gh, "--apply"}
			switch kind {
			case "frozen":
				frozen(t, e, "ACME/Public.git")
			case "malformed frozen":
				frozen(t, e, "acme/private,notaslug")
			case "corrupt db":
				p := filepath.Join(e.home, "factory/db")
				if err := os.MkdirAll(p, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(p, "factory.db"), []byte("not a database"), 0600); err != nil {
					t.Fatal(err)
				}
			case "bad slug":
				args[1] = "o/.."
			case "broken metadata":
				p := filepath.Join(e.root, "broken.json")
				if err := os.WriteFile(p, []byte(`{"description":"x"}`), 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--metadata", p)
			case "scrub":
				b, err := os.ReadFile(filepath.Join(e.ci, "publish_metadata.json"))
				if err != nil {
					t.Fatal(err)
				}
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					t.Fatal(err)
				}
				m["description"] = "server at 192.168." + "1.5"
				b, _ = json.Marshal(m)
				p := filepath.Join(e.root, "meta.json")
				if err := os.WriteFile(p, b, 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--metadata", p)
			}
			r := e.goRun(t, args...)
			if r.rc != 2 {
				t.Fatalf("want refusal: %+v", r)
			}
			if _, err := os.Stat(log); !os.IsNotExist(err) {
				t.Fatalf("refusal invoked gh: %v", err)
			}
			if strings.Contains(r.err, "192.168."+"1.5") {
				t.Fatal("scrub refusal exposed address")
			}
		})
	}
}

func TestPublishDryRunAndIdempotentApply(t *testing.T) {
	e := newEnv(t)
	frozen(t, e, "acme/private,acme/pub")
	gh, log := stub(t, e, `{"private":false,"fork":false}`)
	if r := e.goRun(t, "--repo", "acme/public", "--gh", gh); r.rc != 0 {
		t.Fatal(r)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("dry run invoked gh")
	}
	if r := e.goRun(t, "--repo", "acme/public", "--gh", filepath.Join(e.root, "absent")); r.rc != 0 {
		t.Fatal(r)
	}
	var first string
	for i := 0; i < 2; i++ {
		if r := e.goRun(t, "--repo", "acme/public", "--gh", gh, "--apply"); r.rc != 0 {
			t.Fatal(r)
		}
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = string(b)
		} else if string(b) != first {
			t.Fatal("repeat apply changed requests")
		}
		if err := os.Remove(log); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPublishStopsAfterFailedWrite(t *testing.T) {
	e := newEnv(t)
	gh, log := stub(t, e, `{"private":false,"fork":false}`)
	b, err := os.ReadFile(gh)
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(string(b), "*STUBFAIL*", "*PATCH*", 1)
	if err := os.WriteFile(gh, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	r := e.goRun(t, "--repo", "acme/public", "--apply", "--gh", gh)
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if r.rc != 1 || strings.Count(string(calls), "\n") != 2 || !strings.Contains(r.err, "FAILED PATCH") || !strings.Contains(r.err, "calls already made: GET repos/acme/public") {
		t.Fatalf("failure did not stop writes: %+v calls %s", r, calls)
	}
}

func TestPublishRequiredChecksExistInWorkflow(t *testing.T) {
	e := newEnv(t)
	m, err := LoadMetadata(filepath.Join(e.ci, "publish_metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../../../../.github/workflows/tests.yml")
	if err != nil {
		t.Fatal(err)
	}
	// The current workflow names every job explicitly. Optional docs-check is not a required context.
	jobName := regexp.MustCompile(`(?m)^    name: ([A-Za-z0-9_-]+)$`)
	names := func(s string) map[string]bool {
		n := map[string]bool{}
		for _, match := range jobName.FindAllStringSubmatch(s, -1) {
			n[match[1]] = true
		}
		return n
	}
	actual := names(string(b))
	renamed := names(strings.Replace(string(b), "    name: go\n", "    name: renamed\n", 1))
	detectsRename := false
	for _, required := range m.RequiredChecks {
		if !actual[required] {
			t.Errorf("required context %q is not a workflow job", required)
		}
		if !renamed[required] {
			detectsRename = true
		}
	}
	if !detectsRename {
		t.Fatal("renamed required job was not detected")
	}
	seen := map[string]bool{}
	for _, topic := range m.Topics {
		if seen[topic] {
			t.Errorf("duplicate topic %s", topic)
		}
		seen[topic] = true
	}
	if len(seen) != 14 || len(m.Description) > 100 || !strings.HasPrefix(m.Homepage, "https://github.com/") || !strings.HasSuffix(m.Homepage, "#readme") {
		t.Fatal("metadata shape changed")
	}
}
