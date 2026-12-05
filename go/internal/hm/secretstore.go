package hm

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Secrets the console sets (obs_settings_keys.go). They are write-only: the console can set, replace and delete a
// value but never reads one back. On macOS a value lives in the login keychain as a generic password (service
// "hivemill", account NAME), written through `security -i` with the value hex-encoded on stdin, so it never appears in
// a process list. Elsewhere it is one 0600 file per secret under ~/.config/hivemill/secrets (directory 0700). Beside
// the values, an index of names and change times (no values) lives in state/hivemill/console/secrets.json (0600), so
// the page can list them without asking the keychain for every item.
//
// SecretGet is the one read path, for later consumers. No existing consumer (gh, alert_cmd, ntfy, the release job)
// reads through it yet.

// SecretService is the keychain service every console secret is stored under.
const SecretService = "hivemill"

// secretMaxLen caps a value: tokens and keys, not files.
const secretMaxLen = 8 << 10

var secretNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// CheckSecretName says why name cannot name a secret. Beyond ^[A-Za-z0-9_.-]{1,64}$, a name may not start with a dot
// or a dash: "." and ".." would be path components, and a leading dash reads as an option.
func CheckSecretName(name string) error {
	if !secretNameRe.MatchString(name) {
		return fmt.Errorf("a name is 1 to 64 letters, digits, dots, dashes or underscores")
	}
	if name[0] == '.' || name[0] == '-' {
		return fmt.Errorf("a name may not start with a dot or a dash")
	}
	return nil
}

// checkSecretValue refuses an empty value, an oversized one and control characters (a value is one line).
func checkSecretValue(v string) error {
	if v == "" {
		return fmt.Errorf("enter a value")
	}
	if len(v) > secretMaxLen {
		return fmt.Errorf("a value is at most %d bytes; keep key files as files", secretMaxLen)
	}
	if !utf8.ValidString(v) {
		return fmt.Errorf("the value is not valid text")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return fmt.Errorf("a value is one line of text, with no control characters")
		}
	}
	return nil
}

// SecretInfo is what the console may know of a secret: never its value.
type SecretInfo struct {
	Name    string
	Set     bool
	Changed time.Time // zero when unknown
}

// SecretStore holds the console's secrets. Errors never carry a value.
type SecretStore interface {
	Kind() string // "keychain" or "file", for the source badge
	Set(name, value string) error
	Get(name string) (string, error)
	Delete(name string) error
	Info(name string) (SecretInfo, error)
}

// ErrNoSecret is a secret that is not set.
var ErrNoSecret = errors.New("secret not set")

// keychainCLI runs the security tool. stdin carries commands for `security -i`; the output is returned to the
// caller and never logged.
type keychainCLI interface {
	Run(stdin string, args ...string) (stdout string, rc int)
}

type securityCLI struct{}

func (securityCLI) Run(stdin string, args ...string) (string, int) {
	cmd := exec.Command("/usr/bin/security", args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil // discarded: an error line could echo the command
	err := cmd.Run()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.String(), ee.ExitCode()
		}
		return "", -1
	}
	return out.String(), 0
}

// keychainStore is the macOS store: the login keychain through the security CLI.
type keychainStore struct{ cli keychainCLI }

func (k keychainStore) Kind() string { return "keychain" }

func (k keychainStore) Set(name, value string) error {
	if err := CheckSecretName(name); err != nil {
		return err
	}
	if err := checkSecretValue(value); err != nil {
		return err
	}
	// -X takes hex: no quoting in the interactive line, and the value is on stdin only, never in argv
	line := fmt.Sprintf("add-generic-password -U -s %s -a %s -X %s\n", SecretService, name, hex.EncodeToString([]byte(value)))
	if _, rc := k.cli.Run(line, "-i"); rc != 0 {
		return fmt.Errorf("the keychain refused the secret (security exit %d): is the login keychain unlocked?", rc)
	}
	return nil
}

