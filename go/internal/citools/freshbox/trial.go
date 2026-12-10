package freshbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

type TrialOptions struct {
	Safety              Options
	Repo, Ref, GoBinary string
	Token               string
	LoginTimeout        time.Duration
}
type TrialHost interface {
	RuntimeHost
	CleanupHost
	// StageSelf creates a private owned scratch directory containing this
	// executable, made readable/executable for the disposable account only as
	// needed. The cleanup callback removes only that directory.
	StageSelf() (path string, remove func() error, err error)
	PathFS // read-only go-bin preflight before account creation
}
type Reporter interface{ Line(string) error }
type reportWriter struct{ report Reporter }

func (w reportWriter) Write(b []byte) (int, error) {
	err := w.report.Line(strings.TrimSuffix(string(b), "\n"))
	return len(b), err
}

// RunTrial starts only after Preflight and opening the exclusive results log.
// Cleanup runs on every exit, including panics and cancelled interactive work,
// with a fresh cleanup context rather than the cancelled operation context.
func RunTrial(ctx context.Context, h TrialHost, o TrialOptions, input io.Reader, terminal io.Writer, report Reporter) (code int) {
	code = 1
	var own Ownership
	var state RuntimeState
	var remove func() error
	defer func() {
		if recover() != nil {
			_ = report.Line("FAIL unexpected failure; cleaning up owned resources")
			code = 1
		}
		if err := safeCleanupCall(func() error { return Cleanup(h, own, state.Processes, state.CoreStarted, reportWriter{report}) }); err != nil {
			_ = report.Line("FAIL cleanup: " + err.Error())
			code = 1
		}
		if remove != nil {
			if err := safeCleanupCall(remove); err != nil {
				_ = report.Line("FAIL scratch cleanup")
				code = 1
			}
		}
		if durable, ok := report.(interface{ Err() error }); ok && durable.Err() != nil {
			code = 1
		}
		if ctx.Err() != nil {
			code = 1
		}
		if code == 0 {
			_ = report.Line("RESULT PASS native startup and cleanup")
		} else {
			_ = report.Line("RESULT FAIL native fresh-box test")
		}
	}()
	fail := func(message string) int { _ = report.Line("FAIL " + message); return 1 }
	if ctx.Err() != nil {
		return fail("interrupted before account creation")
	}
	// Revalidate immediately before creation: the earlier preflight preceded
	// opening the results file and prompting for an optional token.
	if _, err := h.Lookup(o.Safety.User); err == nil {
		return fail("test account appeared before creation")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fail("cannot confirm account absence")
	}
	for _, path := range []string{o.Safety.Home, filepath.Join("/var/mail", o.Safety.User)} {
		exists, e := h.Exists(path)
		if e != nil || exists {
			return fail("test home or mailbox appeared before creation")
		}
	}
	// The disposable account must be able to run --go-bin; refuse while no
	// account exists rather than after creating one.
	if err := CheckGoBinary(h, o.GoBinary); err != nil {
		return fail(err.Error())
	}
	create := Command{Args: []string{"useradd", "--create-home", "--shell", "/bin/bash", "--home-dir", o.Safety.Home, o.Safety.User}, Dir: "/", Timeout: time.Minute}
	result := h.Run(ctx, create)
	if !result.Started {
		return fail("account creation command never started; no ownership acquired")
	}
	var err error
	own, err = Claim(h, o.Safety, result.Code)
	if err != nil {
		return fail(err.Error())
	}
	if result.Code != 0 || !own.Created {
		return fail("test account creation did not complete")
	}
	_ = report.Line("PASS created disposable account")
	staged, cleanup, err := h.StageSelf()
	remove = cleanup
	if err != nil {
		return fail("stage native installer: " + err.Error())
	}
	userSpec := func(args ...string) Command {
		return Command{Args: UserCommand(own, args...), Dir: own.Home, Timeout: 15 * time.Minute}
	}
	run := func(label string, spec Command, allowed ...int) CommandResult {
		if ctx.Err() != nil {
			return CommandResult{Code: 124}
		}
		if err := own.CheckIdentity(h); err != nil {
			return CommandResult{Code: 127}
		}
		r := h.Run(ctx, spec)
		ok := false
		for _, c := range allowed {
			if r.Code == c {
				ok = true
			}
		}
		if !ok {
			_ = report.Line(fmt.Sprintf("FAIL %s (exit %d)", label, r.Code))
		}
		return r
	}
	for _, args := range [][]string{{"mkdir", "-p", own.Home + "/.local/bin", own.Home + "/.xdg-runtime"}, {"chmod", "0700", own.Home + "/.xdg-runtime"}, {"ln", "-s", o.GoBinary, own.Home + "/.local/bin/go"}, {"go", "version"}} {
		if r := run("prepare native toolchain", userSpec(args...), 0); r.Code != 0 {
			return 1
		}
	}
	installer := userSpec(staged, "--install-child", "--yes", "--no-systemd", "--repo-url", o.Repo, "--ref", o.Ref)
	first := run("install dependencies", installer, 3)
	// The fresh account has no authentication; the installer's auth boundary is
	// the only accepted stopping point. Another exit 3 must not count as setup.
	if first.Code != 3 || !strings.Contains(first.Output, "Run this in your own terminal: gh auth login") {
		return fail("installer did not reach the expected authentication boundary")
	}
	_ = report.Line("PASS native dependencies installed; waiting for owner login")
	printInteractiveSteps(report, o.LoginTimeout, o.Token != "")
	login := userSpec("claude")
	login.Timeout, login.Input, login.Terminal = o.LoginTimeout, input, terminal
	beginSteps(report, false, false)
	if r := run("Claude login (complete /login, then /exit)", login, 0); r.Code != 0 {
		return 1
	}
	login = userSpec("gh", "auth", "login")
	login.Timeout = o.LoginTimeout
	if o.Token != "" {
		login.Args = UserCommand(own, "gh", "auth", "login", "--with-token")
		login.Input = strings.NewReader(o.Token + "\n")
	} else {
		login.Input, login.Terminal = input, terminal
	}
	_ = report.Line("Waiting for GitHub login; interactive output is not recorded")
	beginSteps(report, true, o.Token != "")
	if r := run("GitHub login", login, 0); r.Code != 0 {
		return 1
	}
	if r := run("GitHub credential setup", userSpec("gh", "auth", "setup-git"), 0); r.Code != 0 {
		return 1
	}
	if r := run("native installation", installer, 0); r.Code != 0 || !strings.Contains(r.Output, "RESULT PASS") {
		return fail("native installation did not pass")
	}
	_ = report.Line("PASS native installation; checking planner, daemon and obs")
	state, err = VerifyRuntime(ctx, h, own, o.Safety.Port)
	if err != nil {
		return fail(err.Error())
	}
	_ = report.Line("PASS native startup (not a task-to-merge test)")
	return 0
}

func ValidateTrial(o TrialOptions) error {
	if o.LoginTimeout <= 0 {
		return errors.New("login timeout must be positive")
	}
	if !strings.HasPrefix(o.GoBinary, "/") || strings.ContainsAny(o.GoBinary, "\n\r") {
		return errors.New("Go binary must be an absolute path")
	}
	for _, v := range []string{o.Repo, o.Ref} {
		if v == "" || strings.HasPrefix(v, "-") || strings.ContainsAny(v, "\r\n") {
			return errors.New("invalid repository or ref")
		}
	}
	return nil
}
