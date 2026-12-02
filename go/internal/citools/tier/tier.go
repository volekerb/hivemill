// Package tier classifies changes for native Go CI. Build it from the base commit
// so a pull request cannot weaken its own classification rules.
package tier

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"factory/go/internal/citools/affected"
)

const MaxLines = 600

var riskyPaths = []string{
	"ci/*", "go/internal/guard/*", "go/internal/citools/*", "go/cmd/worker-guard/*",
	"roles/hooks/*", "roles/*settings*", "systemd/*", ".github/*", "bin/*",
}

func isDocs(p string) bool {
	if strings.HasPrefix(p, "docs/") && strings.HasSuffix(p, ".md") {
		return true
	}
	switch p {
	case "README.md", "CHANGELOG.md", "CONTRIBUTING.md", "SECURITY.md", "CODE_OF_CONDUCT.md":
		return true
	}
	return false
}

func riskyPath(p string) bool {
	for _, pat := range riskyPaths {
		if affected.FnMatch(p, pat) {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type numstat struct {
	add, del, path string
}

func readNumstat(root, base, head string) ([]numstat, error) {
	out, err := affected.Git(root, "diff", "--numstat", "--no-renames", base+"..."+head)
	if err != nil {
		return nil, err
	}
	var rows []numstat
	if out == "" {
		return rows, nil
	}
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) < 3 {
			return nil, fmt.Errorf("malformed numstat line %q", line)
		}
		rows = append(rows, numstat{parts[0], parts[1], parts[2]})
	}
	return rows, nil
}

func changedLines(rows []numstat) int {
	total := 0
	for _, r := range rows {
		if isDigits(r.add) {
			n, _ := strconv.Atoi(r.add)
			total += n
		}
		if isDigits(r.del) {
			n, _ := strconv.Atoi(r.del)
			total += n
		}
	}
	return total
}

func newTopLevelRisk(root, base string, files []string) (string, error) {
	out, err := affected.Git(root, "ls-tree", "--name-only", base)
	if err != nil {
		return "", err
	}
	known := map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		if l != "" {
			known[l] = true
		}
	}
	for _, p := range files {
		top, _, _ := strings.Cut(p, "/")
		if !known[top] {
			return top, nil
		}
	}
	return "", nil
}

// Classify returns (tier, reason) for the diff base...head.
func Classify(root, base, head string) (string, string, error) {
	cf, err := affected.ChangedFiles(root, base, head)
	if err != nil {
		return "", "", err
	}
	files := make([]string, len(cf))
	for i, c := range cf {
		files[i] = c.Path
	}
	if len(files) == 0 {
		return "normal", "empty diff", nil
	}
	rows, err := readNumstat(root, base, head)
	if err != nil {
		return "", "", err
	}
	var nonLine []string
	for _, r := range rows {
		if !(isDigits(r.add) && isDigits(r.del)) {
			nonLine = append(nonLine, r.path)
		}
	}
	if len(nonLine) > 0 {
		sort.Strings(nonLine)
		return "risky", "binary or non-text diff (numstat not line counts): " + nonLine[0], nil
	}
	for _, p := range files {
		if riskyPath(p) {
			return "risky", p + " is on the risky path list", nil
		}
	}
	top, err := newTopLevelRisk(root, base, files)
	if err != nil {
		return "", "", err
	}
	if top != "" {
		return "risky", "new top-level entry " + top, nil
	}
	n := changedLines(rows)
	if n > MaxLines {
		return "risky", fmt.Sprintf("%d changed lines (> %d)", n, MaxLines), nil
	}
	all := true
	for _, p := range files {
		if !isDocs(p) {
			all = false
			break
		}
	}
	if all {
		return "docs", "only docs files changed", nil
	}
	return "normal", fmt.Sprintf("%d files, %d changed lines", len(files), n), nil
}

// Result is the plan: tier, mode, go, reason and the affected modules (affected mode only).
type Result struct {
	Tier, Mode, Go, Reason string
	Modules                []string
}

// Fallback is the result for an undecidable diff: the whole suite.
func Fallback(reason string) Result {
	return Result{Tier: "risky", Mode: "full", Go: "true", Reason: reason}
}

// Plan runs native Go validation for every non-documentation change. It never
// inspects the retired Python test tree or emits a Python module selection.
func Plan(root, base, head string) (Result, error) {
	tier, reason, err := Classify(root, base, head)
	if err != nil {
		return Result{}, err
	}
	out := Result{Tier: tier, Reason: reason, Mode: "full", Go: "true"}
	if tier == "docs" {
		out.Mode, out.Go = "docs", "false"
	}
	return out, nil
}

var (
	linkRe     = regexp.MustCompile(`\]\(([^)` + affected.PySpaceClassBody + `]+)`)
	schemeRe   = regexp.MustCompile(`(?i)^([a-z\x{130}\x{131}][a-z0-9+.\x{130}\x{131}-]*:|#|/)`)
	fenceStart = []string{"```", "~~~"}
)

// stripFences removes ``` or ~~~ blocks (an opening marker up to the next identical marker), like
// re.sub(r"(?s)(```|~~~).*?\1", "", text).
func stripFences(text string) string {
	var b strings.Builder
	pos := 0
	for {
		idx, marker := -1, ""
		for _, m := range fenceStart {
			if i := strings.Index(text[pos:], m); i >= 0 && (idx < 0 || i < idx) {
				idx, marker = i, m
			}
		}
		if idx < 0 {
			b.WriteString(text[pos:])
			return b.String()
		}
		idx += pos
		if c := strings.Index(text[idx+3:], marker); c >= 0 {
			b.WriteString(text[pos:idx])
			pos = idx + 3 + c + 3
			continue
		}
		b.WriteString(text[pos : idx+1])
		pos = idx + 1
	}
}

// DocsProblems lists problems in the changed markdown files: relative links that do not resolve, unbalanced fences.
func DocsProblems(root, base, head string) ([]string, error) {
	cf, err := affected.ChangedFiles(root, base, head)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, c := range cf {
		if !c.Exists || !strings.HasSuffix(c.Path, ".md") {
			continue
		}
		full := filepath.Join(root, c.Path)
		raw, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("cannot read %s: %v; run from the head checkout", full, err)
		}
		text := string(raw)
		fences := 0
		for _, l := range affected.PySplitLines(text) {
			t := affected.PyLStrip(l)
			if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
				fences++
			}
		}
		if fences%2 == 1 {
			problems = append(problems, c.Path+": unbalanced code fence; close it")
		}
		for _, m := range linkRe.FindAllStringSubmatch(stripFences(text), -1) {
			target := m[1]
			if schemeRe.MatchString(target) {
				continue
			}
			rel, _, _ := strings.Cut(target, "#")
			if rel == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(full), rel)); err != nil {
				problems = append(problems, fmt.Sprintf("%s: link target %s does not exist; fix the path", c.Path, target))
			}
		}
	}
	return problems, nil
}
