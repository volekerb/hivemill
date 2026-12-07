package workercred

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"factory/go/internal/shlex"
	"golang.org/x/sys/unix"
)

var ErrSetup = errors.New("cannot prepare worker credential files")
var agentRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

type Setup struct {
	Home, Agent, TokenPath, Binary, GH, Path string
	Repos                                    []string
	Name, Email                              string
}

// Prepare writes paths and commands only. Token contents never enter generated
// files or the returned environment. Directory-relative writes do not follow
// a substituted agent/bin/gh directory or an existing file symlink.
func Prepare(o Setup) (env map[string]string, err error) {
	defer func() {
		if err != nil {
			err = ErrSetup
		}
	}()
	if !agentRE.MatchString(o.Agent) || !filepath.IsAbs(o.Home) || !filepath.IsAbs(o.Binary) || !filepath.IsAbs(o.GH) || !filepath.IsAbs(o.TokenPath) || len(o.Repos) == 0 {
		return nil, ErrSetup
	}
	for _, dir := range filepath.SplitList(o.Path) {
		if !filepath.IsAbs(dir) {
			return nil, ErrSetup
		}
	}
	if o.Path == "" {
		return nil, ErrSetup
	}
	for _, s := range o.Repos {
		if !slugRE.MatchString(s) {
			return nil, ErrSetup
		}
	}
	if strings.ContainsAny(o.Name+o.Email+o.Home+o.Binary+o.GH+o.TokenPath, "\x00\r\n") {
		return nil, ErrSetup
	}
	cfg, err := filepath.EvalSymlinks(filepath.Join(o.Home, ".config", "factory"))
	if err != nil {
		return nil, err
	}
	token, err := filepath.EvalSymlinks(o.TokenPath)
	if err != nil || filepath.Dir(token) != cfg {
		return nil, ErrSetup
	}
	if _, err = ReadToken(o.TokenPath); err != nil {
		return nil, err
	}
	fd, err := unix.Open(o.Home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { unix.Close(fd) }()
	var homeStat unix.Stat_t
	if err = unix.Fstat(fd, &homeStat); err != nil || homeStat.Uid != uint32(os.Getuid()) {
		return nil, ErrSetup
	}
	for _, part := range []string{".local", "state", "hivemill", "ghcred", o.Agent} {
		next, e := openChild(fd, part, part == "ghcred" || part == o.Agent)
		if e != nil {
			return nil, e
		}
		unix.Close(fd)
		fd = next
	}
	dir := filepath.Join(o.Home, ".local", "state", "hivemill", "ghcred", o.Agent)
	helper := "!" + shlex.Quote(o.Binary) + " worker-credential git-credential " + shlex.Quote(strings.Join(o.Repos, ","))
	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\t", `\t`).Replace(s) + `"`
	}
	config := "[user]\n\tname = " + quote(o.Name) + "\n\temail = " + quote(o.Email) + "\n[credential]\n\thelper =\n\tuseHttpPath = true\n[credential \"https://github.com\"]\n\thelper = " + quote(helper) + "\n"
	if err = writeFile(fd, "gitconfig", config, 0600); err != nil {
		return nil, err
	}
	bin, err := openChild(fd, "bin", true)
	if err != nil {
		return nil, err
	}
	defer unix.Close(bin)
	gh, err := openChild(fd, "gh", true)
	if err != nil {
		return nil, err
	}
	unix.Close(gh)
	shim := "#!/bin/sh\nexec " + shlex.Quote(o.Binary) + " worker-credential gh-shim " + shlex.Quote(o.GH) + " " + shlex.Quote(filepath.Join(dir, "gh")) + " \"$@\"\n"
	if err = writeFile(bin, "gh", shim, 0700); err != nil {
		return nil, err
	}
	return map[string]string{
		"PATH":              filepath.Join(dir, "bin") + string(os.PathListSeparator) + o.Path,
		"GIT_CONFIG_GLOBAL": filepath.Join(dir, "gitconfig"), "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_COUNT": "0", "GIT_CONFIG_PARAMETERS": "",
		"GIT_TERMINAL_PROMPT": "0", "GIT_ASKPASS": "", "SSH_ASKPASS": "",
		"GH_CONFIG_DIR": filepath.Join(dir, "gh"), "FACTORY_GH_TOKEN_FILE": o.TokenPath,
		"GH_TOKEN": "", "GITHUB_TOKEN": "", "GH_ENTERPRISE_TOKEN": "", "GITHUB_ENTERPRISE_TOKEN": "",
	}, nil
}

func openChild(parent int, name string, private bool) (int, error) {
	if err := unix.Mkdirat(parent, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return -1, err
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err == nil && st.Uid != uint32(os.Getuid()) {
		err = ErrSetup
	}
	if err == nil && private {
		err = unix.Fchmod(fd, 0700)
	}
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func writeFile(dir int, name, data string, mode uint32) error {
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	tmp := fmt.Sprintf(".tmp-%x", random)
	fd, err := unix.Openat(dir, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dir, tmp, 0)
	f := os.NewFile(uintptr(fd), "worker-credential-setup")
	if _, err = f.WriteString(data); err == nil {
		err = f.Chmod(os.FileMode(mode))
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return unix.Renameat(dir, tmp, dir, name)
}
