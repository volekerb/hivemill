package freshbox

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[opsur]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`gho_[A-Za-z0-9_]{10,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{10,}`),
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{10,}`),
	regexp.MustCompile(`(?i)authorization:[^\r\n]*`),
	regexp.MustCompile(`(://)[^/@\s]+@`),
}

func ValidateToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if len(token) < 20 || strings.IndexFunc(token, unicode.IsSpace) >= 0 {
		return "", errors.New("expected one complete token with no internal whitespace")
	}
	return token, nil
}
func Redact(text, token string) string {
	if token != "" {
		text = strings.ReplaceAll(text, token, "[REDACTED]")
	}
	for i, rx := range secretPatterns {
		replacement := "[REDACTED]"
		if i == len(secretPatterns)-1 {
			replacement = "${1}[REDACTED]@"
		}
		text = rx.ReplaceAllString(text, replacement)
	}
	return text
}

// Results owns only a newly created file. It does not follow a final-component
// symlink or truncate an existing log. Each destination is attempted even when
// the other is closed, so terminal closure cannot defeat cleanup reporting.
type Results struct {
	mu       sync.Mutex
	file     *os.File
	terminal io.Writer
	token    string
	fileErr  error
}

func OpenResults(path string, owner Account, terminal io.Writer, token string) (*Results, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chown(owner.UID, owner.GID); err != nil {
		f.Close()
		return nil, err
	}
	return &Results{file: f, terminal: terminal, token: token}, nil
}
func (r *Results) Line(message string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	safe := Redact(message, r.token)
	_, fileErr := fmt.Fprintln(r.file, safe)
	if fileErr != nil {
		r.fileErr = errors.Join(r.fileErr, fileErr)
	}
	var terminalErr error
	if r.terminal != nil {
		_, terminalErr = fmt.Fprintln(r.terminal, safe)
	}
	return errors.Join(fileErr, terminalErr)
}
func (r *Results) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return errors.Join(r.fileErr, r.file.Close())
}

// Err reports persistent-log failures; a closed terminal alone is not fatal.
func (r *Results) Err() error { r.mu.Lock(); defer r.mu.Unlock(); return r.fileErr }
