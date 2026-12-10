// Command hivemill is the Option B core (docs/option-b-runner.md): one Claude Code session per task, a Stop-hook
// gate, a fresh judge and a mechanical merge.
//
//	hivemill run [T-1234]          one pass (advance every run, revert check, start ready tasks), or start one task
//	hivemill run status [T-1234]   one line per run, or one run with its fail reason
//	hivemill run status --peers [--json]  what the obs_peers runners have open, read only
//	hivemill run handoff T-1234    release a keep-draft run that waits for handoff: PR ready, run gated
//	hivemill run stop T-1234
//	hivemill run repair T-1234 [--dry-run]   preserve and salvage a damaged saved run while the daemon is stopped
//	hivemill run --project ID [--no-start]   one pass of one project (how the daemon runs a stable-channel one)
//	hivemill gate hook             Stop hook of a task session (reads the hook JSON on stdin)
//	hivemill gate T-1234           run the gate checks of a run now and print them
//	hivemill gate retry T-1234     retry a held gate infrastructure or baseline failure (the owner's); the boss retries
//	                               one on its own with --reason TEXT, once per head while main is green
//	hivemill judge hook            Stop hook of a judge session
//	hivemill judge packet T-1234   print the judge packet of a run
//	hivemill merge T-1234          one merge attempt of a run in state merging (or print its decision with --dry-run);
//	                               the boss merges a held run on its own with --reason TEXT (BossMergeTask)
//	hivemill report [--json]       scoreboard
//	hivemill report flow [--days N] [--project P] [--json]   first-try merge rate and hours held by hold reason
//	hivemill spend polling [--since D] [--top N] [--json]   which tool calls the tiny-output (polling) requests of ended runs make
//	hivemill eval T-1234 [--judge-only|--review-only]  eval run on a prepared branch with a draft PR: measures gate, review and judge, never merges
//	hivemill task lint T-1234|--all  spec gate: every criterion names its proof, none runs a whole Go module, at most spec_max_criteria criteria and spec_max_files FILES: paths, manual: ones not outnumbering the rest (--all: todo and draft tasks)
//	hivemill task add|list|show|update|cancel   file and change tasks (add and update refuse criteria that fail the spec gate; --draft)
//	hivemill upstream add|status      file and follow a factory task on the factory runner over ssh (config upstream, upstream_goal)
//	hivemill upstream serve           the command= of an upstream ssh key: runs only what upstream add|status sends
//	hivemill goal new|list|show|close|approve          goals
//	hivemill project add ID --repo OWNER/NAME --path DIR [--gate CMD]... | project list | project gate ID --gate CMD... | project checks ID --check CMD...|--clear | project profile ID [--sensitive GLOB]...
//	hivemill update [--check]      build the newest CI-green main commit and install it, keeping the previous build (owner, planner)
//	hivemill update --rollback [REASON]   put the previous build back, mark the replaced commit bad and alert the owner
//	hivemill init [--home DIR]     make a standalone factory home (DB tables, state dirs, ci/scrub_allowlist.txt); idempotent
//	hivemill launchd daemon|digest|health|obs   print one of this home's LaunchAgents
//	hivemill machine add NAME --mode clone [--coordinator NAME] [--binary PATH]   set up a session machine without a shared home
//	hivemill config [KEY [VALUE]]  runner settings (table hm_config) and the factory keys noreply_email, scrub_terms_file, ...
//	hivemill pr create --title T --body - | pr body --body - | pr ready a task session opens the PR of its own task (repo and branch from the DB)
//	hivemill guard --home DIR --role ROLE   the worker guard hook of a standalone home's sessions (exit 2 blocks)
//	hivemill guard export          write run/guard-export.json now (the daemon writes it every minute)
//	hivemill check public-text --home DIR REMOTE URL   the pre-push hook of a task clone (ci-pre-push-public-text in hivemill)
//	hivemill affected --base REF [--run] [--quick]     ci/affected.py in Go
//	hivemill proofs touched --base REF [--root DIR]    test the JS packages changed since REF (a project's gate proof)
//	    [--ios-dir DIR --xcode-workspace PATH|--xcode-project PATH --xcode-scheme NAME]   and xcodebuild on an iOS change
//	hivemill daemon [--take-over]  the pass loop in-process (systemd Type=notify, launchd KeepAlive)
//	hivemill standby check --from HOST[:DIR]  restore the primary's newest snapshot into a temp home and read it
//	hivemill health [--alert]      exit 0 when the last good pass is recent and obs answers; --alert raises the rate-limited alerts
//	hivemill drain [--status|--project ID] | resume [--project ID]   no new dispatch while active runs finish / lift it
//	hivemill release promote       make the running edge binary the stable one, after 24 h clean
//	hivemill backup | restore <snapshot> [--dry-run]   VACUUM INTO snapshots with retention, checked restore
//	hivemill clean [--dry-run]     free disk on every machine: ended worktrees (sooner under disk pressure), Go caches, tmp, DerivedData, Maestro, transcripts
//	hivemill planner start|stop|status|wake [REASON]   the planner session (keeps ready queues full; woken by the daemon)
//	hivemill planner done ID [ID...] [--note TEXT]     close planner work rows (planner status lists the open ones)
//	hivemill ask add|list|answer|withdraw              the owner queue (a boss records an owner decision with --owner-words)
//	hivemill boss start|stop|status                    the owner's boss chat session (on by default; the daemon reopens it and wakes it only with a note on new asks)
//	hivemill brief [--since-cursor]                     the factory at a glance: asks, held and failed runs, drain, usage, queue
//	hivemill herdr names                                space and tab names the Herdr app should show, as JSON
//	hivemill digest [--date D] [--json] [--send]        the morning digest of one day (default yesterday)
//	hivemill obs [--listen HOST] [--port N] [--json] | obs pull --from HOST:PATH | obs sources   read-only page, multi-machine roll-up
//	hivemill obs --hub [--peers URL,URL] [--listen HOST] [--port N]   only the All factories page, over other factories' obs
//	hivemill otel export [--since D] [--endpoint URL] [--pulled] [--dry-run]       tasks as OpenTelemetry traces
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"factory/go/internal/hm"
	"factory/go/internal/inbox"
)

