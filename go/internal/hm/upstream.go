package hm

// Upstream filing (docs/option-b-runner.md#filing-upstream): a standalone runner has no row for the factory's backlog,
// which lives in another runner's database. Its planner files and follows factory tasks there over ssh.

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"factory/go/internal/shlex"
)

var (
	upstreamTargetRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._@-]*$`) // never an ssh option
	upstreamFiledRe  = regexp.MustCompile(`(?m)^(T-\d+) todo in (G-\d+)$`)
	upstreamTaskRe   = regexp.MustCompile(`^T-\d+$`)
	upstreamGoalRe   = regexp.MustCompile(`^G-\d+$`)
)

const upstreamTimeout = 60 * time.Second

const upstreamFiledEvent = "upstream.filed"

// noTaskRow: an event that names a task without being part of a run of it, so the report and obs make no row for it.
func noTaskRow(event string) bool { return event == repointedEvent || event == upstreamFiledEvent }

// UpstreamTask is a task to file on the factory runner.
type UpstreamTask struct {
	Title, Spec, Acceptance string
	Priority                int // under 0: the factory runner's default
}

// upstreamTarget is config upstream, TARGET:/FACTORY_HOME.
func (r *Runner) upstreamTarget() (target, home string, err error) {
	v := strings.TrimSpace(r.Store.Cfg("upstream"))
	if v == "" {
		return "", "", fmt.Errorf("%w: config upstream is not set (`hivemill config upstream TARGET:/FACTORY_HOME`)", ErrRefused)
	}
	target, home, _ = strings.Cut(v, ":")
	if !upstreamTargetRe.MatchString(target) || !path.IsAbs(home) {
		return "", "", fmt.Errorf("%w: config upstream %q: want an ssh target, ':' and the absolute FACTORY_HOME of the factory runner",
			ErrRefused, v)
	}
	return target, home, nil
}

// warnf keeps warnings off stdout, which is the answer (the new task id).
func (r *Runner) warnf(f string, a ...any) {
	if r.Warn != nil {
		fmt.Fprintf(r.Warn, f, a...)
	}
}

// upstreamHead is what comes before the hivemill arguments in the script upstreamCommand wraps.
func upstreamHead(home string) string {
	return "FACTORY_HOME=" + shlex.Quote(home) + "; export FACTORY_HOME; hivemill "
}

// upstreamCommand is the one form of an upstream call: upstreamRun sends it and `upstream serve` accepts nothing else.
func upstreamCommand(home string, args []string) string {
	return sshCommand(upstreamHead(home) + quoteAll(args))
}

// upstreamAddArgs are the arguments of an upstream filing, under 0 meaning no priority. The spec comes over stdin: it
// is the long text, and one argument is limited.
func upstreamAddArgs(goal, title, acceptance, from string, priority int) []string {
	args := []string{"task", "add", "--goal=" + goal, "--title=" + title, "--spec-file=-", "--acceptance=" + acceptance,
		"--upstream-from=" + from}
	if priority >= 0 {
		args = append(args, "--priority="+strconv.Itoa(priority))
	}
	return args
}

// upstreamRun runs one hivemill command on the factory runner. A refusal there is a refusal here, and so is a usage
// error (2) or a missing hivemill (127): in both nothing ran.
func (r *Runner) upstreamRun(target, home, stdin string, args ...string) (string, error) {
	if r.SSH == nil {
		return "", fmt.Errorf("no ssh transport")
	}
	rc, out, errs := r.SSH(target, stdin, upstreamTimeout, upstreamCommand(home, args))
	if rc == 0 {
		if w := strings.TrimSpace(errs); w != "" {
			r.warnf("hivemill: ssh %s: %s\n", target, w)
		}
		return out, nil
	}
	err := fmt.Errorf("ssh %s: exit %d: %s", target, rc, strings.TrimSpace(errs+"\n"+out))
	// a Go crash exits 2 as well, and it may come after the task was stored
	crashed := strings.Contains(errs, "panic:") || strings.Contains(errs, "fatal error:")
	if rc == 2 && !crashed || rc == 3 || rc == 127 {
		err = fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return out, err
}

// UpstreamAdd lints t here, files it under config upstream_goal on the factory runner and returns the new task id.
func (r *Runner) UpstreamAdd(t UpstreamTask) (string, error) {
	target, home, err := r.upstreamTarget()
	if err != nil {
		return "", err
	}
	goal := strings.ToUpper(strings.TrimSpace(r.Store.Cfg("upstream_goal")))
	if !upstreamGoalRe.MatchString(goal) {
		return "", fmt.Errorf("%w: config upstream_goal %q: set it to the factory runner's goal for these tasks (G-123)", ErrRefused, goal)
	}
	title := strings.TrimSpace(t.Title)
	if title == "" || strings.ContainsAny(title, "\r\n") || strings.TrimSpace(t.Spec) == "" {
		return "", fmt.Errorf("%w: a task needs a one-line title and a spec", ErrRefused)
	}
	// `upstream serve` rebuilds the command from its text, so a byte that is not UTF-8 would not survive
	from := MachineName(r.Store.Cfg("machine_name"))
	if !utf8.ValidString(title) || !utf8.ValidString(t.Acceptance) || !utf8.ValidString(from) {
		return "", fmt.Errorf("%w: the title, the criteria and the machine name must be UTF-8", ErrRefused)
	}
	if probs := append(FilingProblems(t.Acceptance), SizeProblems(t.Spec, t.Acceptance, r.Store.Cfg)...); len(probs) > 0 {
		return "", fmt.Errorf("%w: the criteria fail the spec gate:\n  - %s", ErrRefused, strings.Join(probs, "\n  - "))
	}
	args := upstreamAddArgs(goal, title, t.Acceptance, from, t.Priority)
	out, err := r.upstreamRun(target, home, t.Spec, args...)
	m := upstreamFiledRe.FindAllStringSubmatch(out, -1)
	if len(m) == 0 {
		if err == nil {
			err = fmt.Errorf("ssh %s: no new task id in the answer: %s", target, strings.TrimSpace(out))
		}
		if errors.Is(err, ErrRefused) {
			return "", err
		}
		return "", fmt.Errorf("%w\n(the task may have been filed: check the factory runner before you file it again)", err)
	}
	if len(m) != 1 || m[0][2] != goal {
		return "", fmt.Errorf("ssh %s: ambiguous or mismatched filing receipt (the task may have been filed: check the factory runner before you file it again)", target)
	}
	if err != nil {
		r.warnf("hivemill: filed, but then: %v\n", err)
	}
	// a filed id stands even when ssh failed afterwards: reporting a failure would file it twice
	id, g := m[len(m)-1][1], m[len(m)-1][2]
	if err := r.Log.Emit(upstreamFiledEvent, nil, Event{Data: map[string]any{
		"by": r.actor(), "upstream": target, "upstream_task": id, "upstream_goal": g, "title": title}}); err != nil {
		r.warnf("hivemill: %s is filed, but the event was not logged: %v\n", id, err)
	}
	return id, nil
}

// UpstreamStatus is the state of a task on the factory runner: its `task show` without the spec and criteria.
func (r *Runner) UpstreamStatus(id string) (string, error) {
	if !upstreamTaskRe.MatchString(id) {
		return "", fmt.Errorf("%w: upstream status needs a task id (T-1234)", ErrRefused)
	}
	target, home, err := r.upstreamTarget()
	if err != nil {
		return "", err
	}
	out, err := r.upstreamRun(target, home, "", "task", "show", id)
	if err != nil {
		return "", err
	}
	head, _, ok := strings.Cut(out, "\n\nSpec:\n")
	if !ok || !strings.HasPrefix(head, id+" ") {
		return "", fmt.Errorf("ssh %s: not a `task show` of %s: %s", target, id, firstLine(out))
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if last := lines[len(lines)-1]; strings.HasPrefix(last, "run: ") {
		head += "\n" + last
	}
	return head + "\n", nil
}
