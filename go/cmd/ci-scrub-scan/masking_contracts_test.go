package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestScrubOwnerTermIndexesAndBoundaries(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	cases := []struct {
		name, terms, mode string
		files             map[string]string
		code              int
		markers, hidden   []string
	}{
		{"sorted indexes", "zorblax\nQuuxel\n", "--tree", map[string]string{"a.txt": "see ZorBlax and quuxel here\n"}, 1, []string{"owner-term a.txt:1 owner-term#2", "owner-term a.txt:1 owner-term#1"}, []string{"zor", "quu"}},
		{"path indexes", "zorblax\nquuxel\n", "--tree", map[string]string{"zorblax-notes.txt": "zorblax\n", "x/quuxel.env": "q\n"}, 1, []string{"owner-term#2-notes.txt:1", "x/owner-term#1.env:0"}, []string{"zor", "quu"}},
		{"email overlap", "zorblax\n", "--tree", map[string]string{"a.txt": "mail zorblax" + "@" + "corp.test\n"}, 1, []string{"owner-term#1"}, []string{"zor"}},
		{"history path and content", "zorblax\n", "--history", map[string]string{"zorblax/a.txt": "zorblax\n"}, 1, []string{"owner-term#1"}, []string{"zor"}},
		{"short embedded", "zorb\n", "--tree", map[string]string{"a.txt": "the zorbing and unzorb stuff\n"}, 0, nil, nil},
		{"short word", "zorb\n", "--tree", map[string]string{"a.txt": "say (Zorb) now\n"}, 1, []string{"owner-term a.txt:1 owner-term#1"}, []string{"zorb"}},
		{"long embedded", "zorblax\n", "--tree", map[string]string{"a.txt": "path/to/xzorblaxy/file\n"}, 1, []string{"owner-term#1"}, []string{"zor"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			repo, allow, e := treeFixture(t, c.files)
			terms := filepath.Join(filepath.Dir(repo), "terms")
			write(t, terms, c.terms)
			r := run(t, repo, e, "", bin, c.mode, repo, "--allowlist", allow, "--terms-file", terms)
			if r.code != c.code {
				t.Fatalf("result: %+v", r)
			}
			for _, marker := range c.markers {
				if !strings.Contains(r.stdout, marker) {
					t.Fatalf("missing %q: %+v", marker, r)
				}
			}
			for _, hidden := range c.hidden {
				if strings.Contains(strings.ToLower(r.stdout+r.err), hidden) {
					t.Fatalf("term prefix exposed: %+v", r)
				}
			}
		})
	}
}

func TestScrubMixedFindingsNeverExposeValues(t *testing.T) {
	bin := goBin(t, "ci-scrub-scan")
	values := []string{"rw" + "Tok" + "A1b2C3d4E5F6g7", "Ab1" + "Cd2Ef3Gh4Ij5Kl6Mn7Op", "kJ8" + "dL2mQ9xR4vB7nC1zT6wY3pF5hG0sA8eU", strings.Join([]string{"10", "20", "30", "40"}, ".")}
	body := "RAILWAY_" + "TOKEN=" + values[0] + "\nclient_" + "secret=" + values[1] + "\nauth_" + "token=" + values[2] + "\nhost " + values[3] + "\n"
	repo, allow, e := treeFixture(t, map[string]string{"a.txt": body})
	r := run(t, repo, e, "", bin, "--tree", repo, "--allowlist", allow)
	if r.code != 1 {
		t.Fatalf("result: %+v", r)
	}
	for _, value := range values {
		if strings.Contains(r.stdout+r.err, value) || strings.Contains(r.stdout+r.err, value[:8]) {
			t.Fatal("value or eight-character prefix exposed")
		}
	}
}