func (k keychainStore) Get(name string) (string, error) {
	if err := CheckSecretName(name); err != nil {
		return "", err
	}
	out, rc := k.cli.Run("", "find-generic-password", "-s", SecretService, "-a", name, "-w")
	if rc == 44 {
		return "", ErrNoSecret
	}
	if rc != 0 {
		return "", fmt.Errorf("the keychain refused to read %s (security exit %d)", name, rc)
	}
	return strings.TrimSuffix(out, "\n"), nil
}

func (k keychainStore) Delete(name string) error {
	if err := CheckSecretName(name); err != nil {
		return err
	}
	_, rc := k.cli.Run("", "delete-generic-password", "-s", SecretService, "-a", name)
	if rc == 44 {
		return ErrNoSecret
	}
	if rc != 0 {
		return fmt.Errorf("the keychain refused to delete %s (security exit %d)", name, rc)
	}
	return nil
}

// mdatRe is the item's modification time in find-generic-password's attribute listing (without -w).
var mdatRe = regexp.MustCompile(`"mdat"<timedate>=\S*\s+"(\d{14})Z`)

func (k keychainStore) Info(name string) (SecretInfo, error) {
	if err := CheckSecretName(name); err != nil {
		return SecretInfo{}, err
	}
	out, rc := k.cli.Run("", "find-generic-password", "-s", SecretService, "-a", name)
	if rc == 44 {
		return SecretInfo{Name: name}, nil
	}
	if rc != 0 {
		return SecretInfo{Name: name}, fmt.Errorf("the keychain did not answer for %s (security exit %d)", name, rc)
	}
	in := SecretInfo{Name: name, Set: true}
	if m := mdatRe.FindStringSubmatch(out); m != nil {
		if t, err := time.Parse("20060102150405", m[1]); err == nil {
			in.Changed = t.UTC()
		}
	}
	return in, nil
}

// fileStore is the store on Linux: one 0600 file per secret in a 0700 directory.
type fileStore struct{ dir string }

// SecretDir is the file store's directory under a user home.
func SecretDir(userHome string) string {
	return filepath.Join(userHome, ".config", "hivemill", "secrets")
}

func (f fileStore) Kind() string { return "file" }

// ensureDir makes the directory 0700 and refuses a symlink or another owner's directory.
func (f fileStore) ensureDir() error {
	if err := os.MkdirAll(filepath.Dir(f.dir), 0o700); err != nil {
		return err
	}
	if err := os.Mkdir(f.dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	st, err := os.Lstat(f.dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("the secrets directory is not a directory (a symlink is refused)")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && int(sys.Uid) != os.Getuid() {
		return fmt.Errorf("the secrets directory belongs to another user")
	}
	return os.Chmod(f.dir, 0o700)
}

func (f fileStore) path(name string) (string, error) {
	if err := CheckSecretName(name); err != nil {
		return "", err
	}
	return filepath.Join(f.dir, name), nil
}

func (f fileStore) Set(name, value string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	if err := checkSecretValue(value); err != nil {
		return err
	}
	if err := f.ensureDir(); err != nil {
		return err
	}
	if st, err := os.Lstat(p); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file (a symlink is refused)", name)
	}
	tmp := filepath.Join(f.dir, fmt.Sprintf(".%s.tmp%d", name, os.Getpid()))
	_ = os.Remove(tmp)
	fh, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("cannot write the secret %s", name)
	}
	_, werr := fh.WriteString(value)
	if werr == nil {
		werr = fh.Chmod(0o600)
	}
	if werr == nil {
		werr = fh.Sync()
	}
	if cerr := fh.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp, p)
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("cannot write the secret %s", name)
	}
	return nil
}

func (f fileStore) Get(name string) (string, error) {
	p, err := f.path(name)
	if err != nil {
		return "", err
	}
	fh, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNoSecret
	}
	if err != nil {
		return "", fmt.Errorf("cannot read the secret %s", name)
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("the secret file %s must be a regular file with mode 0600", name)
	}
	b, err := io.ReadAll(io.LimitReader(fh, secretMaxLen+1))
	if err != nil {
		return "", fmt.Errorf("cannot read the secret %s", name)
	}
	return string(b), nil
}

