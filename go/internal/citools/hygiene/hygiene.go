// Package hygiene keeps repository checks independent of the legacy Python suite.
package hygiene

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"factory/go/internal/citools/cipolicy"
)

// Check scans tracked text for conflict markers and retains the legacy role target.
// Secret and public-text patterns are checked separately by ci-scrub-scan.
func Check(root string) ([]string, error) {
	c := exec.Command("git", "-C", root, "ls-files", "-z")
	b, err := c.Output()
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	var hits []string
	common, err := os.ReadFile(filepath.Join(root, "roles/_common.md"))
	if err != nil {
		return nil, err
	}
	for _, rel := range strings.Split(string(b), "\x00") {
		if rel == "" || strings.HasPrefix(rel, "exports/") || strings.HasPrefix(rel, "state/") {
			continue
		}
		path := filepath.Join(root, rel)
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return nil, e
		}
		if !info.Mode().IsRegular() {
			continue
		}
		text, e := os.ReadFile(path)
		if e != nil {
			return nil, e
		}
		if filepath.Dir(rel) == "roles" && strings.HasSuffix(rel, ".md") && rel != "roles/_common.md" && len(common)+len(text) > 11412 {
			hits = append(hits, fmt.Sprintf("%s: combined role prompt %d bytes exceeds target 11412", rel, len(common)+len(text)))
		}
		if bytes.ContainsRune(text, 0) || !utf8.Valid(text) {
			continue
		}
		for n, line := range strings.Split(string(text), "\n") {
			for _, mark := range []string{strings.Repeat("<", 7), strings.Repeat(">", 7)} {
				if line == mark || strings.HasPrefix(line, mark+" ") {
					hits = append(hits, fmt.Sprintf("%s:%d conflict marker", rel, n+1))
				}
			}
		}
	}
	policyHits, err := cipolicy.Check(root)
	if err != nil {
		return nil, fmt.Errorf("CI policy: %w", err)
	}
	hits = append(hits, policyHits...)
	return hits, nil
}
