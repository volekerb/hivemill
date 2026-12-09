package freshbox

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const PublicRepo = "https://github.com/volekerb/hivemill.git"

func Main(ctx context.Context, args []string, input *os.File, terminal, stderr io.Writer) int {
	fs := flag.NewFlagSet("ci-freshbox", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "fbtest", "new disposable account (must not already exist)")
	port := fs.Int("port", 8799, "loopback observability port")
	repo := fs.String("repo", PublicRepo, "repository cloned by the native installer")
	ref := fs.String("ref", "main", "git ref to install")
	out := fs.String("out", "", "new private results file outside the disposable home")
	goBin := fs.String("go-bin", "", "absolute Go binary accessible to the disposable user")
	tokenFile := fs.String("gh-token-file", "", "optional token file, or - for hidden terminal input")
	login := fs.Int("login-timeout", 900, "seconds allowed for each interactive login")
	plan := fs.Bool("dry-run", false, "describe the flow; create nothing")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "unexpected positional arguments")
		return 2
	}
	if *goBin == "" {
		if p, err := exec.LookPath("go"); err == nil {
			*goBin, _ = filepath.Abs(p)
		}
	}
	if *login < 1 || int64(*login) > int64((1<<63-1)/time.Second) {
		fmt.Fprintln(stderr, "login timeout is outside the supported range")
		return 2
	}
	o := TrialOptions{Safety: Options{User: *user, Invoker: os.Getenv("SUDO_USER"), Home: filepath.Join("/home", *user), Results: *out, Port: *port}, Repo: *repo, Ref: *ref, GoBinary: *goBin, LoginTimeout: time.Duration(*login) * time.Second}
	if !username.MatchString(*user) || *user == "root" || *port < 1 || *port > 65535 {
		fmt.Fprintln(stderr, "invalid test user or port")
		return 2
	}
	if err := ValidateTrial(o); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *plan {
		fmt.Fprintln(terminal, "PLAN: require Linux, root via sudo, a terminal, an absent disposable account/home/mailbox, and a free loopback port.")
		fmt.Fprintln(terminal, "PLAN: create a private results file; create the disposable account; stage this native executable outside the owner's home.")
		fmt.Fprintln(terminal, "PLAN: install verified dependencies; perform isolated Claude/GitHub logins; clone and build the requested native ref.")
		fmt.Fprintln(terminal, "PLAN: start hc, daemon, obs, planner; require live planner, heartbeat, owned processes and native obs API.")
		fmt.Fprintln(terminal, "PLAN: always log out, stop owned processes/core, delete only the owned account, verify no UID processes remain, remove owned scratch.")
		fmt.Fprintln(terminal, "RESULT PLAN (startup test; does not prove a task can merge)")
		return 0
	}
	if runtime.GOOS != "linux" {
		fmt.Fprintln(stderr, "fresh-box account test requires Linux")
		return 2
	}
	h := OSHost{}
	if o.Safety.Results == "" {
		inv, err := h.Lookup(o.Safety.Invoker)
		if err != nil {
			fmt.Fprintln(stderr, "cannot resolve invoking account")
			return 2
		}
		o.Safety.Results = defaultResultsPath(inv, time.Now())
	}
	inv, err := Preflight(h, o.Safety)
	if err != nil {
		fmt.Fprintln(stderr, "fresh-box refused:", err)
		return 2
	}
	// The disposable account runs --go-bin later; refuse now, before it exists.
	if err := CheckGoBinary(h, o.GoBinary); err != nil {
		fmt.Fprintln(stderr, "fresh-box refused:", err)
		return 2
	}
	if *tokenFile != "" {
		var raw []byte
		if *tokenFile == "-" {
			raw, err = readHidden(ctx, input, stderr)
		} else {
			raw, err = readTokenFile(*tokenFile)
		}
		if err != nil || len(raw) > 65536 {
			fmt.Fprintln(stderr, "cannot read a bounded GitHub token")
			return 2
		}
		o.Token, err = ValidateToken(string(raw))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	results, err := OpenResults(o.Safety.Results, inv, terminal, o.Token)
	if err != nil {
		fmt.Fprintln(stderr, "cannot create private results file:", err)
		return 2
	}
	_ = results.Line("PASS preflight; starting native fresh-box test")
	code := RunTrial(ctx, h, o, input, terminal, results)
	if err = results.Close(); err != nil {
		fmt.Fprintln(stderr, "failed to close results file")
		return 1
	}
	return code
}

// Trimmed line input is kept separate from command arguments and log messages.
func tokenLine(s string) string { return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r") }

// A token file must be regular. Nonblocking open prevents a FIFO path from
// trapping the process before it can inspect the opened descriptor.
func readTokenFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > 65536 {
		return nil, errors.New("token input must be a bounded regular file")
	}
	return io.ReadAll(io.LimitReader(f, 65537))
}

func defaultResultsPath(inv Account, now time.Time) string {
	return filepath.Join(inv.Home, "hivemill-freshbox-"+now.UTC().Format("20060102T150405.000000000Z")+".log")
}
