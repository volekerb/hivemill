// Package freshbox implements the safety boundaries of a native fresh-install
// test. A test account is disposable only when this run established ownership.
package freshbox

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
)

type Account struct {
	UID, GID int
	Home     string
}

// SafetyHost separates read-only preflight from account creation and cleanup.
// Lookup returns fs.ErrNotExist only for an absent account; other errors refuse.
type SafetyHost interface {
	EUID() int
	TTY() bool
	Lookup(string) (Account, error)
	Exists(string) (bool, error)    // lstat semantics: dangling symlinks count as present
	Resolve(string) (string, error) // resolve existing parents even for missing leaves
	PortBusy(int) (bool, error)
}
type Options struct {
	User, Invoker, Home, Results string
	Port                         int
}

var username = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`)

func Under(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && (len(rel) < 3 || rel[:3] != ".."+string(filepath.Separator))
}
func Preflight(h SafetyHost, o Options) (Account, error) {
	fail := func(s string) (Account, error) { return Account{}, errors.New(s) }
	if h.EUID() != 0 {
		return fail("run as root from the owner's terminal")
	}
	if !h.TTY() {
		return fail("stdin must be a terminal for interactive logins")
	}
	if !username.MatchString(o.User) || o.User == "root" {
		return fail("test user must be a plain lowercase account name other than root")
	}
	if o.Invoker == "" || o.Invoker == "root" || o.Invoker == o.User {
		return fail("SUDO_USER must name a different normal account")
	}
	inv, err := h.Lookup(o.Invoker)
	if err != nil {
		return Account{}, fmt.Errorf("lookup invoking account: %w", err)
	}
	if inv.UID == 0 {
		return fail("invoking account must not have uid 0")
	}
	if _, err := h.Lookup(o.User); err == nil {
		return fail("test account already exists; nothing may touch it")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Account{}, fmt.Errorf("lookup test account: %w", err)
	}
	if o.Home != filepath.Join("/home", o.User) {
		return fail("test home must be /home/<test-user>")
	}
	for _, p := range []string{o.Home, filepath.Join("/var/mail", o.User)} {
		exists, err := h.Exists(p)
		if err != nil {
			return Account{}, fmt.Errorf("inspect leftover path: %w", err)
		}
		if exists {
			return fail("test home or mailbox already exists; cleanup must not remove it")
		}
	}
	if o.Port < 1 || o.Port > 65535 {
		return fail("port is outside 1-65535")
	}
	busy, err := h.PortBusy(o.Port)
	if err != nil {
		return Account{}, fmt.Errorf("inspect port: %w", err)
	}
	if busy {
		return fail("test port is in use")
	}
	home, err := h.Resolve(o.Home)
	if err != nil {
		return Account{}, fmt.Errorf("resolve test home: %w", err)
	}
	ownerHome, err := h.Resolve(inv.Home)
	if err != nil {
		return Account{}, fmt.Errorf("resolve invoking home: %w", err)
	}
	scratch, err := h.Resolve("/var/tmp")
	if err != nil {
		return Account{}, fmt.Errorf("resolve scratch root: %w", err)
	}
	if Under(scratch, ownerHome) {
		return fail("scratch root resolves under the invoking account's home")
	}
	if Under(home, ownerHome) {
		return fail("test home resolves under the invoking account's home")
	}
	results, err := h.Resolve(o.Results)
	if err != nil {
		return Account{}, fmt.Errorf("resolve results path: %w", err)
	}
	if Under(results, home) {
		return fail("results file would be deleted with the test home")
	}
	exists, err := h.Exists(o.Results)
	if err != nil {
		return Account{}, fmt.Errorf("inspect results path: %w", err)
	}
	if exists {
		return fail("results file already exists")
	}
	return inv, nil
}

// Ownership is acquired only after preflight and the run's useradd attempt.
// Exit 9 means another creator won the race, including when its account exists.
// Interrupted useradd can still have created the account; inspect its identity.
type Ownership struct {
	User, Home string
	UID        int
	Created    bool
}

func Claim(h SafetyHost, o Options, useraddExit int) (Ownership, error) {
	own := Ownership{User: o.User, Home: o.Home}
	if useraddExit == 9 {
		return own, errors.New("test account appeared concurrently; it is not owned by this run")
	}
	a, err := h.Lookup(o.User)
	if errors.Is(err, fs.ErrNotExist) {
		return own, nil
	}
	if err != nil {
		return own, fmt.Errorf("cannot establish account ownership: %w", err)
	}
	if a.UID <= 0 || a.Home != o.Home {
		return own, errors.New("created account identity does not match the test home")
	}
	own.UID = a.UID
	own.Created = true
	return own, nil
}

// CheckIdentity must run again immediately before cleanup commands. It prevents
// name-based deletion if the account was replaced after creation.
func (o Ownership) CheckIdentity(h SafetyHost) error {
	if !o.Created || o.UID <= 0 {
		return errors.New("this run does not own the test account")
	}
	a, err := h.Lookup(o.User)
	if err != nil {
		return fmt.Errorf("cannot verify cleanup identity: %w", err)
	}
	if a.UID != o.UID || a.Home != o.Home {
		return errors.New("test account identity changed; refuse cleanup")
	}
	return nil
}
