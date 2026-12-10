package hm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A project's own gate command (`hivemill project add --gate CMD`): the gate's "affected" check runs it in the task
// clone instead of the native Go fallback, so each project is tested with its own tools (pnpm, go, cargo, make ...).

// projectGate is the gate command and its timeout of a project ("" when it has none).
func (r *Runner) projectGate(project string) (string, time.Duration) {
	cmd, limit, _ := r.readProjectGate(project)
	return cmd, limit
}

// readProjectGate is projectGate that tells a failed read from a project without a gate command.
func (r *Runner) readProjectGate(project string) (string, time.Duration, error) {
	return r.readGate(project, false)
}

// readPRGate is readProjectGate for a PR head: pr_gate_cmd when the project sets one, else gate_cmd. Main always uses
// readProjectGate, so gate_cmd stays the full run there.
func (r *Runner) readPRGate(project string) (string, time.Duration, error) {
	return r.readGate(project, true)
}

func (r *Runner) readGate(project string, pr bool) (string, time.Duration, error) {
	s, ok := r.Store.(*SQLite)
	if !ok || project == "" {
		return "", 0, nil
	}
	var cmd, prCmd string
	var secs int
	// main reads never touch pr_gate_cmd, so they work on a DB that lacks the column
	q, dest := `SELECT gate_cmd, gate_timeout_s FROM projects WHERE id=?`, []any{&cmd, &secs}
	if pr {
		q, dest = `SELECT gate_cmd, gate_timeout_s, pr_gate_cmd FROM projects WHERE id=?`, []any{&cmd, &secs, &prCmd}
	}
	if err := s.db.QueryRow(q, project).Scan(dest...); errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	} else if err != nil {
		return "", 0, err
	}
	if pr && strings.TrimSpace(prCmd) != "" {
		if strings.TrimSpace(cmd) == "" {
			return "", 0, errors.New("pr_gate_cmd requires a nonempty gate_cmd for main")
		}
		cmd = prCmd
	}
	if secs <= 0 {
		value, err := r.Store.CfgErr("local_ci_timeout_s")
		if err != nil {
			return cmd, 0, err
		}
		secs, err = strconv.Atoi(strings.TrimSpace(value))
		if err != nil || secs <= 0 {
			secs = 3600
		}
	}
	return cmd, time.Duration(secs) * time.Second, nil
}

// MaySetProjectGate is SetProjectGate's refusals that need no DB: the caller and an empty command. `hivemill project
// gate` asks it before the dry run, so a refused caller never runs the proposed command.
func (r *Runner) MaySetProjectGate(cmd string) error {
	if r.OwnerWords == "" && (r.Env.AgentSession || (r.Env.Actor != "" && r.Env.Actor != "owner")) {
		return fmt.Errorf("%w: project gate is the owner's: run it from the owner's shell, or from the boss with --owner-words 'EXACT WORDS'", ErrRefused)
	}
	if strings.TrimSpace(cmd) == "" {
		return fmt.Errorf("%w: empty gate: a project's gate is replaced, never removed", ErrRefused)
	}
	return nil
}

// DryRunProjectGate runs a proposed gate command in dir the way the gate runs gate_cmd: bash in its own process group,
// the caller's environment filtered as local CI filters a gate job's (jobEnv: no Claude or GitHub tokens, no FACTORY_
// or guard variables), and the project's gate timeout (exit 124). Cancelling ctx kills the command's group, so an
// interrupted dry run leaves no command behind. It returns the exit code and the whole output, or the error that kept it from reading the timeout.
func (r *Runner) DryRunProjectGate(ctx context.Context, project, dir, cmd string) (int, string, error) {
	_, limit, err := r.readProjectGate(project)
	if err != nil {
		return 0, "", fmt.Errorf("dry run: read the gate timeout of %s: %w", project, err)
	}
	if limit <= 0 {
		limit = time.Hour
	}
	// its own session, as local CI detaches a gate job: no controlling terminal, so a step that reads one fails at once
	// no variable that points git at the caller's repository: git in the command works on the clone
	env := slices.DeleteFunc(jobEnv(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(dryRunGitVars, name) || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
	})
	rc, out, errs := runCtxAttr(ctx, &syscall.SysProcAttr{Setsid: true}, limit, dir, "", gateTimeoutEnv(env, limit), "bash", "-c", cmd)
	return rc, out + errs, nil
}

