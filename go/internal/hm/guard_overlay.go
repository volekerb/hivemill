package hm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
)

// The guard overlay: deny rules the owner added from the console's Guardrails page (obs_settings_guard.go). It lives in
// the factory home, state/hivemill/console/guard-deny.json (0600, git-ignored with the rest of state/), and every
// render of a role's settings (renderRole: local, stable and clone-machine sessions alike) appends its entries to
// permissions.deny. The overlay can only add deny entries: the merge reads one field, "deny", and never touches
// allow, ask, defaultMode or hooks, whatever else the file holds. Loosening the guard stays a PR to the role templates.
//
// A missing or empty overlay leaves the rendered text byte for byte as before. A damaged, unreadable or symlinked
// overlay refuses the launch, like a template that renders to invalid JSON: silently dropping a deny the owner added
// would loosen the guard. Recovery: fix or delete the file on the factory's machine.

// guardOverlayVersion is the only overlay layout this reader understands.
const guardOverlayVersion = 1

// guardOverlayMax caps the entries the console may add.
const guardOverlayMax = 200

// guardOverlay is the overlay file. Only Deny is read; any other key in the file is ignored.
type guardOverlay struct {
	Version int      `json:"version"`
	Deny    []string `json:"deny"`
}

// GuardOverlayPath is the overlay file of a factory home.
func GuardOverlayPath(home string) string {
	return filepath.Join(Env{Home: home}.StateDir(), "console", "guard-deny.json")
}

// denyRuleRe is a permission rule: a tool name, or a tool name with a specifier in parentheses. Printable characters
// only, no newline, no nested parentheses at the end.
var denyRuleRe = regexp.MustCompile(`^(?:[A-Z][A-Za-z]{1,40}|mcp__[A-Za-z0-9_-]{1,80})(?:\([^\x00-\x1f\x7f]{1,400}\))?$`)

// guardOverlayTokens are the @FACTORY_* tokens an overlay entry may use; renderRole substitutes them as in a template.
var guardOverlayTokens = []string{"@FACTORY_LIVE_HOME@", "@FACTORY_HOME_DIR@", "@FACTORY_USER_CONFIG@"}

// CheckDenyRule says why s cannot be a deny entry of the overlay.
func CheckDenyRule(s string) error {
	if s != strings.TrimSpace(s) || s == "" {
		return fmt.Errorf("enter a rule such as Bash(curl:*) or WebFetch, without spaces around it")
	}
	if len(s) > 450 || !denyRuleRe.MatchString(s) {
		return fmt.Errorf("a rule is a tool name, optionally followed by a pattern in parentheses: Bash(curl:*), Edit(/path/**), WebFetch")
	}
	rest := s
	for _, t := range guardOverlayTokens {
		rest = strings.ReplaceAll(rest, t, "")
	}
	if strings.Contains(rest, "@FACTORY_") {
		return fmt.Errorf("unknown @FACTORY_ token: use %s", strings.Join(guardOverlayTokens, ", "))
	}
	return nil
}

// readGuardOverlay reads the overlay of a factory home: nil for no file. A symlink, a damaged file or a bad entry is
// an error, never an empty overlay.
func readGuardOverlay(home string) ([]string, error) {
	p := GuardOverlayPath(home)
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("guard overlay %s: %w", p, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("guard overlay %s is not a regular file: fix or delete it on the factory's machine", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("guard overlay %s: %w", p, err)
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	var o guardOverlay
	if err := json.Unmarshal(b, &o); err != nil || o.Version != guardOverlayVersion {
		return nil, fmt.Errorf("guard overlay %s is damaged (want {\"version\":1,\"deny\":[...]}): fix or delete it on the factory's machine", p)
	}
	for _, d := range o.Deny {
		if err := CheckDenyRule(d); err != nil {
			return nil, fmt.Errorf("guard overlay %s: entry %q: %v", p, d, err)
		}
	}
	return o.Deny, nil
}

// mergeGuardOverlay appends the overlay's entries (tokens already substituted) to permissions.deny of rendered settings
// text. Nothing else changes. With no entries the text is returned unchanged.
func mergeGuardOverlay(text string, deny []string) (string, error) {
	if len(deny) == 0 {
		return text, nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return "", fmt.Errorf("settings are not a JSON object: %w", err)
	}
	perms, _ := doc["permissions"].(map[string]any)
	if perms == nil {
		if _, had := doc["permissions"]; had {
			return "", fmt.Errorf("settings permissions are not an object")
		}
		perms = map[string]any{}
		doc["permissions"] = perms
	}
	var list []any
	if v, had := perms["deny"]; had {
		l, ok := v.([]any)
		if !ok {
			return "", fmt.Errorf("settings permissions.deny is not a list")
		}
		list = l
	}
	seen := map[string]bool{}
	for _, v := range list {
		if s, ok := v.(string); ok {
			seen[s] = true
		}
	}
	for _, d := range deny {
		if !seen[d] {
			list = append(list, d)
			seen[d] = true
		}
	}
	perms["deny"] = list
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return b.String(), nil
}

// GuardOverlayDeny lists the overlay's entries as stored (tokens not substituted), for the Guardrails page.
func GuardOverlayDeny(home string) ([]string, error) { return readGuardOverlay(home) }

// AddGuardDeny adds one deny entry to the overlay, under a lock, written to a temp file (0600) and renamed. It returns
// false when the entry was already there. Removing an entry is not offered: loosening is the owner's decision through
// a PR (or, for an entry added here, an edit of the overlay file on the factory's machine).
func AddGuardDeny(home, rule string) (bool, error) {
	if err := CheckDenyRule(rule); err != nil {
		return false, err
	}
	dir := filepath.Dir(GuardOverlayPath(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	_ = os.Chmod(dir, 0o700)
	lk, err := os.OpenFile(filepath.Join(dir, "guard-deny.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false, err
	}
	defer lk.Close()
	if err := syscall.Flock(int(lk.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	cur, err := readGuardOverlay(home)
	if err != nil {
		return false, err // never rewrite a damaged overlay: that could drop the owner's entries
	}
	for _, d := range cur {
		if d == rule {
			return false, nil
		}
	}
	if len(cur) >= guardOverlayMax {
		return false, fmt.Errorf("the overlay holds %d rules already, the most it takes", guardOverlayMax)
	}
	b, err := json.MarshalIndent(guardOverlay{Version: guardOverlayVersion, Deny: append(cur, rule)}, "", "  ")
	if err != nil {
		return false, err
	}
	p := GuardOverlayPath(home)
	tmp := fmt.Sprintf("%s.tmp%d", p, os.Getpid())
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return false, err
	}
	_, werr := f.Write(append(b, '\n'))
	if werr == nil {
		werr = f.Chmod(0o600)
	}
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, p)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return false, werr
	}
	return true, nil
}
