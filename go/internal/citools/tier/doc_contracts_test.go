package tier

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Reasons preserve the original approved README section decisions.
var readmeSections = []struct{ name, reason string }{
	{"Where you run and watch it", "G-046 T-1443 v0.5.0 surface table (owner M35301, M35306, M35307 via boss)"},
	{"What you get", "G-023 T-0712 README v2 feature grid (owner \"A+C is great\", M13225)"},
	{"One change, five steps", "G-023 T-0712 README v2 headline loop (owner \"A+C is great\", M13225)"},
	{"Quickstart", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"A task's life in commands", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"How it works", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"Features", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"How it compares", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"The console", "G-012 T-0525 README v1 (owner M8819/M8828); heading renamed from The web UI to The console in the obs v2 docs PR (ADR 0010)"},
	{"Herdr desktop dashboard", "G-046 T-1443 Herdr desktop dashboard picture and install (owner M35298 via boss)"},
	{"Status and limits", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"Use it from your phone", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"Resources", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"Contributing", "G-012 T-0525 README v1 (owner M8819/M8828)"},
	{"License", "G-012 T-0525 README v1 (owner M8819/M8828)"},
}

func documentText(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func documentHeadings(text string) []string {
	var out []string
	fenced := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		} else if !fenced && strings.HasPrefix(line, "## ") {
			out = append(out, strings.TrimSpace(line[3:]))
		}
	}
	return out
}
func readmeProblems(text string) []string {
	found := documentHeadings(text)
	var want, problems []string
	for _, s := range readmeSections {
		want = append(want, s.name)
	}
	for _, s := range found {
		if !slices.Contains(want, s) {
			problems = append(problems, fmt.Sprintf("unlisted %s: use docs/<feature>.md or supply readme-section: reason", s))
		}
	}
	for _, s := range want {
		if !slices.Contains(found, s) {
			problems = append(problems, "missing "+s)
		}
	}
	return problems
}
func TestReadmeSectionContracts(t *testing.T) {
	text := documentText(t, "README.md")
	var want []string
	for _, s := range readmeSections {
		if strings.TrimSpace(s.reason) == "" {
			t.Errorf("%s needs readme-section: reason", s.name)
		}
		want = append(want, s.name)
	}
	if len(want) == 0 || !slices.Equal(documentHeadings(text), want) || len(readmeProblems(text)) != 0 {
		t.Fatal("README section contract changed")
	}
	if p := readmeProblems(text + "\n## New thing\n"); len(p) != 1 || !strings.Contains(p[0], "New thing") || !strings.Contains(p[0], "docs/<feature>.md") || !strings.Contains(p[0], "readme-section:") {
		t.Fatalf("extra heading not diagnosed: %v", p)
	}
	if p := readmeProblems(text + "\n```\n## Fake\n```\n"); len(p) != 0 {
		t.Fatalf("fenced heading counted: %v", p)
	}
	missing := "# t\n## " + strings.Join(want[:len(want)-1], "\n## ") + "\n"
	if p := readmeProblems(missing); len(p) != 1 || !strings.Contains(p[0], want[len(want)-1]) {
		t.Fatalf("missing heading not diagnosed: %v", p)
	}
}
func docIndexLinks(text string) map[string]int {
	links := map[string]int{}
	for _, m := range regexp.MustCompile(`\]\(([^)#\s]+)`).FindAllStringSubmatch(text, -1) {
		links[filepath.Clean(m[1])]++
	}
	return links
}
func TestDocumentationIndexContracts(t *testing.T) {
	root := filepath.Join(repoRoot(t), "docs")
	text := documentText(t, "docs/README.md")
	links := docIndexLinks(text)
	var pages []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel == "demo" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(rel, ".md") && rel != "README.md" {
			pages = append(pages, rel)
			if links[rel] != 1 {
				t.Errorf("%s linked %d times", rel, links[rel])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) == 0 {
		t.Fatal("no documentation pages")
	}
	for p := range links {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Errorf("dangling link %s: %v", p, err)
		}
	}
	if !slices.Equal(documentHeadings(text), []string{"Use it", "Operate it", "Contribute", "Internals"}) {
		t.Fatal("documentation groups changed")
	}
	// Exercise the same parser with a deleted link and a duplicate real page.
	page := pages[0]
	pattern := regexp.MustCompile(`(?m)^.*\]\(` + regexp.QuoteMeta(page) + `\).*\n`)
	stripped := pattern.ReplaceAllString(text, "")
	if stripped == text || docIndexLinks(stripped)[page] != 0 {
		t.Fatal("missing link not detected")
	}
	if docIndexLinks(text + "\n- [again](" + page + ")\n")[page] != 2 {
		t.Fatal("duplicate link not detected")
	}
}
func TestDocumentationStartsWithHeading(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot(t), "docs", "*.md"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("documentation missing: %v", err)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), "# ") {
			t.Errorf("%s must start with a heading", filepath.Base(p))
		}
	}
}
