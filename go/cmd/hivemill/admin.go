package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"factory/go/internal/hm"
)

// The standalone commands: `init` makes a factory home without the old CLI, `project`, `goal` and `task` file and
// change the rows the runner reads, `launchd` renders the LaunchAgents.

var (
	repoRe    = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	projIDRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	goalRe    = regexp.MustCompile(`^(?i)G-\d+$`)
	taskState = map[string]bool{"draft": true, "todo": true, "in_progress": true, "in_review": true, "blocked": true, "done": true,
		"cancelled": true}
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, " && ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// text is the value of --X, or the content of --X-file (`-` = stdin).
func text(val, file string, stdin io.Reader) (string, error) {
	if file == "" {
		return val, nil
	}
	if val != "" {
		return "", fmt.Errorf("give the text or the file, not both")
	}
	var b []byte
	var err error
	if file == "-" {
		b, err = io.ReadAll(stdin)
	} else {
		b, err = os.ReadFile(file)
	}
	return string(b), err
}

func absHome(h string) (string, error) {
	if h == "" {
		return hm.LoadEnv().Home, nil
	}
	if strings.HasPrefix(h, "~/") {
		uh, _ := os.UserHomeDir()
		h = filepath.Join(uh, h[2:])
	}
	return filepath.Abs(h)
}

// cmdInit is `hivemill init [--home DIR] [--noreply-email E] [--scrub-terms FILE] [--obs-listen ADDR] [--no-service]`. It
// needs no existing DB. Where this home has a daemon service, it also installs and starts the obs service next to it.
func cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := newFlags("init", stderr)
	home := fs.String("home", "", "factory home (default FACTORY_HOME, else ~/factory)")
	email := fs.String("noreply-email", "", "factory config noreply_email: the commit identity sessions use and the merge checks")
	terms := fs.String("scrub-terms", "", "factory config scrub_terms_file")
	obsListen := fs.String("obs-listen", "", "runner setting obs_listen: the IP address `hivemill obs` binds (default loopback)")
	noService := fs.Bool("no-service", false, "install, start and restart no service")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: hivemill init [--home DIR] [--noreply-email EMAIL] [--scrub-terms FILE] [--obs-listen ADDR] [--no-service]")
		return 2
	}
	h, err := absHome(*home)
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	if *obsListen != "" { // refuses a bad host and warns about a LAN one, as `hivemill obs` does
		if *obsListen, err = hm.ObsListen(*obsListen, "", stderr); err != nil {
			fmt.Fprintln(stderr, "hivemill:", err)
			return 2
		}
	}
	notes, err := hm.InitHome(h, hm.InitOptions{NoreplyEmail: *email, ScrubTermsFile: *terms, ObsListen: *obsListen})
	for _, n := range notes {
		fmt.Fprintln(stdout, n)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	for _, n := range hm.TrustNotes(hm.LoadEnv().UserHome, h) { // read-only: the owner accepts the prompt once
		fmt.Fprintln(stdout, n)
	}
	e := hm.LoadEnv()
	e.Home = h
	if !*noService {
		for _, n := range hm.InstallObsService(e, hm.LocalServiceHost(e.UserHome), *obsListen != "") {
			fmt.Fprintln(stdout, n)
		}
	}
	fmt.Fprintln(stdout, hm.BossInitNote)
	fmt.Fprintf(stdout, "factory home %s ready; use FACTORY_HOME=%s\n", h, h)
	return 0
}

// cmdLaunchd is `hivemill launchd daemon|digest|health|obs [--home DIR] [--path PATH] [--out FILE]`: the pass loop
// (KeepAlive), the morning digest, the dead-man check (`hivemill health --alert` every 5 minutes), or the dashboard.
func cmdLaunchd(args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill launchd daemon|digest|health|obs [--home DIR] [--path PATH] [--out FILE]"
	if len(args) == 0 || (args[0] != "daemon" && args[0] != "digest" && args[0] != "health" && args[0] != "obs") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := newFlags("launchd", stderr)
	home := fs.String("home", "", "factory home (default FACTORY_HOME, else ~/factory)")
	path := fs.String("path", "", "PATH of the daemon (default ~/.local/bin, Homebrew and the system dirs)")
	out := fs.String("out", "", "write the plist here instead of stdout")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	h, err := absHome(*home)
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	e := hm.LoadEnv()
	e.Home = h
	if *path == "" {
		*path = hm.DefaultLaunchdPath(e.UserHome)
	}
	p, err := hm.RenderPlist(e, args[0], hm.PlistInput{FactoryHome: h, Path: *path, LogDir: filepath.Join(h, "logs")})
	if err == nil && *out != "" {
		err = os.WriteFile(*out, []byte(p), 0o644)
	} else if err == nil {
		fmt.Fprint(stdout, p)
	}
	if err != nil {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 1
	}
	return 0
}

func sqliteOf(r *hm.Runner, stderr io.Writer) *hm.SQLite {
	s, ok := r.Store.(*hm.SQLite)
	if !ok {
		fmt.Fprintln(stderr, "hivemill: this command needs the SQLite store")
	}
	return s
}

