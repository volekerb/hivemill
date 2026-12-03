// Package workercred implements the worker-token protocol without an owner-login fallback.
package workercred

import (
	"bufio"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

var ErrUnavailable = errors.New("worker gh token unavailable")
var ErrScope = errors.New("no worker credential for this host or repository")
var ErrAction = errors.New("unknown worker credential action")

const maxTokenBytes = 16 * 1024

var slugRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func validToken(s string) bool {
	if s == "" || len(s) > maxTokenBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// ReadToken refuses links, non-regular files, foreign ownership and modes other
// than 0600. It reads through the checked descriptor, never reopens the path.
func ReadToken(path string) (string, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return "", ErrUnavailable
	}
	f := os.NewFile(uintptr(fd), "worker-token")
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", ErrUnavailable
	}
	stat, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || stat.Mode&07777 != 0600 || stat.Uid != uint32(os.Getuid()) {
		return "", ErrUnavailable
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTokenBytes+1))
	if err != nil || len(b) > maxTokenBytes {
		return "", ErrUnavailable
	}
	token := strings.TrimSpace(string(b))
	if !validToken(token) {
		return "", ErrUnavailable
	}
	return token, nil
}

// Token accepts the explicit sandbox GH_TOKEN, otherwise reads the worker file
// at call time so rotation does not require rewriting a helper or spawn script.
func Token(env map[string]string) (string, error) {
	if token := strings.TrimSpace(env["GH_TOKEN"]); token != "" {
		if !validToken(token) {
			return "", ErrUnavailable
		}
		return token, nil
	}
	return ReadToken(env["FACTORY_GH_TOKEN_FILE"])
}

// GitCredential serves only exact HTTPS GitHub repository requests. Store and
// erase never persist credentials. Errors contain no request or token values.
func GitCredential(slugs, action string, env map[string]string, in io.Reader, out io.Writer) error {
	if action == "store" || action == "erase" {
		return nil
	}
	if action != "get" {
		return ErrAction
	}
	allowed := map[string]bool{}
	for _, slug := range strings.Split(slugs, ",") {
		if slug == "" {
			continue
		}
		if !slugRE.MatchString(slug) {
			return ErrScope
		}
		allowed[slug], allowed[slug+".git"] = true, true
	}
	req := map[string]string{}
	scanner := bufio.NewScanner(io.LimitReader(in, 65537))
	size := 0
	for scanner.Scan() {
		line := scanner.Text()
		size += len(line) + 1
		if size > 65536 {
			return ErrScope
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			req[key] = value
		}
	}
	if scanner.Err() != nil || req["protocol"] != "https" || req["host"] != "github.com" || !allowed[req["path"]] {
		return ErrScope
	}
	token, err := Token(env)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(out, "username=x-access-token\npassword="+token+"\n"); err != nil {
		return ErrUnavailable
	}
	return nil
}
