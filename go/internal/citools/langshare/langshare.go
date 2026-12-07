// Package langshare checks which languages the tracked tree holds. Its first
// rule is G-048: no Python file is tracked outside roles/. Python detection
// reuses the G-041 rules in internal/nonewpy, so both checks agree.
package langshare

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/nonewpy"
)

// keptPrefix is the tree the owner keeps as it is (old roles and skills).
const keptPrefix = "roles/"

// shebangLimit bounds how much of each blob is kept to find its first line.
const shebangLimit = 512

const gitTimeout = 2 * time.Minute

// PythonFiles lists the files in the git index under root that are Python:
// a Python extension (.py, .pyi, .pyw, .pyx), or a blob whose first line is a
// Python shebang. It reads the indexed blobs, not the worktree, so sparse or
// locally deleted files still count. Paths under roles/ are skipped.
// Paths are relative to the repository top level. Symlinks are judged by
// their name only and submodules are skipped. Git LFS files are judged by
// their pointer blob, so an extension-less LFS script is not detected.
func PythonFiles(root string) ([]string, error) {
	out, err := git(root, "ls-files", "-s", "-z", "--full-name")
	if err != nil {
		return nil, err
	}
	var found []string
	var blobs, blobPaths []string
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, path, ok := strings.Cut(rec, "\t")
		if !ok || strings.HasPrefix(path, keptPrefix) {
			continue
		}
		// An unmerged path is listed once per stage; every stage blob is read.
		if nonewpy.IsPythonPath(path) {
			found = append(found, path)
			continue
		}
		f := strings.Fields(meta) // mode sha stage
		if len(f) != 3 || !strings.HasPrefix(f[0], "100") {
			continue // symlink (120000) or submodule (160000)
		}
		blobs = append(blobs, f[1])
		blobPaths = append(blobPaths, path)
	}
	heads, err := blobHeads(root, blobs)
	if err != nil {
		return nil, err
	}
	for i, head := range heads {
		if nonewpy.HasPythonShebang(head) {
			found = append(found, blobPaths[i])
		}
	}
	sort.Strings(found)
	return slices.Compact(found), nil
}

// blobHeads returns the first shebangLimit bytes of each blob, in order,
// through one `git cat-file --batch` process.
func blobHeads(root string, shas []string) ([][]byte, error) {
	if len(shas) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "cat-file", "--batch")
	cmd.Env = cleanEnv()
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	r := bufio.NewReader(stdout)
	heads := make([][]byte, 0, len(shas))
	var readErr error
	for range shas {
		var head []byte
		if head, readErr = readBlob(r); readErr != nil {
			break
		}
		heads = append(heads, head)
	}
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", readErr, strings.TrimSpace(stderr.String()))
	}
	if waitErr != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
	}
	return heads, nil
}

// readBlob reads one `<sha> <type> <size>\n<content>\n` record and keeps
// only the start of the content.
func readBlob(r *bufio.Reader) ([]byte, error) {
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	f := strings.Fields(header)
	if len(f) != 3 {
		return nil, fmt.Errorf("unexpected header %q", strings.TrimSpace(header))
	}
	size, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("unexpected header %q", strings.TrimSpace(header))
	}
	keep := min(size, shebangLimit)
	head := make([]byte, keep)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	if _, err := r.Discard(int(size - keep + 1)); err != nil { // rest plus "\n"
		return nil, err
	}
	return head, nil
}

func git(root string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
	cmd.Env = cleanEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// cleanEnv drops GIT_* variables so a hook's GIT_DIR or GIT_INDEX_FILE cannot
// redirect git to another repository. It mirrors nonewpy's unexported helper.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}