// cmdProject is `hivemill project add ID --repo OWNER/NAME --path DIR [--gate CMD]... [--base BRANCH] | project list |
// project gate ID --gate CMD... [--no-check] | project checks ID --check CMD... | project profile ID ...`. The gate command is what the gate's tests check runs in the task clone (and what a test:
// proof can name); the profile holds the project's own tier settings.
func cmdProject(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill project add ID --repo OWNER/NAME --path DIR [--gate CMD]... [--base BRANCH] [--name NAME] | project list | " +
		"project gate ID --gate CMD [--gate CMD]... [--no-check] | project checks ID --check CMD [--check CMD]... | project checks ID --clear | " +
		"project review ID --cmd CMD | project review ID --clear | " +
		"project profile ID [--sensitive GLOB]... [--tier-rules FILE] [--release-cmd CMD] [--clear]"
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	switch {
	case len(args) == 1 && args[0] == "list":
		ps, err := s.Projects()
		if err != nil {
			fmt.Fprintln(stderr, "hivemill:", err)
			return 1
		}
		for _, p := range ps {
			fmt.Fprintf(stdout, "%s %s %s base %s gate %q\n", p.ID, p.GHRepo, p.RepoPath, p.Base, p.GateCmd)
		}
		return 0
	case len(args) >= 1 && args[0] == "profile":
		return cmdProfile(r, args[1:], stdout, stderr)
	case len(args) >= 2 && args[0] == "gate":
		fs := newFlags("project gate", stderr)
		var gates multi
		fs.Var(&gates, "gate", "local gate command (repeat for more; they run in order, joined with &&)")
		noCheck := fs.Bool("no-check", false, "bypass: set the gate without the dry run on a fresh clone of the base branch (the owner's shell only)")
		if fs.Parse(args[2:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		// one blank part would leave a dangling && in the command
		cmd := gates.String()
		if slices.ContainsFunc(gates, func(g string) bool { return strings.TrimSpace(g) == "" }) {
			cmd = ""
		}
		if err := r.MaySetProjectGate(cmd); err != nil {
			return fail(stderr, err)
		}
		if *noCheck && noCheckRefused(r) {
			return fail(stderr, fmt.Errorf("%w: --no-check is the owner's bypass from a plain shell: an agent's gate command must pass its dry run", hm.ErrRefused))
		}
		if !*noCheck {
			ok, err := gateDryRun(r, s, args[1], cmd, stdout)
			if err != nil {
				return fail(stderr, err)
			}
			if !ok {
				return fail(stderr, fmt.Errorf("%w: the gate command failed its dry run on a fresh clone; the gate of %s is unchanged", hm.ErrRefused, args[1]))
			}
		}
		prGate, err := r.SetProjectGate(args[1], cmd)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "project %s: gate %q\n", args[1], cmd)
		if prGate {
			fmt.Fprintln(stdout, "note: this project sets pr_gate_cmd: PR heads still run that; the new gate runs on main")
		}
		return 0
	case len(args) >= 2 && args[0] == "checks":
		fs := newFlags("project checks", stderr)
		var checks multi
		fs.Var(&checks, "check", "required check command (repeat for more; each must pass on every head)")
		clearFlag := fs.Bool("clear", false, "remove the config's required checks (a committed .hivemill/required-checks then applies)")
		if fs.Parse(args[2:]) != nil || fs.NArg() > 0 || (len(checks) == 0) == !*clearFlag {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if err := r.SetProjectChecks(args[1], checks); err != nil {
			return fail(stderr, err)
		}
		if *clearFlag {
			fmt.Fprintf(stdout, "project %s: no required checks in the config\n", args[1])
		} else {
			fmt.Fprintf(stdout, "project %s: %d required checks: %q\n", args[1], len(checks), []string(checks))
		}
		return 0
	case len(args) >= 2 && args[0] == "review":
		fs := newFlags("project review", stderr)
		cmd := fs.String("cmd", "", "review command run after the gate and before the judge (exit 0 pass, 10 changes requested, other = infrastructure failure)")
		clearFlag := fs.Bool("clear", false, "remove the review stage")
		if fs.Parse(args[2:]) != nil || fs.NArg() > 0 || (strings.TrimSpace(*cmd) == "") == !*clearFlag {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if err := r.SetProjectReview(args[1], *cmd); err != nil {
			return fail(stderr, err)
		}
		if *clearFlag {
			fmt.Fprintf(stdout, "project %s: no review stage\n", args[1])
		} else {
			fmt.Fprintf(stdout, "project %s: review %q\n", args[1], *cmd)
		}
		return 0
	case len(args) >= 2 && args[0] == "add":
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	id := args[1]
	fs := newFlags("project add", stderr)
	repo := fs.String("repo", "", "GitHub repo OWNER/NAME")
	path := fs.String("path", "", "the project's checkout (its origin is the GitHub remote)")
	base := fs.String("base", "main", "base branch")
	name := fs.String("name", "", "display name (default the id)")
	var gates multi
	fs.Var(&gates, "gate", "local gate command (repeat for more; they run in order, joined with &&)")
	if fs.Parse(args[2:]) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch {
	case !projIDRe.MatchString(id):
		fmt.Fprintf(stderr, "hivemill: project id %q: use lower-case letters, digits, '.', '_' or '-'\n", id)
		return 2
	case !repoRe.MatchString(*repo):
		fmt.Fprintf(stderr, "hivemill: --repo %q: want OWNER/NAME\n", *repo)
		return 2
	case *path == "":
		fmt.Fprintln(stderr, "hivemill: --path is required")
		return 2
	}
	p, err := filepath.Abs(*path)
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(p); err == nil && !fi.IsDir() {
			err = fmt.Errorf("%s is not a directory", p)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "hivemill: --path:", err)
		return 2
	}
	if err := s.AddProject(hm.Project{ID: id, Name: *name, RepoPath: p, GHRepo: *repo, Base: *base, GateCmd: gates.String()}); err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "project %s: %s at %s (not in `hivemill config projects` until you add it there)\n", id, *repo, p)
	return 0
}

// cmdGoal is `hivemill goal new|list|show|tokens|edit|close|status|approve`.
func cmdGoal(r *hm.Runner, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := "usage: hivemill goal new --project ID --title TEXT [--intent TEXT] [--criteria TEXT|--criteria-file F] [--priority N] | " +
		"goal list [--status S] | goal tokens G-001 | goal show G-001 | goal edit G-001 --token-limit N | goal close G-001 [--cancel] [--force] | goal status G-001 active|blocked|done|cancelled | " +
		"goal approve G-001 --tasks T-1,T-2 --words 'OWNER WORDS' (the owner's standing approval of a T3 chain)"
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "new":
		fs := newFlags("goal new", stderr)
		project := fs.String("project", "", "project id")
		title := fs.String("title", "", "goal title")
		intent := fs.String("intent", "", "why")
		crit := fs.String("criteria", "", "success criteria (cmd: proofs run on main after its last task merges)")
		critFile := fs.String("criteria-file", "", "read the success criteria from a file (- = stdin)")
		prio := fs.Int("priority", 2, "goal priority (lower dispatches first)")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *project == "" || strings.TrimSpace(*title) == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		c, err := text(*crit, *critFile, stdin)
		if err != nil {
			return fail(stderr, err)
		}
		id, err := s.NewGoal(*project, strings.TrimSpace(*title), *intent, c, *prio)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s active in %s\n", id, *project)
	case "list":
		fs := newFlags("goal list", stderr)
		status := fs.String("status", "", "only goals in this state")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		gs, err := s.Goals(*status)
		if err != nil {
			return fail(stderr, err)
		}
		for _, g := range gs {
			fmt.Fprintf(stdout, "%s %-9s p%d %s %s\n", g.ID, g.Status, g.Priority, g.Project, g.Title)
		}
	case "edit":
		fs := newFlags("goal edit", stderr)
		limit := fs.Int64("token-limit", -1, "advisory token limit; zero clears it")
		if len(args) < 2 || !goalRe.MatchString(args[1]) || fs.Parse(args[2:]) != nil || fs.NArg() > 0 || *limit < 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id := strings.ToUpper(args[1])
		if err := r.SetGoalTokenLimit(id, *limit); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s token limit: %d tokens (0 = disabled; advisory)\n", id, *limit)
	case "tokens":
		if len(args) != 2 || !goalRe.MatchString(args[1]) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id := strings.ToUpper(args[1])
		org, err := s.GoalTokenOrg(id)
		if err != nil {
			return fail(stderr, err)
		}
		if org == "cursor" {
			fmt.Fprintln(stdout, id+" uses agent-hours, not a Claude token tally")
			return 0
		}
		snap, err := s.CachedGoalTokens()
		if err != nil {
			return fail(stderr, err)
		}
		cost, err := r.GoalSessionCost(id)
		if err != nil { // the cached token tally below still prints
			fmt.Fprintf(stderr, "%s cost: cannot sum the sessions: %v\n", id, err)
		}
		if cost.Priced > 0 {
			fmt.Fprintf(stdout, "%s cost: $%.2f from %d priced sessions (task, gate and judge; model prices, not an invoice)\n", id, cost.USD, cost.Priced)
			for _, tc := range cost.Tasks {
				fmt.Fprintf(stdout, "  %s: $%.2f (%d of %d sessions priced)\n", tc.Task, tc.USD, tc.Priced, tc.Total)
			}
		}
		t, ok := hm.GoalTokens{}, false
		if snap != nil {
			t, ok = snap.Goals[id]
		}
		if !ok {
			if cost.Priced == 0 {
				fmt.Fprintln(stdout, id+": no tally yet")
			}
			return 0
		}
		fmt.Fprintf(stdout, "%s tally: %d tokens (local transcripts; cached %s)\n  input: %d\n  output: %d\n  cache_write_5m: %d\n  cache_write_1h: %d\n  cache_read: %d (printed apart; excluded from tally)\n  model-priced estimate: $%.6f (%d unpriced requests)\nunattributed: %d tokens (not counted in any goal)\n", id, t.Tally(), snap.ComputedAt.Format(time.RFC3339), t.Input, t.Output, t.CacheWrite5m, t.CacheWrite1h, t.CacheRead, t.Cost, t.Unpriced, snap.Unattributed.Tally())

	case "show":
		if len(args) != 2 || !goalRe.MatchString(args[1]) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		g, err := s.Goal(strings.ToUpper(args[1]))
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s (project %s, priority %d)\n%s\n", g.ID, g.Status, g.Project, g.Priority, g.Title)
		limit, err := s.GoalTokenLimit(g.ID)
		if err != nil {
			return fail(stderr, err)
		}
		if limit > 0 {
			fmt.Fprintf(stdout, "token limit: %d tokens (advisory)\n", limit)
		}
		if g.Intent != "" {
			fmt.Fprintf(stdout, "\nIntent:\n%s\n", g.Intent)
		}
		if g.Criteria != "" {
			fmt.Fprintf(stdout, "\nSuccess criteria:\n%s\n", g.Criteria)
		}
		ts, err := s.Tasks(g.ID, "")
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "\nTasks (%d):\n", len(ts))
		for _, t := range ts {
			fmt.Fprintf(stdout, "  %s %-11s %s\n", t.ID, t.Status, t.Title)
		}
		sas, err := s.StandingApprovals(g.ID)
		if err != nil {
			return fail(stderr, err)
		}
		if len(sas) > 0 {
			fmt.Fprintf(stdout, "\nStanding approvals (%d):\n", len(sas))
			for _, sa := range sas {
				fmt.Fprintf(stdout, "  #%d %s by %s at %s: %q\n", sa.ID, strings.Join(sa.Tasks, ","), sa.By, sa.At, sa.OwnerWords)
			}
		}
	case "approve":
		fs := newFlags("goal approve", stderr)
		tasks := fs.String("tasks", "", "the exact task ids, comma separated")
		words := fs.String("words", "", "the owner's words verbatim")
		if len(args) < 2 || !goalRe.MatchString(args[1]) || fs.Parse(args[2:]) != nil || fs.NArg() > 0 || *tasks == "" || *words == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		sa, err := r.RecordStandingApproval(args[1], strings.Split(*tasks, ","), *words)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "standing approval #%d recorded for %s: %s (by %s)\n", sa.ID, sa.Goal, strings.Join(sa.Tasks, ","), sa.By)
	case "close":
		fs := newFlags("goal close", stderr)
		cancel := fs.Bool("cancel", false, "mark it cancelled instead of done")
		force := fs.Bool("force", false, "close it even with open tasks")
		if len(args) < 2 || !goalRe.MatchString(args[1]) || fs.Parse(args[2:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id := strings.ToUpper(args[1])
		n, _, err := s.GoalOpenTasks(id)
		if err != nil {
			return fail(stderr, err)
		}
		if _, err := s.Goal(id); err != nil {
			return fail(stderr, err)
		}
		if n > 0 && !*force {
			return fail(stderr, fmt.Errorf("%w: %s has %d open tasks (cancel them, or --force)", hm.ErrRefused, id, n))
		}
		st := "done"
		if *cancel {
			st = "cancelled"
		}
		if err := s.SetGoalStatus(id, st); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s\n", id, st)
	case "status":
		if len(args) != 3 || !goalRe.MatchString(args[1]) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id, st := strings.ToUpper(args[1]), strings.ToLower(args[2])
		switch st {
		case "active", "blocked", "done", "cancelled":
		default:
			fmt.Fprintf(stderr, "hivemill: unknown goal status %q (active, blocked, done, cancelled)\n", st)
			return 2
		}
		if _, err := s.Goal(id); err != nil {
			if strings.HasPrefix(err.Error(), "no goal ") {
				fmt.Fprintf(stderr, "hivemill: unknown goal %s\n", id)
				return 2
			}
			return fail(stderr, err)
		}
		if st == "done" || st == "cancelled" {
			n, _, err := s.GoalOpenTasks(id)
			if err != nil {
				return fail(stderr, err)
			}
			if n > 0 {
				return fail(stderr, fmt.Errorf("%w: %s has %d open tasks (cancel them, or use goal close --force)", hm.ErrRefused, id, n))
			}
		}
		if err := s.SetGoalStatus(id, st); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s\n", id, st)
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	return 0
}

const taskUsage = "usage: hivemill task lint|show|cancel T-1234 | task lint --all | task list [--goal G] [--status S] | task list --startable|--blocked | " +
	"task add --goal G --title TEXT (--spec TEXT|--spec-file F) (--acceptance TEXT|--acceptance-file F) [--priority N] [--depends T-1,G-002] [--refile-of T-1234 [--fresh-branch]] [--draft] | " +
	"task add --kind release --project P [--goal G] [--title TEXT] [--priority N] [--depends T-1,G-002] [--draft] | " +
	"task retry|requeue T-1234 [--note TEXT] | task review T-1234 --head SHA | task update T-1234 [--title] [--spec|--spec-file] [--acceptance|--acceptance-file] [--status S] [--priority N] [--depends T-1,G-002] | task update T-1234 --reserve REASON|--unreserve | task budget T-1234 USD --owner-words WORDS"

// parseUSD reads a dollar amount, with or without the "$".
func parseUSD(s string) (float64, error) { return strconv.ParseFloat(strings.TrimPrefix(s, "$"), 64) }

// runStatus prints one run, for `run status T-1234`.
func runStatus(r *hm.Runner, id string, stdout, stderr io.Writer) int {
	run, err := r.Store.Run(id)
	if err != nil {
		return fail(stderr, err)
	}
	if run == nil {
		printReservation(stdout, r, id)
		fmt.Fprintf(stderr, "hivemill: no run for %s\n", id)
		return 2
	}
	line := fmt.Sprintf("%s %s round %d blocks %d judge %d ci %d on %s %s", run.Task, run.State, run.Round, run.GateBlocksTotal,
		len(run.Verdicts), run.CIRounds, or(run.Machine, "local"), or(run.PRURL, "no PR"))
	// the listing's rule: a run held for the owner (or failed that way by an older binary) still shows its flow state
	held := run.State == hm.Held || (run.State == hm.Failed && strings.HasPrefix(run.FailReason, "merge blocked: ") && hm.OwnerMerges(run.FailReason))
	if run.Flow != nil && (hm.Active(run.State) || held) {
		line += " " + run.Flow.String()
	}
	fmt.Fprintln(stdout, line)
	if rv := run.Review; rv != nil && (run.State == hm.Gated || run.State == hm.Held || rv.State == "running") {
		if rv.State == "running" {
			fmt.Fprintf(stdout, "waiting on review since %s (head %.12s)\n", rv.Since, rv.Head)
		} else {
			fmt.Fprintf(stdout, "%s\n", rv)
		}
	}
	if run.MergeHold != "" && (run.State == hm.Gated || run.State == hm.Merging || run.State == hm.Held) {
		fmt.Fprintf(stdout, "hold: %s\n", oneLine(run.MergeHold, 600))
		for i, why := range hm.JudgeHoldReasons(run) { // whole, one per line: the hold line above may be cut
			fmt.Fprintf(stdout, "  reason %d: %s\n", i+1, oneLine(why, len(why)+1))
		}
	}
	printFail(stdout, run)
	printReservation(stdout, r, run.Task)
	fmt.Fprintln(stdout, r.TaskBudgetLine(run.Task))
	return 0
}

func printReservation(w io.Writer, r *hm.Runner, id string) {
	if why := r.ReservationReason(id); why != "" {
		fmt.Fprintln(w, why)
	}
}

// printFail prints why the run failed, when it recorded a reason.
func printFail(w io.Writer, run *hm.Run) {
	if run.FailReason != "" {
		fmt.Fprintf(w, "fail: %s\n", oneLine(run.FailReason, 600))
	}
}

// gateProblems bounds the whole summary, sharing space between the first six problems.
func gateProblems(problems []string) string {
	shown := problems
	suffix := ""
	if len(shown) > 6 {
		shown = shown[:6]
		suffix = fmt.Sprintf("; ... (%d more)", len(problems)-len(shown))
	}
	if len(shown) == 0 {
		return ""
	}
	budget := (600 - len(suffix) - 2*(len(shown)-1)) / len(shown)
	out := make([]string, len(shown))
	for i, p := range shown {
		out[i] = oneLine(p, budget-3)
	}
	return strings.Join(out, "; ") + suffix
}

// ansiSeq matches CSI sequences and OSC ones (hyperlinks, window titles).
var ansiSeq = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)

// oneLine folds a reason onto one line of at most n bytes, then "..." when cut. Reasons carry command output, so terminal
// escapes and other control characters are dropped.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(ansiSeq.ReplaceAllString(s, "")), " ")
	s = strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, s)
	if len(s) > n {
		return strings.ToValidUTF8(trunc(s, n), "") + "..."
	}
	return s
}

