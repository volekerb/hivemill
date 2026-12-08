package changelog

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestReleaseVersionRequirements(t *testing.T) {
	for _, c := range []struct{ name, version, notes, log, want string }{
		{"valid", "1.2.3", "### Upgrade\nDo this.\n", "## [1.2.3]\n", ""},
		{"version", "1.2.2", "### Upgrade\n", "## [1.2.3]\n", "VERSION file"},
		{"notes", "1.2.3", "", "## [1.2.3]\n", "release-notes/1.2.3.md is missing"},
		{"upgrade", "1.2.3", "Notes\n", "## [1.2.3]\n", "### Upgrade"},
		{"heading", "1.2.3", "### Upgrade\n", "# Changelog\n", "## [1.2.3]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			mustWrite(t, filepath.Join(root, "VERSION"), c.version+"\n")
			if c.notes != "" {
				mustWrite(t, filepath.Join(root, "ci/release-notes/1.2.3.md"), c.notes)
			}
			// findRoot requires the release-notes directory even for missing notes.
			if err := os.MkdirAll(filepath.Join(root, "ci/release-notes"), 0755); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, filepath.Join(root, "CHANGELOG.md"), c.log)
			r := runGo(t, root, "--check-version", "1.2.3")
			if c.want == "" {
				if r.rc != 0 || r.err != "" {
					t.Fatalf("valid: %+v", r)
				}
			} else if r.rc != 1 || !strings.Contains(r.err, c.want) || len(strings.Split(strings.TrimSpace(r.err), "\n")) != 1 {
				t.Fatalf("want one %q error: %+v", c.want, r)
			}
		})
	}
	root := repoRoot(t)
	if r := runGo(t, root, "--check-version", "0.6.0"); r.rc != 0 {
		t.Fatalf("current release: %+v", r)
	}
	if r := runGo(t, root, "--check-version"); r.rc != 2 {
		t.Fatalf("missing argument: %+v", r)
	}
}

func TestChangelogRangeAndEditedFile(t *testing.T) {
	root := fixture(t)
	r := runGo(t, root, "--repo", root, "--ref", "HEAD", "--since", "HEAD~1")
	if r.rc != 0 || !strings.Contains(r.out, "T-6: Bug") || strings.Contains(r.out, "T-1:") {
		t.Fatalf("range: %+v", r)
	}
	file := filepath.Join(root, "CHANGELOG.md")
	if r := runGo(t, root, "--repo", root, "--ref", "HEAD", "--write", "--file", file); r.rc != 0 {
		t.Fatal(r)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, file, string(b)+"stray line\n")
	if r := runGo(t, root, "--repo", root, "--ref", "HEAD", "--check", "--file", file); r.rc != 1 {
		t.Fatalf("edited file: %+v", r)
	}
	if r := runGo(t, root, "--repo", root, "--ref", "HEAD", "--check", "--file", filepath.Join(root, "absent.md")); r.rc != 2 {
		t.Fatalf("missing file: %+v", r)
	}
	// A home-path subject must be dropped, just like the network-address fixture.
	gitIn(t, root, nil, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "Read /ho"+"me/alice/notes (#99)")
	r = runGo(t, root, "--repo", root, "--ref", "HEAD")
	if r.rc != 0 || strings.Contains(r.out, "alice/notes") || !strings.Contains(r.err, "2 subject(s) dropped") {
		t.Fatalf("private path: %+v", r)
	}
}

func TestReleaseNotesAndWorkflow(t *testing.T) {
	root := repoRoot(t)
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	paths, err := filepath.Glob(filepath.Join(root, "ci/release-notes/*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no release notes")
	}
	links := regexp.MustCompile(`\]\(([^)]*)\)`)
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range links.FindAllStringSubmatch(string(b), -1) {
			if !strings.HasPrefix(m[1], "https://") {
				t.Errorf("%s: relative/non-HTTPS link %q", filepath.Base(p), m[1])
			}
		}
	}
	for version, needles := range map[string][]string{
		"0.1.0": {"Hivemill v0.1.0", "Pre-release.", "SECURITY.md", "On-demand", "sandbox", "### Highlights", "### Features", "### Known limits", "### Install"},
		"0.2.0": {"Hivemill v0.2.0", "New web UI", "Faster pull request loop", "Opt-in worker sandbox", "Go quick win", "Known limits"},
	} {
		notes := read("ci/release-notes/" + version + ".md")
		for _, needle := range needles {
			if !strings.Contains(notes, needle) {
				t.Errorf("%s lacks %q", version, needle)
			}
		}
		if regexp.MustCompile(`\b[GT]-\d{3,4}\b`).MatchString(notes) || strings.Contains(notes, "VIDEO-PLACEHOLDER") {
			t.Errorf("unpublished material in %s", version)
		}
		if r := runGo(t, root, "--release-notes", version); r.rc != 0 || r.out != strings.TrimSpace(notes)+"\n" {
			t.Fatalf("notes: %+v", r)
		}
	}
	log := read("CHANGELOG.md")
	if strings.Count(log, "### Highlights\n") != 6 {
		t.Fatal("curated release blocks missing")
	}
	if !(strings.Index(log, "## [0.6.0]") < strings.Index(log, "### Highlights") && strings.Index(log, "### Highlights") < strings.Index(log, "## [0.5.0]")) {
		t.Fatal("curated notes order")
	}
	_, older, _ := strings.Cut(log, "## [0.5.0]")
	older, _, _ = strings.Cut(older, "## [0.4.0]")
	if !strings.Contains(older, "### Highlights\n") {
		t.Fatal("0.5.0 lost its curated notes")
	}
	workflow := read(".github/workflows/release.yml")
	build := strings.Index(workflow, `-o "$RUNNER_TEMP/ci-changelog" ./cmd/ci-changelog`)
	check := strings.Index(workflow, `ci-changelog" --check-version "${GITHUB_REF_NAME#v}"`)
	create := strings.Index(workflow, "gh release create")
	if build < 0 || check < build || create < check || strings.Count(workflow, `"$RUNNER_TEMP/ci-changelog" --`) != 3 {
		t.Fatal("release validation must follow tool build and precede publication")
	}
	for _, needle := range []string{"    tags:\n      - 'v*'", `--title "Hivemill $GITHUB_REF_NAME"`, "GH_TOKEN: ${{ github.token }}"} {
		if !strings.Contains(workflow, needle) {
			t.Errorf("workflow lacks %q", needle)
		}
	}
	if strings.Count(workflow, "contents: write") != 1 || strings.Count(workflow, "--prerelease") < 2 {
		t.Fatal("release permissions/prerelease flags changed")
	}
	for _, line := range strings.Split(workflow, "\n") {
		if strings.Contains(line, "${{") && strings.TrimSpace(line) != "GH_TOKEN: ${{ github.token }}" {
			t.Errorf("unexpected workflow expression: %s", line)
		}
	}
	checks := read(".github/workflows/tests.yml")
	if !strings.Contains(checks, "  pull_request:\n") || !strings.Contains(checks, "  push:\n    branches: [main]\n") {
		t.Fatal("CI triggers missing")
	}
}
