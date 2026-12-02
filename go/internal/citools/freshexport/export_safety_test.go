package freshexport

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func commitFixture(t *testing.T, e env) {
	t.Helper()
	gitIn(t, e.src, "add", "-A")
	gitIn(t, e.src, "commit", "-qm", "fixture change")
}

func TestExportUsesCommittedRefOnly(t *testing.T) {
	e := newEnv(t, map[string]string{".gitignore": "ignored.db\n", ".gitattributes": "excluded.txt export-ignore\n", "excluded.txt": "host 192.168." + "0.9\n"})
	write(t, filepath.Join(e.src, "a.txt"), "uncommitted secret\n", 0644)
	for _, name := range []string{"untracked.txt", "ignored.db", "factory.db"} {
		write(t, filepath.Join(e.src, name), "untracked secret\n", 0644)
	}
	out := filepath.Join(e.root, "out")
	if r := e.goRun(t, common(e, out, "--public-repo", "example-org/hivemill")...); r.rc != 0 {
		t.Fatalf("export: %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(out, "a.txt"))
	if err != nil || string(b) != "hello\n" {
		t.Fatalf("exported working copy: %q %v", b, err)
	}
	for _, name := range []string{"untracked.txt", "ignored.db", "factory.db", "excluded.txt"} {
		if _, err := os.Lstat(filepath.Join(out, name)); !os.IsNotExist(err) {
			t.Errorf("export includes %s: %v", name, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(e.src, "a.txt")); err != nil || string(b) != "uncommitted secret\n" {
		t.Fatal("source working copy changed")
	}
	if got := gitIn(t, out, "log", "-1", "--format=%an <%ae> / %cn <%ce>"); got != author+" / "+author {
		t.Errorf("identity: %s", got)
	}
	if got := gitIn(t, out, "for-each-ref", "--format=%(refname)"); got != "refs/heads/main" {
		t.Errorf("refs: %s", got)
	}
	if got := gitIn(t, out, "remote"); got != "" {
		t.Errorf("export has a remote: %s", got)
	}
}

func TestExportStructureRejectsHistoryAndHeaders(t *testing.T) {
	e := newEnv(t, nil)
	out := filepath.Join(e.root, "out")
	if r := e.goRun(t, common(e, out, "--public-repo", "example-org/hivemill")...); r.rc != 0 {
		t.Fatal(r)
	}
	if err := assertStructure(out); err != nil {
		t.Fatal(err)
	}
	gitIn(t, out, "tag", "extra")
	if err := assertStructure(out); err == nil {
		t.Fatal("extra ref accepted")
	}
	gitIn(t, out, "tag", "-d", "extra")
	gitIn(t, out, "commit", "-q", "--allow-empty", "-m", "extra")
	if err := assertStructure(out); err == nil {
		t.Fatal("extra commit accepted")
	}
	gitIn(t, out, "reset", "--hard", "HEAD~1")
	raw := gitIn(t, out, "cat-file", "commit", "HEAD") + "\n"
	raw = strings.Replace(raw, "\n\n", "\nencoding ISO-8859-1\n\n", 1)
	cmd := exec.Command("git", "-C", out, "hash-object", "-t", "commit", "-w", "--stdin")
	cmd.Env = cleanEnv()
	cmd.Stdin = strings.NewReader(raw)
	hash, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	gitIn(t, out, "update-ref", "refs/heads/main", strings.TrimSpace(string(hash)))
	if err := assertStructure(out); err == nil {
		t.Fatal("extra commit header accepted")
	}
}

func TestExportScrubsPublishedSurfaces(t *testing.T) {
	leak := "192.168." + "0.9"
	for _, surface := range []string{"content", "filename", "directory", "symlink", "binary", "export-subst"} {
		t.Run(surface, func(t *testing.T) {
			e := newEnv(t, nil)
			switch surface {
			case "content":
				write(t, filepath.Join(e.src, "notes.txt"), "host "+leak+"\n", 0644)
			case "filename":
				write(t, filepath.Join(e.src, "host-"+leak+".txt"), "x\n", 0644)
			case "directory":
				write(t, filepath.Join(e.src, "host-"+leak, "file"), "x\n", 0644)
			case "symlink":
				if err := os.Symlink("notes-"+leak, filepath.Join(e.src, "leaky-link")); err != nil {
					t.Fatal(err)
				}
			case "binary":
				write(t, filepath.Join(e.src, "private.bin"), "\x00\x01"+leak+"\n", 0644)
			case "export-subst":
				write(t, filepath.Join(e.src, ".gitattributes"), "*.sub export-subst\n", 0644)
				write(t, filepath.Join(e.src, "version.sub"), "$Format:%s$\n", 0644)
			}
			gitIn(t, e.src, "add", "-A")
			gitIn(t, e.src, "commit", "-qm", "host "+leak)
			out := filepath.Join(e.root, "out")
			r := e.goRun(t, common(e, out, "--public-repo", "example-org/hivemill")...)
			if r.rc != 1 || !strings.Contains(r.out, "FAIL - do not publish") {
				t.Fatalf("leak not gated: %+v", r)
			}
			if strings.Contains(r.out+r.err, leak) {
				t.Fatal("diagnostic exposed leak")
			}
		})
	}
}

func TestExportRefusesUnsafeEntriesWithoutOutput(t *testing.T) {
	for _, kind := range []string{"gitlink", "newline", "control", "invalid utf8", "escape", "overlay collision"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t, nil)
			switch kind {
			case "gitlink":
				gitIn(t, e.src, "update-index", "--add", "--cacheinfo", "160000,0123456789012345678901234567890123456789,sub")
				gitIn(t, e.src, "commit", "-qm", "gitlink")
			case "newline", "control", "invalid utf8":
				name := map[string]string{"newline": "new\nline.txt", "control": "bell\x07.txt", "invalid utf8": "bad\xff\xfe.txt"}[kind]
				// Insert the raw path into Git's index: macOS filesystems cannot create
				// invalid UTF-8 filenames, but an imported Git tree can contain one.
				blob := gitIn(t, e.src, "rev-parse", "HEAD:a.txt")
				gitIn(t, e.src, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
				gitIn(t, e.src, "commit", "-qm", "unsafe name")
			case "escape":
				if err := os.Symlink("../../private-target-marker", filepath.Join(e.src, "escape")); err != nil {
					t.Fatal(err)
				}
				commitFixture(t, e)
			case "overlay collision":
				write(t, filepath.Join(e.src, "README.md"), "conflict\n", 0644)
				commitFixture(t, e)
			}
			out := filepath.Join(e.root, "out")
			r := e.goRun(t, common(e, out, "--public-repo", "example-org/hivemill")...)
			if r.rc != 2 {
				t.Fatalf("unsafe entry accepted: %+v", r)
			}
			if strings.Contains(r.out+r.err, "private-target-marker") {
				t.Fatal("diagnostic exposed link target")
			}
			entries, err := os.ReadDir(out)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("failed export left %v", entries)
			}
		})
	}
}