// lintReport prints the parsed criteria and the spec gate result; it returns the problems.
func lintReport(w io.Writer, cfg func(string) string, id, spec, acceptance, repo string) []string {
	for _, c := range hm.Criteria(acceptance) {
		p := c.Proof
		if c.RunnerOnly {
			p = "[runner] " + p
		}
		if p == "" {
			p = c.Text
		}
		if c.Expect != "" {
			p += " => " + c.Expect
		}
		fmt.Fprintf(w, "  %d. %s: %s\n", c.ID, or(c.Kind, "-"), trunc(p, 100))
	}
	probs := append(hm.FilingProblems(acceptance), hm.SizeProblems(spec, acceptance, cfg)...)
	probs = append(probs, hm.PinnedTextProblems(spec, acceptance, repo)...)
	probs = append(probs, hm.RunnableTestProblems(acceptance, repo)...)
	probs = append(probs, hm.ProofProgramProblems(acceptance, repo)...)
	probs = append(probs, hm.ModuleDirProblems(acceptance, repo)...)
	probs = append(probs, hm.LiteralDollarProblems(acceptance)...)
	if len(probs) > 0 {
		fmt.Fprintf(w, "%s: spec gate FAIL\n  - %s\n", id, strings.Join(probs, "\n  - "))
	} else {
		fmt.Fprintf(w, "%s: spec gate PASS (%d criteria)\n", id, len(hm.Criteria(acceptance)))
	}
	return probs
}