var taskRe = regexp.MustCompile(`^(?i)T-\d+$`)

func main() {
	if code, done := preMain(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); done { // a worker forwards (forward.go)
		os.Exit(code)
	}
	os.Exit(Main(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// Main is the whole CLI; it returns the exit code.
func Main(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	if len(args) > 0 && args[0] == "--version" {
		return cmdVersion(args[1:], stdout, stderr)
	}
	if err := evaluatorHomeCheck(args); err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 3
	}
	if len(args) > 0 && args[0] == "worker-credential" {
		return cmdWorkerCredential(args[1:], stdin, stdout, stderr)
	}
	if len(args) >= 2 && args[0] == "gate" && args[1] == "exec" {
		return cmdBoundedProof(args[2:], stdout, stderr)
	}
	usage := "usage: hivemill --version | run [T-1234|status [T-1234|--peers [--json]]|handoff T-1234|stop T-1234|repair T-1234 [--dry-run]] | gate hook|T-1234|retry T-1234 | judge hook|packet T-1234 | merge T-1234 [--dry-run] | " +
		"redmain fix OWNER/NAME T-id | mainci recheck PROJECT --reason TEXT [--again] | lesson list|show|add|edit|verify|reopen|link|apply | report [--json] | report flow [--days N] [--project P] [--json] | branches audit [--project ID] [--json] | branches prune [--project ID] [--apply] [--remote|--local|--all] [--json] | spend polling [--since D] [--top N] [--json] | eval T-1234 [--judge-only|--review-only] | task lint|add|list|show|update|cancel|budget | upstream add|status|serve | goal new|list|show|tokens|edit|close|status|approve | " +
		"project add|list|gate|checks | machine add NAME --mode clone | config [KEY [VALUE]] | daemon [--take-over] | standby check --from HOST[:DIR] | health [--alert] | drain [--status|--project ID] | resume [--project ID] | release promote | run --project ID [--no-start] | " +
		"update [--check|--rollback [REASON]] | clean [--dry-run] | backup | restore <snapshot> [--dry-run] | init [--home DIR] | launchd daemon|digest|health|obs | planner start|stop|status|wake|done ID... [--note TEXT] | " +
		"herdr names | inbox [--all|--peek|--full|--show M123|--limit N] | ask add|list|answer|withdraw | boss start|stop|status | brief [--since-cursor] | digest [--date YYYY-MM-DD] [--json] [--send] | pr create|body|ready | " +
		"guard --home DIR --role ROLE | guard export | check public-text --home DIR REMOTE URL | affected --base REF | " +
		"proofs touched --base REF [--root DIR] [--ios-dir DIR --xcode-workspace PATH|--xcode-project PATH --xcode-scheme NAME] | " +
		"obs --preview | obs [--listen HOST] [--port N] [--json] | obs --hub [--peers URL,URL] | obs pull --from HOST:PATH [--as NAME] | obs sources | " +
		"otel export [--since D] [--endpoint URL] [--pulled] [--dry-run] | " +
		"waste [--since 24h] [--json] [--alert]"
	if len(args) > 0 && args[0] == "guard" && !isGuardExport(args) { // a hook: its arguments and stdin are the guard's, never a help request
		return cmdGuard(args[1:], stdin, stdout, stderr)
	}
	help := len(args) == 0
	for _, a := range args {
		help = help || a == "-h" || a == "--help" // every subcommand: never read -h/--help as a task, key or path
	}
	if help {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if a := os.Getenv("FACTORY_AGENT"); (args[0] == "init" || args[0] == "launchd" || args[0] == "machine") && a != "" && a != "owner" {
		fmt.Fprintf(stderr, "hivemill: %s is for the owner, not %s\n", args[0], a)
		return 3
	}
	if args[0] == "planner" && len(args) > 1 && args[1] == "hook" {
		return cmdPlannerHook(stdin, stderr) // fails closed, needs no DB
	}
	if args[0] == "boss" && len(args) > 1 && args[1] == "guard" {
		return cmdBossGuard(stdin, stderr) // fails closed, needs no DB
	}
	switch args[0] {
	case "upstream":
		if len(args) > 1 && args[1] == "serve" { // opens the DB only for a command it accepts
			return cmdUpstreamServe(args[2:], stdin, stdout, stderr)
		}
	case "inbox":
		return inbox.Run(context.Background(), hm.LoadEnv().Home, os.Getenv, args[1:], stdout, stderr)
	case "init": // before the DB exists
		return cmdInit(args[1:], stdout, stderr)
	case "launchd":
		return cmdLaunchd(args[1:], stdout, stderr)
	case "check": // the pre-push hook of a session's clone: no runner, any actor
		return cmdCheck(args[1:], stdin, stdout, stderr)
	case "affected": // the gate and the sessions: no runner, any actor
		return cmdAffected(args[1:], stdout, stderr)
	case "proofs": // a project's gate command: no runner, any actor
		return cmdProofs(args[1:], stdout, stderr)
	case "console": // sign-in for the obs console (console_cmd.go), owner only
		return cmdConsole(args[1:], stdout, stderr)
	case "obs": // a hub over the peers named on the command line: read-only, no runner, so no factory is needed here
		for _, a := range args[1:] {
			if a == "--preview" {
				return cmdObsPreview(args[1:], stdout, stderr)
			}
		}
		if hubWithoutRunner(args[1:]) {
			return cmdObsHub(args[1:], nil, stdout, stderr)
		}
	}
	env := hm.LoadEnv()
	if len(args) >= 2 && args[0] == "run" && args[1] == "repair" {
		if info, err := os.Stat(env.DBPath()); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			fmt.Fprintln(stderr, "hivemill: run repair requires an existing database; check FACTORY_HOME")
			return 3
		}
	}
	hook := len(args) >= 2 && (args[1] == "hook" || args[1] == "hook-session")
	if hook {
		// a hook never loops the session: any failure is logged and the stop is allowed
		defer func() {
			if p := recover(); p != nil {
				hookLog(env, fmt.Sprintf("panic: %v", p))
				code = 0
			}
		}()
	}
	r, err := hm.NewRunner(env, stdout)
	if err != nil {
		if hook {
			hookLog(env, err.Error())
			return 0
		}
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	defer r.Store.Close()
	// --owner-words is checked once, here: only a boss passes it, and it must quote the owner (ownerWordsGate)
	words, args, err := takeOwnerWords(args)
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 2
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	// --reason of a boss decision (merge, config, task budget, gate retry), taken like --owner-words (takeBossReason)
	if args, err = takeBossReason(r, args); err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 2
	}
	arg := func(i int) string {
		if len(args) > i {
			return args[i]
		}
		return ""
	}
	if !hook && env.Actor != "" && env.Actor != "owner" {
		role := r.Store.AgentRole(env.Actor)
		// a session may read tasks, never change one: the gate re-runs the proofs stored in the task row
		readTask := (args[0] == "task" && (arg(1) == "lint" || arg(1) == "list" || arg(1) == "show")) || (args[0] == "lesson" && (arg(1) == "list" || arg(1) == "show"))
		ownPR := args[0] == "pr" && (role == "task" || role == "coder") // the PR of the session's own task only
		taskRole := role == "task" || role == "coder"
		taskReport := taskRole && taskReadOnly(args) // T-2307: the forms the worker guard admits
		if role == "planner" {
			if !plannerMay(args) {
				fmt.Fprintf(stderr, "hivemill: the planner may run goal, task, run status|handoff, report, health, upstream add|status, ask add|list|answer|withdraw, config, drain and branches audit, not %s\n", args[0])
				return 3
			}
		} else if role != "director" && role != "boss" && !(readTask || (args[0] == "lesson" && role == "lead" && (arg(1) == "add" || arg(1) == "edit" || arg(1) == "reopen" || arg(1) == "link" || arg(1) == "apply")) || ownPR || taskReport || args[0] == "report" || args[0] == "health" || (args[0] == "branches" && (arg(1) == "audit" || arg(1) == "prune") && !taskRole)) {
			fmt.Fprintf(stderr, "hivemill: %s is for the owner or the director, not %s\n", args[0], env.Actor)
			return 3
		}
	}
	var announce func()
	if !hook {
		var code int
		if code, announce = ownerWordsGate(r, env.Actor, args, words, stderr); code != 0 {
			return code
		}
	}
	if bin := stableStep(r, args, env.Actor); bin != "" {
		passed := args
		if r.OwnerWords != "" { // takeOwnerWords removed the quote; the stable binary checks it again
			passed = append(slices.Clone(args), "--owner-words="+r.OwnerWords)
		}
		if r.BossReason != "" { // and takeBossReason the boss's reason
			passed = append(slices.Clone(passed), "--reason="+r.BossReason)
		}
		if code, started := runStable(bin, env.Home, passed, stdin, stdout, stderr); started {
			if hook && code != 0 { // a hook blocks by its output; a crash (a Go panic exits 2) must not block the session
				hookLog(env, fmt.Sprintf("stable binary: exit %d", code))
				return 0
			}
			return code
		}
	}
	if announce != nil { // here and not before: a delegated call announces itself once
		announce()
	}
	switch args[0] {
	case "release-run": // the detached job of a release task (hm.startRelease)
		if !taskRe.MatchString(arg(1)) {
			fmt.Fprintln(stderr, "usage: hivemill release-run T-1234")
			return 2
		}
		if os.Getenv("FACTORY_HOME") != "" {
			syscall.CloseOnExec(3) // the job's lock (hm detach): release_cmd and what it leaves behind do not hold it
		}
		err = r.RunRelease(strings.ToUpper(arg(1)))
	case "redmain":
		if len(args) != 4 || arg(1) != "fix" || !taskRe.MatchString(arg(3)) {
			fmt.Fprintln(stderr, "usage: hivemill redmain fix OWNER/NAME T-id")
			return 2
		}
		err = r.NameRedMainFix(arg(2), strings.ToUpper(arg(3)))
		if err == nil {
			fmt.Fprintf(stdout, "%s: fix task %s may merge during the red-main freeze\n", strings.ToLower(arg(2)), strings.ToUpper(arg(3)))
		}
	case "mainci":
		if len(args) < 5 || arg(1) != "recheck" || arg(3) != "--reason" || (len(args) == 6 && arg(5) != "--again") || len(args) > 6 {
			fmt.Fprintln(stderr, "usage: hivemill mainci recheck PROJECT --reason TEXT [--again]")
			return 2
		}
		var head string
		head, err = r.MainCIRecheck(arg(2), arg(4), len(args) == 6)
		if err == nil {
			fmt.Fprintf(stdout, "%s: main CI queued again at %.12s\n", arg(2), head)
		}
	case "lesson":
		return cmdLesson(r, args[1:], stdin, stdout, stderr)
	case "run":
		switch a := arg(1); {
		case a == "repair":
			if !taskRe.MatchString(arg(2)) || !(len(args) == 3 || (len(args) == 4 && arg(3) == "--dry-run")) {
				fmt.Fprintln(stderr, "usage: hivemill run repair T-id [--dry-run]")
				return 2
			}
			var result *hm.RunRepair
			result, err = r.RepairRun(strings.ToUpper(arg(2)), len(args) == 4)
			if err == nil {
				fmt.Fprintln(stdout, result.String())
			}
		case a == "":
			err = r.Pass(true)
		case a == "--project" && (len(args) == 3 || (len(args) == 4 && arg(3) == "--no-start")):
			// The daemon may stop while this pass still runs: it finishes its steps. Notify, not Ignore: an ignored
			// signal would be inherited by every git, gh and gate command. The pass ends itself at the limit, so a hung
			// one that no daemon watches releases its lock.
			signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
			defer time.AfterFunc(r.StablePassLimit(arg(2)), func() { os.Exit(1) }).Stop()
			if err = r.PassProject(arg(2), len(args) == 3); errors.Is(err, hm.ErrPassSkipped) {
				return hm.ExitPassSkipped
			}
		case a == "hook-session":
			err = r.SessionHook(stdin)
		case a == "status" && arg(2) == "--peers":
			return cmdPeersStatus(r, args[3:], stdout, stderr)
		case a == "status" && arg(2) == "":
			err = r.Status()
		case a == "status" && len(args) == 3 && taskRe.MatchString(arg(2)):
			return runStatus(r, strings.ToUpper(arg(2)), stdout, stderr)
		case a == "handoff" && taskRe.MatchString(arg(2)):
			err = r.Handoff(strings.ToUpper(arg(2)))
		case a == "stop" && taskRe.MatchString(arg(2)):
			err = r.Stop(strings.ToUpper(arg(2)))
		case taskRe.MatchString(a):
			id := strings.ToUpper(a)
			if run, _ := r.Store.Run(id); run != nil && hm.Active(run.State) {
				list, ok := hm.Terminals(r.Tools)
				var st string
				st, err = r.Advance(id, list, ok)
				fmt.Fprintf(stdout, "%s: %s\n", id, st)
			} else {
				err = r.Start(id)
			}
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
	case "gate":
		switch a := arg(1); {
		case a == "retry" && len(args) == 3 && taskRe.MatchString(arg(2)):
			err = r.RetryGate(strings.ToUpper(arg(2)))
		case a == "hook":
			err = r.GateHook(stdin, stdout)
		case taskRe.MatchString(a):
			run, e := r.Store.Run(strings.ToUpper(a))
			if e != nil || run == nil {
				fmt.Fprintf(stderr, "hivemill: no run for %s\n", a)
				return 2
			}
			rec := r.Gate(run)
			b, _ := json.MarshalIndent(rec, "", " ")
			fmt.Fprintf(stdout, "%s\n", b)
			if len(rec.Problems) > 0 {
				return 1
			}
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
	case "judge":
		switch arg(1) {
		case "hook":
			err = r.JudgeHook(stdin, stdout)
		case "packet":
			run, e := r.Store.Run(strings.ToUpper(arg(2)))
			if e != nil || run == nil {
				fmt.Fprintf(stderr, "hivemill: no run for %s\n", arg(2))
				return 2
			}
			var p string
			p, err = r.Packet(run)
			fmt.Fprint(stdout, p)
		default:
			fmt.Fprintln(stderr, usage)
			return 2
		}
	case "merge":
		run, e := r.Store.Run(strings.ToUpper(arg(1)))
		if e != nil || run == nil {
			fmt.Fprintf(stderr, "hivemill: no run for %s\n", arg(1))
			return 2
		}
		if arg(2) == "--dry-run" {
			in, d, e := r.MergeDecision(run)
			if e != nil {
				fmt.Fprintln(stderr, "hivemill:", e)
				return 1
			}
			b, _ := json.MarshalIndent(map[string]any{"input": in, "decision": d}, "", " ")
			fmt.Fprintf(stdout, "%s\n", b)
			return 0
		}
		merge := r.MergeTask
		if r.OwnerWords != "" { // the boss on the owner's words: a held run too
			merge = r.OwnerMergeTask
		} else if r.BossReason != "" && run.State != hm.Merging && r.Store.AgentRole(env.Actor) == hm.BossName { // the boss's own decision (ownerWordsGate)
			merge = func(task string) (*hm.Run, error) { return r.BossMergeTask(task, r.BossReason) }
		} else if run.State != hm.Merging {
			fmt.Fprintf(stderr, "hivemill: %s is %s, not merging\n", run.Task, run.State)
			return 2
		}
		var merged *hm.Run
		if merged, err = merge(run.Task); merged != nil {
			fmt.Fprintf(stdout, "%s: %s %s\n", merged.Task, merged.State, merged.MergeHold)
		}
	case "eval":
		if !taskRe.MatchString(arg(1)) || (arg(2) != "" && arg(2) != "--judge-only" && arg(2) != "--review-only") {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		mode := hm.EvalFull
		switch arg(2) {
		case "--judge-only":
			mode = hm.EvalJudgeOnly
		case "--review-only":
			mode = hm.EvalReview
		}
		err = r.EvalStart(strings.ToUpper(arg(1)), mode)
	case "daemon":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--take-over") {
			fmt.Fprintln(stderr, "usage: hivemill daemon [--take-over]")
			return 2
		}
		r.TakeOver = len(args) == 2
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		err = r.Daemon(ctx)
	case "standby":
		if len(args) != 4 || args[1] != "check" || args[2] != "--from" {
			fmt.Fprintln(stderr, "usage: hivemill standby check --from HOST[:DIR]")
			return 2
		}
		var bin, msg string
		if bin, err = os.Executable(); err == nil {
			msg, err = r.StandbyCheck(args[3], bin, time.Now())
		}
		if err == nil {
			r.StandbyPassed(args[3], time.Now())
			fmt.Fprintln(stdout, msg)
		}
	case "health":
		now := time.Now()
		ok, age := r.Health(now)
		fmt.Fprintf(stdout, "last good pass %s ago; drain %v\n", age.Round(time.Second), r.Draining())
		for _, l := range r.CIQueue(time.Now()) {
			fmt.Fprintln(stdout, l)
		}
		if b := r.BossHealth(); b != "" {
			fmt.Fprintln(stdout, b)
		}
		for _, u := range r.TmpUses() {
			fmt.Fprintln(stdout, u)
		}
		for _, l := range r.HealthBuildLines(now) { // the same now: the build check below reuses these reads
			fmt.Fprintln(stdout, l)
		}
		// starvation and owner-queue checks: reported (and with --alert raised) whether or not the dead-man check passes
		checks := r.OwnerChecks(now)
		for _, c := range checks {
			fmt.Fprintf(stdout, "%s: %s\n", c.Kind, c.Text)
		}
		if arg(1) == "--alert" && (env.Actor == "" || env.Actor == "owner") {
			// a new build that did not come back healthy rolls back here too, even when no daemon starts
			if rolled, e := r.UpdateHealth(hm.SelfUpdateOpts{Out: stdout}, time.Now(), false); e != nil {
				fmt.Fprintln(stderr, "hivemill: update health:", e)
			} else if rolled {
				fmt.Fprintln(stdout, "update rolled back: restart the hivemill service")
			}
			if sent, e := r.RaiseOwnerAlerts(time.Now(), checks); e != nil {
				fmt.Fprintln(stderr, "hivemill: owner alert:", e)
			} else if len(sent) > 0 {
				fmt.Fprintf(stdout, "owner alert: %s\n", strings.Join(sent, ", "))
			}
		}
		if arg(1) == "--alert" && (env.Actor == "" || env.Actor == "owner") {
			if sent, e := r.RaiseHandbackAlerts(time.Now()); e != nil {
				fmt.Fprintln(stderr, "hivemill: hand-back alert:", e)
			} else if len(sent) > 0 {
				fmt.Fprintf(stdout, "hand-back alert: %s\n", strings.Join(sent, ", "))
			}
		}
		down := r.ObsDown()
		if down != "" {
			fmt.Fprintf(stdout, "problem: %s\n", down)
		}
		if arg(1) == "--alert" && (env.Actor == "" || env.Actor == "owner") {
			if sent, e := r.ObsAlert(time.Now(), down); e != nil {
				fmt.Fprintln(stderr, "hivemill: obs alert:", e)
			} else if sent {
				fmt.Fprintln(stdout, "obs alert sent")
			}
		}
		if down != "" && ok {
			return 1
		}
		if !ok {
			if arg(1) == "--alert" {
				if sent, e := r.HealthAlert(time.Now(), age); e != nil {
					fmt.Fprintln(stderr, "hivemill: alert:", e)
				} else if sent {
					fmt.Fprintln(stdout, "alert sent")
				}
			}
			return 1
		}
	case "drain":
		switch {
		case len(args) == 1:
			err = r.SetDrain(true)
		case len(args) == 2 && arg(1) == "--status":
		case len(args) == 3 && arg(1) == "--project":
			err = r.SetProjectDrain(arg(2), true)
		default:
			fmt.Fprintln(stderr, "usage: hivemill drain [--status | --project ID]")
			return 2
		}
		if err == nil {
			fmt.Fprintf(stdout, "drain %v\n", r.Draining())
			if ps := r.DrainedProjects(); len(ps) > 0 {
				fmt.Fprintf(stdout, "drained projects: %s\n", strings.Join(ps, ", "))
			}
			err = r.Status()
		}
	case "resume":
		switch {
		case len(args) == 1:
			if err = r.SetDrain(false); err == nil {
				fmt.Fprintln(stdout, "drain off: new runs may start")
				if ps := r.DrainedProjects(); len(ps) > 0 {
					fmt.Fprintf(stdout, "still drained: %s (`hivemill resume --project ID`)\n", strings.Join(ps, ", "))
				}
			}
		case len(args) == 3 && arg(1) == "--project":
			if err = r.SetProjectDrain(arg(2), false); err == nil {
				fmt.Fprintf(stdout, "project %s: drain off\n", arg(2))
			}
		default:
			fmt.Fprintln(stderr, "usage: hivemill resume [--project ID]")
			return 2
		}
	case "release":
		if len(args) != 2 || arg(1) != "promote" {
			fmt.Fprintln(stderr, "usage: hivemill release promote")
			return 2
		}
		var p string
		if p, err = r.Promote(time.Now()); err == nil {
			fmt.Fprintf(stdout, "stable: %s\n", p)
		}
	case "clean":
		if len(args) > 2 || (len(args) == 2 && args[1] != "--dry-run") {
			fmt.Fprintln(stderr, "usage: hivemill clean [--dry-run]")
			return 2
		}
		var rep *hm.CleanReport
		if rep, err = r.Clean(context.Background(), arg(1) == "--dry-run", time.Now()); rep != nil {
			rep.Print(stdout)
			if err == nil && len(rep.Errors) > 0 {
				err = fmt.Errorf("clean: %d errors", len(rep.Errors))
			}
		}
	case "backup":
		var p string
		p, err = r.Backup(time.Now())
		if err == nil {
			fmt.Fprintf(stdout, "snapshot %s\n%s\n", p, r.ReplicationPlan())
		}
	case "restore":
		if arg(1) == "" {
			fmt.Fprintln(stderr, "usage: hivemill restore <snapshot> [--dry-run]")
			return 2
		}
		l := r.DaemonRunning()
		var msg string
		msg, err = hm.Restore(env, arg(1), arg(2) == "--dry-run", l)
		if err == nil {
			fmt.Fprintln(stdout, msg)
		}
	case "branches":
		return cmdBranches(r, args[1:], stdout, stderr)
	case "report":
		if arg(1) == "flow" {
			return cmdReportFlow(r, args[2:], stdout, stderr)
		}
		err = r.Report(arg(1) == "--json")
	case "task":
		return cmdTask(r, args[1:], stdin, stdout, stderr)
	case "herdr":
		return cmdHerdr(r, args[1:], stdout, stderr)
	case "upstream":
		return cmdUpstream(r, args[1:], stdin, stdout, stderr)
	case "planner":
		if arg(1) == "done" {
			return cmdPlannerDone(r, args[2:], stdout, stderr)
		}
		return cmdPlanner(r, args[1:], stdout, stderr)
	case "ask":
		return cmdAsk(r, args[1:], stdout, stderr)
	case "boss":
		if arg(1) == "hook" { // the boss's UserPromptSubmit hook: never blocks the owner's prompt
			err = r.BossHook(stdin, stdout, time.Now())
			break
		}
		return cmdBoss(r, args[1:], stdout, stderr)
	case "brief":
		return cmdBrief(r, args[1:], stdout, stderr)
	case "digest":
		return cmdDigest(r, args[1:], stdout, stderr)
	case "obs": // read-only page, JSON portfolio, pull other machines (docs/hivemill-observability.md)
		return cmdObs(r, args[1:], stdout, stderr)
	case "spend":
		return cmdSpend(r, args[1:], stdout, stderr)
	case "waste":
		return cmdWaste(r, args[1:], stdout, stderr)
	case "otel":
		return cmdOtel(r, args[1:], stdout, stderr)
	case "goal":
		return cmdGoal(r, args[1:], stdin, stdout, stderr)
	case "project":
		return cmdProject(r, args[1:], stdout, stderr)
	case "config":
		return cmdConfig(r, args[1:], stdout, stderr)
	case "machine":
		return cmdMachine(r, args[1:], stdout, stderr)
	case "update":
		if env.Actor != "" && env.Actor != "owner" && r.Store.AgentRole(env.Actor) != "planner" {
			fmt.Fprintf(stderr, "hivemill: update is for the owner or the planner, not %s\n", env.Actor)
			return 3
		}
		check := len(args) == 2 && args[1] == "--check"
		if len(args) >= 2 && args[1] == "--rollback" {
			reason := strings.TrimSpace(strings.Join(args[2:], " "))
			if reason == "" {
				reason = "rolled back by hand"
			}
			if err := r.Rollback(hm.SelfUpdateOpts{Reason: reason, Out: stdout}, time.Now()); err != nil {
				return fail(stderr, err)
			}
			return 0
		}
		if len(args) > 2 || (len(args) == 2 && !check) {
			fmt.Fprintln(stderr, "usage: hivemill update [--check | --rollback [REASON]]")
			return 2
		}
		if err := r.SelfUpdate(hm.SelfUpdateOpts{Check: check, Out: stdout}); err != nil {
			return fail(stderr, err)
		}
		return 0
	case "guard": // only `guard export` reaches here
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: hivemill guard export")
			return 2
		}
		err = r.WriteGuardExport(time.Now())
	case "pr":
		return cmdPR(r, args[1:], stdin, stdout, stderr)
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		if hook {
			hookLog(env, err.Error())
			return 0
		}
		fmt.Fprintln(stderr, "hivemill:", err)
		if errors.Is(err, hm.ErrRefused) {
			return 3
		}
		return 1
	}
	return 0
}

// isGuardExport: `guard export` is a runner command that opens the DB; every other `guard ...` is the hook.
func isGuardExport(args []string) bool {
	return len(args) > 1 && args[0] == "guard" && args[1] == "export"
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func hookLog(env hm.Env, msg string) {
	_ = os.MkdirAll(env.StateDir(), 0o700)
	f, err := os.OpenFile(env.StateDir()+"/hook-errors.log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s: %s\n", env.Actor, strings.Join(os.Args[1:], " "), msg)
}

// cmdPlannerDone is `hivemill planner done ID [ID...] [--note TEXT]`: it closes planner work rows; an unknown or closed id exits 1.
func cmdPlannerDone(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	var ids []int64
	note := ""
	for i := 0; i < len(args); i++ {
		if args[i] == "--note" {
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "hivemill: --note needs a text")
				return 2
			}
			note = args[i+1]
			i++
			continue
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(args[i], "#"), 10, 64)
		if err != nil {
			fmt.Fprintf(stderr, "hivemill: %q is not a planner work id\n", args[i])
			return 1
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		fmt.Fprintln(stderr, "usage: hivemill planner done ID [ID...] [--note TEXT]")
		return 2
	}
	if err := r.PlannerDone(ids, note); err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	fmt.Fprintf(stdout, "closed %d planner work row(s)\n", len(ids))
	return 0
}

// cmdUpstreamServe is `hivemill upstream serve`, the forced command of an upstream ssh key: it runs the hivemill call
// in SSH_ORIGINAL_COMMAND in this process, so no shell reads it, or refuses with one line.
func cmdUpstreamServe(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(stderr, "usage: hivemill upstream serve (reads SSH_ORIGINAL_COMMAND)")
		return 2
	}
	env := hm.LoadEnv()
	call, err := hm.UpstreamServeArgs(os.Getenv("SSH_ORIGINAL_COMMAND"), env.Home)
	if err != nil {
		return fail(stderr, err)
	}
	// what the script of the command would have exported: sshd's PATH is short
	os.Setenv("FACTORY_HOME", env.Home)
	os.Setenv("PATH", hm.UpstreamServePATH())
	return Main(call, stdin, stdout, stderr)
}
