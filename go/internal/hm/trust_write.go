package hm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const trustJSONLimit = 8 << 20

// TrustClone registers only existing, non-symlink directories below worktrees.
func TrustClone(e Env, clone string) error {
	root, err := filepath.Abs(filepath.Join(e.Home, "worktrees"))
	if err != nil {
		return err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("refused: worktrees is not a real directory")
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	absolute, err := filepath.Abs(clone)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, absolute)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("refused: clone must be below worktrees")
	}
	current := root
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refused: clone path is not a real directory")
		}
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return err
	}
	if canonical != filepath.Join(canonicalRoot, rel) {
		return fmt.Errorf("refused: clone path changed during validation")
	}
	return trustPath(e, canonical)
}

// trustPath adds one entry, preserving other owner settings and exact JSON numbers.
func trustPath(e Env, clone string) error {
	return updateTrustJSON(filepath.Join(e.UserHome, ".claude.json"), clone, os.Lstat)
}

func readTrustJSON(path string) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || !ok || stat.Uid != uint32(os.Getuid()) || info.Size() > trustJSONLimit {
		return nil, nil, fmt.Errorf("refused: trust config must be a bounded regular file owned by the current user")
	}
	b, err := io.ReadAll(io.LimitReader(f, trustJSONLimit+1))
	if len(b) > trustJSONLimit {
		return nil, nil, fmt.Errorf("refused: trust config is too large")
	}
	return b, info, err
}

// Retry one observed concurrent update. The final identity check is best effort:
// an unrelated writer that does not coordinate can still race the atomic rename.
func updateTrustJSON(path, clone string, lstat func(string) (os.FileInfo, error)) error {
	for attempt := 0; attempt < 2; attempt++ {
		b, before, err := readTrustJSON(path)
		if err != nil {
			return err
		}
		cur := map[string]any{}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		if err := dec.Decode(&cur); err != nil {
			return err
		}
		if cur == nil {
			return fmt.Errorf("refused: trust config must be an object")
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return fmt.Errorf("refused: trailing trust config content")
		}
		projects, ok := cur["projects"].(map[string]any)
		if !ok {
			if v, present := cur["projects"]; present && v != nil {
				return fmt.Errorf("refused: projects must be an object")
			}
			projects = map[string]any{}
		}
		if _, ok := projects[clone]; ok {
			return nil
		}
		projects[clone] = map[string]any{"hasTrustDialogAccepted": true, "hasCompletedProjectOnboarding": true}
		cur["projects"] = projects
		out, err := json.MarshalIndent(cur, "", " ")
		if err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(path), ".claude-trust-*")
		if err != nil {
			return err
		}
		name := tmp.Name()
		if _, err = tmp.Write(append(out, '\n')); err == nil {
			err = tmp.Sync()
		}
		closeErr := tmp.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(name)
			return err
		}
		now, err := lstat(path)
		same := err == nil && os.SameFile(before, now) && now.Mode() == before.Mode() && now.Size() == before.Size() && now.ModTime() == before.ModTime()
		if !same {
			os.Remove(name)
			continue
		}
		err = os.Rename(name, path)
		if err != nil {
			os.Remove(name)
		}
		return err
	}
	return fmt.Errorf("refused: trust config changed twice")
}