// askManual files the owner question about the task's manual criteria; the task is filed already, so a failure warns.
func askManual(r *hm.Runner, id string, stdout, stderr io.Writer) {
	q, created, err := r.AskManual(id)
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "hivemill: %s: cannot ask the owner about its manual criteria: %v\n", id, err)
	case created:
		fmt.Fprintf(stdout, "%s: asked the owner (#%d) to keep or rewrite its manual criteria\n", id, q)
	}
}

// lintAll lists the todo and draft tasks that fail the spec gate, one line per problem; exit 1 when there is one.
func lintAll(r *hm.Runner, stdout, stderr io.Writer) int {
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	checked, failed := 0, 0
	for _, status := range []string{"todo", "draft"} {
		ts, err := s.Tasks("", status)
		if err != nil {
			return fail(stderr, err)
		}
		for _, t := range ts {
			if t.Kind == hm.KindRelease { // no session, so no spec gate
				continue
			}
			checked++
			probs := append(hm.FilingProblems(t.Acceptance), hm.SizeProblems(t.Spec, t.Acceptance, s.Cfg)...)
			probs = append(probs, hm.PinnedTextProblems(t.Spec, t.Acceptance, t.RepoPath)...)
			probs = append(probs, hm.RunnableTestProblems(t.Acceptance, t.RepoPath)...)
			probs = append(probs, hm.ProofProgramProblems(t.Acceptance, t.RepoPath)...)
			probs = append(probs, hm.ModuleDirProblems(t.Acceptance, t.RepoPath)...)
			probs = append(probs, hm.LiteralDollarProblems(t.Acceptance)...)
			if len(probs) > 0 {
				failed++
			}
			for _, p := range probs {
				fmt.Fprintf(stdout, "%s %s: %s\n", t.ID, t.Status, p)
			}
		}
	}
	fmt.Fprintf(stdout, "%d of %d todo and draft tasks fail the spec gate\n", failed, checked)
	if failed > 0 {
		return 1
	}
	return 0
}

