package guard

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestShippedScrubPolicyParsesWithoutLegacyEntries(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate repository assets")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(source), "..", "..", ".."))
	ci := filepath.Join(root, "ci")
	if _, err := os.Stat(ci); os.IsNotExist(err) {
		for _, marker := range []string{"README.md", ".git"} {
			if _, markerErr := os.Stat(filepath.Join(root, marker)); markerErr == nil {
				t.Fatal("repository checkout is missing its ci policy directory")
			} else if !os.IsNotExist(markerErr) {
				t.Fatal(markerErr)
			}
		}
		// Source-only Go proofs omit repository policy assets. Parsing mechanics and
		// suppression boundaries remain covered by the synthetic native tests.
		t.Skip("Go-only source tree: repository policy assets unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(ci, "scrub_allowlist.txt")
	var warnings strings.Builder
	if _, err := ciLoadAllowlist(policy, &warnings); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() != 0 {
		t.Fatalf("shipped policy emitted warnings: %s", warnings.String())
	}
	// Exercise the shipped policy through the native tree command as well as its
	// parser. An empty committed tree must stay clean despite unused entries.
	repo := t.TempDir()
	ptHermeticGit(t)
	runGit(t, repo, "init", "-q")
	runGit(t, repo, "commit", "-q", "--allow-empty", "-m", "fixture")
	terms := filepath.Join(t.TempDir(), "terms")
	if err := os.WriteFile(terms, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var out, errs strings.Builder
	code := CIScrubScanWithTerms([]string{"--tree", repo, "--allowlist", policy}, terms, &out, &errs)
	if code != 0 || !strings.Contains(out.String(), "0 hits") || strings.Contains(errs.String(), "deprecated") {
		t.Fatalf("exit=%d stdout=%s stderr=%s", code, out.String(), errs.String())
	}
}