// dryRunGitVars point git at another repository or config; a dry run drops them.
var dryRunGitVars = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"}

// SetProjectGate replaces gate_cmd of an existing project (`hivemill project gate`) and emits project.gate_changed with
// the old and new value. The gate is a merge key: an agent needs the owner's words. An empty gate is refused, so a
// ci_gate none project never loses its only CI. prGate reports that PR heads of a ci_gate none
// project run pr_gate_cmd instead of the new value.
func (r *Runner) SetProjectGate(project, cmd string) (prGate bool, err error) {
	if err := r.MaySetProjectGate(cmd); err != nil {
		return false, err
	}
	s, err := r.sq()
	if err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// Write first: a transaction that reads and then writes fails at once, without busy_timeout, when the daemon
	// commits in between.
	if _, err := tx.Exec(`UPDATE projects SET gate_cmd=gate_cmd WHERE id=?`, project); err != nil {
		return false, err
	}
	var old string
	if err := tx.QueryRow(`SELECT gate_cmd FROM projects WHERE id=?`, project).Scan(&old); errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("%w: no project %s (`hivemill project add`)", ErrRefused, project)
	} else if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE projects SET gate_cmd=? WHERE id=?`, cmd, project); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if err := r.Log.Emit("project.gate_changed", nil, Event{Project: project, Data: map[string]any{"old": old, "new": cmd}}); err != nil {
		return false, fmt.Errorf("the gate of %s changed, but its event was not written: %w", project, err)
	}
	pr, _, err := r.readPRGate(project)
	return err == nil && pr != cmd && r.ciNone(project), nil
}

// runProjectGate runs the gate command with bash in the clone (the environment without Claude or GitHub tokens) and
// passes on exit 0. The output goes to gate-cmd.log in the round's log dir.
func (r *Runner) runProjectGate(wt, cmd string, limit time.Duration, logdir string) (bool, string) {
	return r.runProjectGateAt(place{r: r}, nil, wt, cmd, limit, logdir)
}

// runProjectGateAt is runProjectGate where the worktree is; the log is written here. A run's gate on this machine
// carries the run's marker, so what it leaves behind is reaped when the run ends (reap.go).
func (r *Runner) runProjectGateAt(p place, run *Run, wt, cmd string, limit time.Duration, logdir string) (bool, string) {
	rc, _, note := r.execProjectGateAt(p, run, wt, cmd, limit, logdir)
	return rc == 0, note
}

// execProjectGate is runProjectGate with the exit code and the whole output.
func (r *Runner) execProjectGate(wt, cmd string, limit time.Duration, logdir string) (int, string, string) {
	return r.execProjectGateAt(place{r: r}, nil, wt, cmd, limit, logdir)
}

func (r *Runner) execProjectGateAt(p place, run *Run, wt, cmd string, limit time.Duration, logdir string) (int, string, string) {
	argv := []string{"bash", "-c", cmd}
	env := cleanEnv()
	if p.machine != "" {
		argv = append([]string{"env", gateTimeoutValue(limit)}, argv...)
	} else {
		env = append(r.markEnv(run, env), "GATE_REPORT_DIR="+filepath.Join(logdir, "reports"))
	}
	rc, text := p.sh(wt, limit, gateTimeoutEnv(env, limit), argv...)
	log := filepath.Join(logdir, "gate-cmd.log")
	_ = os.WriteFile(log, []byte(text), 0o600)
	return rc, text, gateNote(cmd, rc, limit, log, text)
}

// gateNote is the gate's line about one gate_cmd result.
func gateNote(cmd string, rc int, limit time.Duration, log, text string) string {
	switch {
	case rc == 0:
		return fmt.Sprintf("project gate `%s` ok", cmd)
	case rc == 124:
		return fmt.Sprintf("project gate `%s` timed out after %s (log %s)", cmd, limit, log)
	}
	return fmt.Sprintf("project gate `%s` exited %d (log %s):\n%s", cmd, rc, log, lastLines(text, 8))
}

// gateTimeoutValue is the recorded runner limit, never an inherited caller value.
func gateTimeoutValue(limit time.Duration) string {
	return "GATE_TIMEOUT_S=" + strconv.FormatInt(max(1, int64(limit/time.Second)), 10)
}

func gateTimeoutEnv(env []string, limit time.Duration) []string {
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GATE_TIMEOUT_S=") })
	return append(env, gateTimeoutValue(limit))
}