// goalRepo is the checkout of the goal's project ("" = unknown, so the spec gate reads no test files).
func goalRepo(s *hm.SQLite, goal string) string {
	g, err := s.Goal(goal)
	if err != nil {
		return ""
	}
	ps, err := s.Projects()
	if err != nil {
		return ""
	}
	for _, p := range ps {
		if p.ID == g.Project {
			return p.RepoPath
		}
	}
	return ""
}

// depsJSON is the stored form of --depends: task ids and ids of existing goals. own is the goal of the task itself and
// task its id ("" = not yet known). A dependency that waits on either through a goal is refused.
func depsJSON(s *hm.SQLite, v, own, task string) (string, error) {
	deps, err := hm.ParseDepends(s, v)
	if err != nil {
		return "", err
	}
	if err := depsCycle(s, deps, own, task); err != nil {
		return "", err
	}
	b, _ := json.Marshal(deps)
	return string(b), nil
}

// depsCycle refuses a depends list that waits on the task's own goal or on the task itself.
func depsCycle(s *hm.SQLite, deps []string, own, task string) error {
	for _, d := range deps {
		one, _ := json.Marshal([]string{d})
		if own != "" && waitsOn(s, string(one), own) {
			return fmt.Errorf("%w: --depends %s waits on %s, the task's own goal: it could never start", hm.ErrRefused, d, own)
		}
		if task != "" && waitsOn(s, string(one), task) {
			return fmt.Errorf("%w: --depends %s waits on %s itself: it could never start", hm.ErrRefused, d, task)
		}
	}
	return nil
}

// printGoalDeps prints one line per goal in a depends list, with the goal's status.
func printGoalDeps(w io.Writer, s hm.Store, depends string) {
	for _, l := range hm.GoalDepLines(s, depends) {
		fmt.Fprintln(w, l)
	}
}

// releaseGoal is the title of the goal a release task goes to when no --goal is named.
// addRelease files a release task of the project, in the named goal or in the project's active "Releases" goal.
func addRelease(s *hm.SQLite, project, goal, title, spec, status, deps string, prio int) (string, string, error) {
	if project == "" || !projectExists(s, project) {
		return "", "", fmt.Errorf("%w: --kind release needs --project, one of `hivemill project list`", hm.ErrRefused)
	}
	if cmd, err := s.ReleaseCmd(project); err != nil {
		return "", "", err
	} else if cmd == "" {
		return "", "", fmt.Errorf("%w: project %s has no release_cmd (`hivemill project profile %s --release-cmd CMD`)",
			hm.ErrRefused, project, project)
	}
	if title == "" {
		title = "release build of " + project
	}
	if goal == "" {
		gs, err := s.Goals("active")
		if err != nil {
			return "", "", err
		}
		for _, g := range gs {
			if g.Project == project && g.Title == "Releases" && g.Intent == "release builds" && waitsOn(s, deps, g.ID) {
				return "", "", fmt.Errorf("%w: --depends waits on %s, the goal this release task goes to: it could never start", hm.ErrRefused, g.ID)
			}
		}
		return s.AddReleaseBucketTask(project, title, spec, status, deps, prio)
	}
	if goal != "" {
		g, err := s.Goal(goal)
		if err != nil {
			return "", "", err
		}
		if g.Project != project {
			return "", "", fmt.Errorf("%w: goal %s is not of project %s", hm.ErrRefused, goal, project)
		}
	}

	id, err := s.AddReleaseTask(goal, title, spec, status, deps, prio)
	return id, goal, err
}

