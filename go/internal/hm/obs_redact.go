package hm

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The owner terms (the factory's scrub_terms_file) are redacted from every prompt text and transcript turn the obs
// server renders, after ScrubSecrets. The terms are read from the configured file only: nothing is copied elsewhere.
// The file format is the one the public-text guard reads: one term per line, stripped, empty lines skipped.

const (
	redactMark = "[redacted]"

	// termsNotice is the muted line shown when no terms file is configured.
	termsNotice = "Owner terms are not redacted here: no scrub_terms_file is configured, so these texts show as they were written."
	// termsWithheld replaces a prompt or transcript text when the terms file cannot be used.
	termsWithheld = "Withheld: the owner terms file cannot be read, so this text is not shown. Fix scrub_terms_file and reload."
)

// redactMode says what the obs pages may do with a prompt or transcript text.
type redactMode int

const (
	redactNone     redactMode = iota // no terms file is configured: render as today and say so
	redactOn                         // terms are loaded: replace them
	redactWithheld                   // the file is configured but unreadable or empty: show no text
)

// termsCache holds the compiled terms of one file for as long as its modification time stays the same.
type termsCache struct {
	mu   sync.Mutex
	path string
	mod  time.Time
	size int64
	re   *regexp.Regexp
	err  error
}

// redactor is the reading of the terms for one request.
type redactor struct {
	mode redactMode
	re   *regexp.Regexp
}

// redactor loads the terms for one request: stat the configured file, and re-read it only when it changed.
func (s *obsServer) redactor() *redactor {
	path := ""
	if s.r != nil && s.r.Store != nil {
		path = strings.TrimSpace(s.r.Store.FactoryCfg("scrub_terms_file"))
	}
	if path == "" {
		return &redactor{mode: redactNone}
	}
	c := &s.terms
	c.mu.Lock()
	defer c.mu.Unlock()
	fi, err := os.Stat(path)
	if err != nil {
		c.path, c.re, c.err = "", nil, err
		return &redactor{mode: redactWithheld}
	}
	if c.path != path || !c.mod.Equal(fi.ModTime()) || c.size != fi.Size() {
		c.path, c.mod, c.size = path, fi.ModTime(), fi.Size()
		c.re, c.err = compileTerms(path)
	}
	if c.err != nil || c.re == nil {
		return &redactor{mode: redactWithheld}
	}
	return &redactor{mode: redactOn, re: c.re}
}

// compileTerms reads the terms file into one case-insensitive pattern, the longest term first. A file without a term
// is an error: it would redact nothing and still look configured.
func compileTerms(path string) (*regexp.Regexp, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var terms []string
	for _, line := range strings.Split(strings.ToValidUTF8(string(b), "�"), "\n") {
		t := strings.TrimSpace(line)
		if t != "" && !seen[t] {
			seen[t] = true
			terms = append(terms, t)
		}
	}
	if len(terms) == 0 {
		return nil, os.ErrInvalid
	}
	sort.SliceStable(terms, func(i, j int) bool { return len(terms[i]) > len(terms[j]) })
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = strings.Join(strings.Fields(regexp.QuoteMeta(t)), `\s+`)
	}
	return regexp.Compile("(?i)" + strings.Join(parts, "|"))
}

// text redacts one string: ScrubSecrets first, then the terms.
func (x *redactor) text(s string) string {
	s = ScrubSecrets(s)
	if x.mode == redactOn && s != "" {
		s = x.re.ReplaceAllLiteralString(s, redactMark)
	}
	return s
}

// notice is the muted line for the pages when no terms file is configured.
func (x *redactor) notice() string {
	if x.mode == redactNone {
		return termsNotice
	}
	return ""
}

// transcript redacts every text of a transcript, or withholds them all.
func (x *redactor) transcript(t *Transcript) *Transcript {
	if t == nil || x.mode == redactNone {
		return t
	}
	if x.mode == redactWithheld {
		if t.Missing != "" {
			return t
		}
		return &Transcript{Missing: termsWithheld}
	}
	out := *t
	out.Turns = make([]Turn, len(t.Turns))
	for i, u := range t.Turns {
		u.Text, u.Tool, u.Clip = x.text(u.Text), x.text(u.Tool), x.text(u.Clip)
		u.Input, u.Result = x.text(u.Input), x.text(u.Result)
		out.Turns[i] = u
	}
	return &out
}

// trace redacts the prompt texts of a task trace in place, or withholds them.
func (x *redactor) trace(tr *TraceV1) *TraceV1 {
	if tr == nil {
		return tr
	}
	tr.Title = x.title(tr.Title)
	for _, p := range tr.Prompts {
		if p == nil {
			continue
		}
		switch x.mode {
		case redactWithheld:
			p.Text, p.Chars = termsWithheld, 0
		case redactOn:
			p.Text = x.text(p.Text)
		default:
			p.Text = ScrubSecrets(p.Text)
		}
	}
	return tr
}

// title redacts a task title, or drops it while the terms file cannot be used.
func (x *redactor) title(s string) string {
	if x.mode == redactWithheld {
		return ""
	}
	return x.text(s)
}