func (f fileStore) Delete(name string) error {
	p, err := f.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); errors.Is(err, fs.ErrNotExist) {
		return ErrNoSecret
	} else if err != nil {
		return fmt.Errorf("cannot delete the secret %s", name)
	}
	return nil
}

func (f fileStore) Info(name string) (SecretInfo, error) {
	p, err := f.path(name)
	if err != nil {
		return SecretInfo{}, err
	}
	st, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return SecretInfo{Name: name}, nil
	}
	if err != nil {
		return SecretInfo{Name: name}, fmt.Errorf("cannot read the secret %s", name)
	}
	return SecretInfo{Name: name, Set: st.Mode().IsRegular(), Changed: st.ModTime().UTC()}, nil
}

// NewSecretStore is the store of this platform for an environment. Tests replace it.
var NewSecretStore = func(e Env) SecretStore {
	if GOOS == "darwin" {
		return keychainStore{cli: securityCLI{}}
	}
	return fileStore{dir: SecretDir(e.UserHome)}
}

// SecretGet reads a console secret of this user's factory (LoadEnv). It is for later consumers: none reads through it
// yet. The value must never be logged.
func SecretGet(name string) (string, error) { return LoadEnv().SecretGet(name) }

// SecretGet reads a console secret with this environment's store.
func (e Env) SecretGet(name string) (string, error) { return NewSecretStore(e).Get(name) }

// secretIndex lists the names the console has set, with when; never a value.
type secretIndex struct {
	Names map[string]time.Time `json:"names"`
}

func secretIndexPath(e Env) string { return filepath.Join(ConsoleDir(e), "secrets.json") }

// updateSecretIndex records (when set) or drops a name, under a lock.
func updateSecretIndex(e Env, name string, set bool, now time.Time) error {
	dir := ConsoleDir(e)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	fh, err := os.OpenFile(secretIndexPath(e), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer fh.Close()
	_ = fh.Chmod(0o600)
	if err := syscall.Flock(int(fh.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	ix := readIndexFile(fh)
	if set {
		ix.Names[name] = now.UTC()
	} else {
		delete(ix.Names, name)
	}
	b, err := json.Marshal(ix)
	if err != nil {
		return err
	}
	if err := fh.Truncate(0); err != nil {
		return err
	}
	_, err = fh.WriteAt(b, 0)
	return err
}

func readIndexFile(fh *os.File) secretIndex {
	ix := secretIndex{Names: map[string]time.Time{}}
	b := make([]byte, 1<<20)
	n, _ := fh.ReadAt(b, 0)
	if n > 0 && json.Unmarshal(b[:n], &ix) != nil || ix.Names == nil {
		ix = secretIndex{Names: map[string]time.Time{}}
	}
	for k := range ix.Names {
		if CheckSecretName(k) != nil {
			delete(ix.Names, k)
		}
	}
	return ix
}

// SecretNames are the names in the index, sorted.
func SecretNames(e Env) []string {
	fh, err := os.OpenFile(secretIndexPath(e), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil
	}
	defer fh.Close()
	ix := readIndexFile(fh)
	out := make([]string, 0, len(ix.Names))
	for k := range ix.Names {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// SetSecret stores a value and records its name; DeleteSecret removes both. Neither error carries the value.
func SetSecret(e Env, name, value string, now time.Time) error {
	if err := NewSecretStore(e).Set(name, value); err != nil {
		return err
	}
	return updateSecretIndex(e, name, true, now)
}

func DeleteSecret(e Env, name string, now time.Time) error {
	if err := CheckSecretName(name); err != nil {
		return err
	}
	err := NewSecretStore(e).Delete(name)
	if err != nil && !errors.Is(err, ErrNoSecret) {
		return err
	}
	return updateSecretIndex(e, name, false, now)
}