// cmdTask is `hivemill task lint|add|list|show|update|cancel|budget`.
func cmdTask(r *hm.Runner, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, taskUsage)
		return 2
	}
	idArg := func() (string, bool) {
		if len(args) < 2 || !taskRe.MatchString(args[1]) {
			return "", false
		}
		return strings.ToUpper(args[1]), true
	}
	switch args[0] {
	case "lint":
		if len(args) == 2 && args[1] == "--all" {
			return lintAll(r, stdout, stderr)
		}
		id, ok := idArg()
		if !ok || len(args) != 2 {
			fmt.Fprintln(stderr, "usage: hivemill task lint T-1234|--all")
			return 2
		}
		t, e := r.Store.Task(id)
		if e != nil {
			fmt.Fprintln(stderr, "hivemill:", e)
			return 2
		}
		if s, ok := r.Store.(*hm.SQLite); ok {
			printGoalDeps(stdout, s, t.DependsOn)
		}
		if t.Kind == hm.KindRelease {
			fmt.Fprintf(stdout, "%s: a release task has no spec gate\n", t.ID)
			return 0
		}
		if len(lintReport(stdout, r.Store.Cfg, t.ID, t.Spec, t.Acceptance, t.RepoPath)) > 0 {
			return 1
		}
		if m := hm.ManualCriteria(t.Acceptance); len(m) > 0 { // a warning: the owner is asked at filing, keep or rewrite
			fmt.Fprintf(stderr, "%s: warning: %d manual criteria no worker can prove (no T3 auto-merge; the owner checks them at merge):\n%s",
				t.ID, len(m), hm.ManualList(m))
		}
		return 0
	}
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	switch args[0] {
	case "add":
		fs := newFlags("task add", stderr)
		goal := fs.String("goal", "", "goal id")
		title := fs.String("title", "", "task title")
		spec := fs.String("spec", "", "what to build")
		specFile := fs.String("spec-file", "", "read the spec from a file (- = stdin)")
		acc := fs.String("acceptance", "", "numbered acceptance criteria, each naming its proof")
		accFile := fs.String("acceptance-file", "", "read the acceptance criteria from a file (- = stdin)")
		prio := fs.Int("priority", 1, "task priority (lower dispatches first)")
		depends := fs.String("depends", "", "comma-separated task and goal ids that must be done first")
		fresh := fs.Bool("fresh-branch", false, "with --refile-of: start on a fresh branch from the base; the old branch stays a read-only source")
		refileOf := fs.String("refile-of", "", "the cancelled or failed task this one files again: its dependents move to the new id")
		draft := fs.Bool("draft", false, "store it as status draft: never dispatched, criteria may still fail the spec gate")
		from := fs.String("upstream-from", "", "the runner filing this task")
		kind := fs.String("kind", "", "release: no coding session, the runner runs the project's release_cmd")
		project := fs.String("project", "", "the project of a release task")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		if *kind == hm.KindRelease {
			if *specFile != "" || *acc != "" || *accFile != "" || *refileOf != "" || (*goal != "" && !goalRe.MatchString(*goal)) {
				fmt.Fprintln(stderr, "hivemill: a release task takes no --spec-file, --acceptance or --refile-of")
				return 2
			}
			deps, err := depsJSON(s, *depends, strings.ToUpper(*goal), "")
			if err != nil {
				return fail(stderr, err)
			}
			status := "todo"
			if *draft {
				status = "draft"
			}
			id, g, err := addRelease(s, *project, strings.ToUpper(*goal), strings.TrimSpace(*title), *spec, status, deps, *prio)
			if err != nil {
				return fail(stderr, err)
			}
			fmt.Fprintf(stdout, "%s %s release task in %s\n", id, status, g)
			repoint(r, stderr)
			return 0
		}
		if *kind != "" || *project != "" || !goalRe.MatchString(*goal) || strings.TrimSpace(*title) == "" {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		if *specFile == "-" && *accFile == "-" {
			return fail(stderr, fmt.Errorf("only one of --spec-file and --acceptance-file can be stdin"))
		}
		sp, err := text(*spec, *specFile, stdin)
		if err != nil {
			return fail(stderr, err)
		}
		a, err := text(*acc, *accFile, stdin)
		if err != nil {
			return fail(stderr, err)
		}
		deps, err := depsJSON(s, *depends, strings.ToUpper(*goal), "")
		if err != nil {
			return fail(stderr, err)
		}
		status := "todo"
		if *draft {
			status = "draft"
		} else if strings.TrimSpace(sp) == "" {
			return fail(stderr, fmt.Errorf("%w: a task needs a spec (or --draft)", hm.ErrRefused))
		}
		var lint strings.Builder
		if probs := lintReport(&lint, r.Store.Cfg, "new task", sp, a, goalRepo(s, strings.ToUpper(*goal))); len(probs) > 0 && !*draft {
			fmt.Fprint(stderr, lint.String())
			return fail(stderr, fmt.Errorf("%w: the criteria fail the spec gate; fix them, or file it with --draft", hm.ErrRefused))
		}
		if !*draft {
			if probs := proofDryRun(r, s, projectOfGoal(s, strings.ToUpper(*goal)), sp, a, stderr); len(probs) > 0 {
				fmt.Fprintf(stderr, "new task: proof dry run on the base commit FAIL\n  - %s\n", strings.Join(probs, "\n  - "))
				return fail(stderr, fmt.Errorf("%w: a proof cannot run on the base commit; fix it, or file it with --draft", hm.ErrRefused))
			}
		}
		if *from != "" { // the filer cannot see this goal: a task in a goal that is not active would never start
			g, err := s.Goal(strings.ToUpper(*goal))
			if err != nil {
				return fail(stderr, fmt.Errorf("%w: %v", hm.ErrRefused, err))
			}
			if g.Status != "active" {
				return fail(stderr, fmt.Errorf("%w: goal %s is %s, not active: update upstream_goal on the filing runner", hm.ErrRefused, strings.ToUpper(*goal), g.Status))
			}
		}
		of := strings.ToUpper(strings.TrimSpace(*refileOf))
		if of != "" {
			if !taskRe.MatchString(of) {
				return fail(stderr, fmt.Errorf("--refile-of: %q is not a task id", of))
			}
			old, err := s.Task(of)
			if err != nil {
				return fail(stderr, fmt.Errorf("--refile-of: %w", err))
			}
			if r.MayHavePR(old) {
				if err := r.RefuseMergedPR(old); err != nil {
					return fail(stderr, err)
				}
			}
			if g, err := s.Goal(strings.ToUpper(*goal)); err == nil && g.Project != old.Project {
				return fail(stderr, fmt.Errorf("%w: --refile-of %s is a task of another project", hm.ErrRefused, of))
			}
			if old.Status == "done" {
				return fail(stderr, fmt.Errorf("%w: --refile-of %s is done; a re-file replaces a cancelled or failed task", hm.ErrRefused, of))
			}
			if r.MayHavePR(old) {
				if pr := r.TaskPR(old); pr != "" {
					return fail(stderr, fmt.Errorf("%w: %s has an open PR (%s): iterate on it, never file it again. Fix the spec with "+
						"`hivemill task update %s --spec-file F`, then `hivemill task retry %s --note TEXT`. Only a real split "+
						"cancels %s first (that closes its PR)", hm.ErrRefused, of, pr, of, of, of))
				}
			}
			if waitsOn(s, deps, of) {
				return fail(stderr, fmt.Errorf("%w: --depends leads to %s, which this task files again: it could never start", hm.ErrRefused, of))
			}
		}
		if *fresh && of == "" {
			return fail(stderr, fmt.Errorf("--fresh-branch needs --refile-of"))
		}
		var id string
		if *fresh {
			id, err = s.AddRefileTask(strings.ToUpper(*goal), strings.TrimSpace(*title), sp, a, status, deps, *prio, of)
		} else {
			id, err = s.AddTask(strings.ToUpper(*goal), strings.TrimSpace(*title), sp, a, status, deps, *prio, of)
		}
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprint(stdout, strings.Replace(lint.String(), "new task", id, 1))
		fmt.Fprintf(stdout, "%s %s in %s\n", id, status, strings.ToUpper(*goal))
		askManual(r, id, stdout, stderr)
		if *from != "" {
			logUpstreamFiled(r, s, id, strings.ToUpper(*goal), *from, stderr)
		}
		repoint(r, stderr)
	case "list":
		fs := newFlags("task list", stderr)
		goal := fs.String("goal", "", "only tasks of this goal")
		status := fs.String("status", "", "only tasks in this state")
		startable := fs.Bool("startable", false, "the tasks a pass would start")
		blocked := fs.Bool("blocked", false, "the todo tasks a pass skips, with the reason")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || (*startable && *blocked) ||
			((*startable || *blocked) && (*goal != "" || *status != "")) {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		if *startable || *blocked {
			if err := r.ListQueue(stdout, *blocked); err != nil {
				return fail(stderr, err)
			}
			return 0
		}
		ts, err := s.Tasks(strings.ToUpper(*goal), *status)
		if err != nil {
			return fail(stderr, err)
		}
		for _, t := range ts {
			fmt.Fprintf(stdout, "%s %-11s %s %s %s\n", t.ID, t.Status, t.Goal, or(t.PRURL, "-"), t.Title)
		}
	case "budget":
		id, ok := idArg()
		if !ok || len(args) != 3 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		usd, err := parseUSD(args[2])
		if err != nil {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		if err := r.SetTaskBudget(id, usd); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s\n", id, r.TaskBudgetLine(id))
	case "show":
		id, ok := idArg()
		if !ok || len(args) != 2 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		t, err := s.Task(id)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "%s %s (goal %s, project %s, priority %s, depends %s)\n%s\n", t.ID, t.Status, t.Goal, or(t.Project, "-"),
			prio(t), t.DependsOn, t.Title)
		printGoalDeps(stdout, s, t.DependsOn)
		printReservation(stdout, r, t.ID)
		if t.PRURL != "" {
			fmt.Fprintf(stdout, "PR %s tier %s\n", t.PRURL, or(t.Tier, "-"))
		}
		if t.Kind == hm.KindRelease {
			state, result, err := s.Release(t.ID)
			if err != nil {
				return fail(stderr, err)
			}
			fmt.Fprintf(stdout, "kind release, %s\n", or(state, "not started"))
			if result != "" {
				fmt.Fprintf(stdout, "result: %s\n", result)
			}
			if state != "" {
				fmt.Fprintf(stdout, "log: %s\n", r.ReleaseLog(t.ID))
			}
			return 0
		}
		fmt.Fprintln(stdout, r.TaskBudgetLine(t.ID))
		fmt.Fprintf(stdout, "\nSpec:\n%s\n\nAcceptance:\n%s\n\n", strings.TrimSpace(t.Spec), strings.TrimSpace(t.Acceptance))
		lintReport(stdout, r.Store.Cfg, t.ID, t.Spec, t.Acceptance, t.RepoPath)
		if run, _ := s.Run(t.ID); run != nil {
			fmt.Fprintf(stdout, "run: %s, round %d, %s\n", run.State, run.Round, or(run.PRURL, "no PR"))
			printFail(stdout, run)
			if b, err := r.LastGateBlock(run); err != nil {
				fmt.Fprintf(stdout, "last gate block: unavailable (%v)\n", err)
			} else if b != nil {
				fmt.Fprintf(stdout, "last gate block: %s %s\n", oneLine(b.TS, 40), or(gateProblems(b.Problems), "(no reason recorded)"))
			}
		}
		if err := r.PrintRunHistory(id, stdout); err != nil {
			return fail(stderr, err)
		}
	case "update":
		id, ok := idArg()
		if !ok {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		fs := newFlags("task update", stderr)
		title := fs.String("title", "", "new title")
		spec := fs.String("spec", "", "new spec")
		specFile := fs.String("spec-file", "", "read the new spec from a file (- = stdin)")
		acc := fs.String("acceptance", "", "new acceptance criteria")
		accFile := fs.String("acceptance-file", "", "read the new acceptance criteria from a file (- = stdin)")
		status := fs.String("status", "", "new status (draft, todo, blocked, done, cancelled, ...)")
		pr := fs.Int("priority", -1, "new priority")
		depends := fs.String("depends", "\x00", "new comma-separated dependencies (empty = none)")
		reserve := fs.String("reserve", "", "reserve the task for an outside owner, with the reason: the factory keeps its PR and worktree and starts nothing")
		unreserve := fs.Bool("unreserve", false, "give a reserved task back to the factory")
		if fs.Parse(args[2:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		reserving := false
		fs.Visit(func(f *flag.Flag) { reserving = reserving || f.Name == "reserve" || f.Name == "unreserve" })
		if reserving { // stands alone: no other change rides along with it
			if fs.NFlag() != 1 {
				fmt.Fprintln(stderr, taskUsage)
				return 2
			}
			var err error
			done := "reserved"
			if *unreserve {
				done, err = "unreserved", r.Unreserve(id)
			} else {
				err = r.Reserve(id, *reserve)
			}
			if err != nil {
				return fail(stderr, err)
			}
			fmt.Fprintf(stdout, "%s %s\n", id, done)
			return 0
		}
		t, err := s.Task(id)
		if err != nil {
			return fail(stderr, err)
		}
		if isPlanner(r) {
			// the gate re-runs the criteria stored in the row: the planner never changes a task while it runs
			if run, _ := s.Run(id); run != nil && hm.Active(run.State) {
				return fail(stderr, fmt.Errorf("%w: %s has an active run (%s); the planner changes no running task", hm.ErrRefused, id, run.State))
			}
			if *status == "done" || *status == "in_progress" || *status == "in_review" {
				return fail(stderr, fmt.Errorf("%w: only the runner sets a task %s", hm.ErrRefused, *status))
			}
		}
		set := map[string]any{}
		if *title != "" {
			set["title"] = strings.TrimSpace(*title)
		}
		if *spec != "" || *specFile != "" {
			v, err := text(*spec, *specFile, stdin)
			if err != nil {
				return fail(stderr, err)
			}
			set["spec"] = v
		}
		if *acc != "" || *accFile != "" {
			v, err := text(*acc, *accFile, stdin)
			if err != nil {
				return fail(stderr, err)
			}
			set["acceptance"] = v
		}
		if *status != "" {
			if !taskState[*status] {
				return fail(stderr, fmt.Errorf("--status %q: want one of draft, todo, in_progress, in_review, blocked, done, cancelled", *status))
			}
			if run, _ := s.Run(id); run != nil && hm.Active(run.State) {
				return fail(stderr, fmt.Errorf("%w: %s has an active run (%s); `hivemill run stop %s` first", hm.ErrRefused, id, run.State, id))
			}
			if t.Kind == hm.KindRelease {
				l, err := r.HoldRelease(id)
				if err != nil {
					return fail(stderr, err)
				}
				defer l.Close()
			}
			set["status"] = *status
		}
		if *pr >= 0 {
			set["priority"] = *pr
		}
		if *depends != "\x00" {
			d, err := depsJSON(s, *depends, t.Goal, id)
			if err != nil {
				return fail(stderr, err)
			}
			set["depends_on"] = d
		}
		if len(set) == 0 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		// The spec gate holds for every task that can be dispatched: changing its criteria, or promoting a draft, re-lints.
		newStatus, newAcc := t.Status, t.Acceptance
		if v, ok := set["status"]; ok {
			newStatus = v.(string)
		}
		if v, ok := set["acceptance"]; ok {
			newAcc = v.(string)
		}
		_, accChanged := set["acceptance"]
		_, stChanged := set["status"]
		newSpec := t.Spec
		v, specChanged := set["spec"]
		if specChanged {
			newSpec = v.(string)
		}
		if (accChanged || stChanged || specChanged) && newStatus != "draft" && newStatus != "done" && newStatus != "cancelled" &&
			t.Kind != hm.KindRelease { // a release task has no session, so no spec gate
			var lint strings.Builder
			filed := t.Status == "todo" || t.Status == "blocked" || t.Status == "in_progress" || t.Status == "in_review"
			cfg := r.Store.Cfg
			if filed { // a filed task's spec is checked against spec_max_files only for the paths an edit adds, below
				cfg = func(k string) string {
					if k == "spec_max_files" {
						return "off"
					}
					return r.Store.Cfg(k)
				}
			}
			probs := lintReport(&lint, cfg, id, newSpec, newAcc, t.RepoPath)
			if !accChanged && filed { // a status or spec change of a filed task: the dispatch gate
				probs = nil
				if stChanged {
					probs = hm.LintProblems(newAcc)
				}
				if specChanged {
					probs = append(probs, hm.PinnedTextProblems(newSpec, newAcc, t.RepoPath)...)
				}
			}
			if filed && specChanged {
				added := hm.AddedFileProblems(t.Spec, newSpec, r.Store.Cfg)
				for _, p := range added {
					fmt.Fprintf(&lint, "  - %s\n", p)
				}
				probs = append(probs, added...)
			}
			if len(probs) > 0 {
				fmt.Fprint(stderr, lint.String())
				return fail(stderr, fmt.Errorf("%w: %s would be %s with criteria that fail the spec gate", hm.ErrRefused, id, newStatus))
			}
			if newStatus == "todo" && (accChanged || stChanged && t.Status == "draft") {
				if probs := proofDryRun(r, s, t.Project, newSpec, newAcc, stderr); len(probs) > 0 {
					fmt.Fprintf(stderr, "%s: proof dry run on the base commit FAIL\n  - %s\n", id, strings.Join(probs, "\n  - "))
					return fail(stderr, fmt.Errorf("%w: %s has a proof that cannot run on the base commit; fix it before it is todo", hm.ErrRefused, id))
				}
			}
		}
		if accChanged && r.OwnerWords == "" && r.IsBoss() {
			// a task with a run: the boss's own amendment of manual: criteria (the CLI gate let it through on --reason)
			if run, err := s.Run(id); err != nil || run != nil {
				if len(set) != 1 {
					return fail(stderr, fmt.Errorf("%w: %s: the boss's own amendment changes only --acceptance: nothing else rides along", hm.ErrRefused, id))
				}
				if err := r.BossAmendAcceptance(id, t.Acceptance, newAcc); err != nil {
					return fail(stderr, err)
				}
				fmt.Fprintf(stdout, "%s: manual criteria amended; now send the run back so the gate reruns every criterion on the new head "+
					"(`hivemill task retry %s --note '...'` for a failed run, or answer its hold with what to fix)\n", id, id)
				return 0
			}
		}
		if err := s.UpdateTask(id, set); err != nil {
			return fail(stderr, err)
		}
		if t.Kind == hm.KindRelease && stChanged {
			event := ""
			if newStatus == "done" {
				event = "release.closed"
			}
			if newStatus == "cancelled" {
				event = "task.cancelled"
			}
			if event != "" {
				if err := r.Log.Emit(event, nil, hm.Event{TaskID: id, GoalID: t.Goal, Project: t.Project, Data: map[string]any{"status": newStatus, "manual": true}}); err != nil {
					return fail(stderr, err)
				}
			}
		}
		fmt.Fprintf(stdout, "%s updated (%s), status %s\n", id, strings.Join(sortedKeys(set), ", "), newStatus)
		if accChanged || stChanged {
			askManual(r, id, stdout, stderr)
		}
		repoint(r, stderr)
	case "cancel":
		id, ok := idArg()
		if !ok || len(args) != 2 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		t, err := s.Task(id)
		if err != nil {
			return fail(stderr, err)
		}
		if run, _ := s.Run(id); run != nil && hm.Active(run.State) {
			return fail(stderr, fmt.Errorf("%w: %s has an active run (%s); `hivemill run stop %s` first", hm.ErrRefused, id, run.State, id))
		}
		if t.Kind == hm.KindRelease {
			l, err := r.HoldRelease(id)
			if err != nil {
				return fail(stderr, err)
			}
			defer l.Close()
		}
		if err := s.UpdateTask(id, map[string]any{"status": "cancelled"}); err != nil {
			return fail(stderr, err)
		}
		if t.Kind == hm.KindRelease { // it has no run to log its end; the dashboard needs one
			_ = r.Log.Emit("task.cancelled", nil, hm.Event{TaskID: id, GoalID: t.Goal, Project: t.Project})
		}
		fmt.Fprintf(stdout, "%s cancelled\n", id)
		if r.MayHavePR(t) { // a cancelled task's PR would stay open forever: nothing merges it
			if pr, err := r.CloseTaskPR(t); err != nil {
				fmt.Fprintln(stderr, "hivemill: close the PR of", id+":", err)
			} else if pr != "" {
				fmt.Fprintf(stdout, "%s closed (branch kept)\n", pr)
			}
		}
		repoint(r, stderr)
	case "retry", "requeue":
		fs := newFlags("task "+args[0], stderr)
		note := fs.String("note", "", "what the next attempt must fix; goes into its kickoff")
		if len(args) < 2 || !taskRe.MatchString(strings.ToUpper(args[1])) || fs.Parse(args[2:]) != nil || fs.NArg() > 0 {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		var out string
		var err error
		if args[0] == "requeue" {
			out, err = r.Requeue(strings.ToUpper(args[1]), *note)
		} else {
			out, err = r.Retry(strings.ToUpper(args[1]), *note)
		}
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprint(stdout, out)
	case "review":
		fs := newFlags("task review", stderr)
		head := fs.String("head", "", "the full SHA of the PR head to gate and judge")
		if len(args) < 2 || !taskRe.MatchString(strings.ToUpper(args[1])) || fs.Parse(args[2:]) != nil || fs.NArg() > 0 || *head == "" {
			fmt.Fprintln(stderr, taskUsage)
			return 2
		}
		out, err := r.TaskReview(strings.ToUpper(args[1]), *head)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprint(stdout, out)
	default:
		fmt.Fprintln(stderr, taskUsage)
		return 2
	}
	return 0
}

// waitsOn reports whether the depends list leads to the task or goal `on`, directly or through other tasks and goals. A
// goal waits on all its tasks except `on` itself when `on` is cancelled: a task inside a goal it waits on is caught as
// waiting on its own goal, and a cancelled task no longer holds its goal open (a failed one still does). A done goal, or a done or cancelled task, can be reopened,
// so its edges still count.
func waitsOn(s *hm.SQLite, depends, on string) bool {
	var queue []string
	_ = json.Unmarshal([]byte(depends), &queue)
	seen := map[string]bool{}
	for ; len(queue) > 0; queue = queue[1:] {
		id := queue[0]
		if id == on {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if hm.IsGoalDep(id) {
			ts, _ := s.Tasks(id, "")
			for _, t := range ts {
				if t.ID != on || t.Status != "cancelled" {
					queue = append(queue, t.ID)
				}
			}
		} else if t, err := s.Task(id); err == nil {
			var next []string
			_ = json.Unmarshal([]byte(t.DependsOn), &next)
			queue = append(queue, next...)
		}
	}
	return false
}

// repoint moves dependents to re-filed tasks after a task change; the change stands when it fails (a pass retries).
func repoint(r *hm.Runner, stderr io.Writer) {
	if err := r.RepointRefiles(); err != nil {
		fmt.Fprintln(stderr, "hivemill: re-point re-filed tasks:", err)
	}
}

func prio(t *hm.Task) string {
	if !t.Priority.Valid {
		return "-"
	}
	return fmt.Sprint(t.Priority.Int64)
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for _, k := range []string{"title", "spec", "acceptance", "status", "priority", "depends_on"} {
		if _, ok := m[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "hivemill:", err)
	if errors.Is(err, hm.ErrRefused) {
		return 3
	}
	return 1
}

// isPlanner reports whether the caller is the planner session (agents row role planner).
func isPlanner(r *hm.Runner) bool {
	return r.Env.Actor != "" && r.Env.Actor != "owner" && r.Store.AgentRole(r.Env.Actor) == "planner"
}
