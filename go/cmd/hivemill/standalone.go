package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" driver (read-only config read of the pre-push hook)

	"factory/go/internal/citools/affected"
	"factory/go/internal/citools/risktier"
	"factory/go/internal/guard"
	"factory/go/internal/hm"
)

// The commands a standalone home needs instead of the repo's scripts: `guard` (the worker guard hook), `check
// public-text` (the git pre-push hook, ci-pre-push-public-text) and `affected` (ci/affected.py). They run before the
// runner opens the DB and before the FACTORY_AGENT gate: a session's hooks and pushes call them.

// cmdGuard is `hivemill guard --home DIR (--role ROLE | --hq) ...`: the PreToolUse hook of a standalone home's
// sessions (guard.HookMain, the code of the Go worker-guard binary), with DIR added to the guard's live homes. Exit 0
// allows, 2 blocks; a bad call blocks.
//
// Every blocked verdict exits non-zero, also when the guard is run by hand (T-2332). The Cursor adapter mode answers a
// beforeShellExecution deny with exit 0 (Cursor reads the JSON answer); `hivemill guard` is never Cursor's hook (that
// is roles/hooks/cursor-guard-adapter and the worker-guard binary), so a deny answer here exits 2, the answer unchanged.
func cmdGuard(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var out bytes.Buffer
	code := runGuard(args, stdin, &out, stderr)
	if code == 0 && cursorDeny(out.Bytes()) {
		fmt.Fprintln(stderr, "hivemill guard: blocked (the Cursor answer is a deny); exit 2")
		code = 2
	}
	_, _ = stdout.Write(out.Bytes())
	return code
}

// cursorDeny is true for a Cursor adapter answer that denies the call: its first line starts with the deny answer
// (the prefix roles/hooks/cursor-guard-adapter matches too), whatever follows it.
func cursorDeny(out []byte) bool {
	first, _, _ := bytes.Cut(bytes.TrimLeft(out, " \t\r\n"), []byte("\n"))
	return bytes.HasPrefix(first, []byte(`{"permission": "deny"`))
}

// modeAt is the index where HookMain reads a mode flag (--cursor-adapter, --boss-inbox): first, or right after a
// leading --py-hook PATH.
func modeAt(args []string) int {
	if len(args) >= 2 && args[0] == "--py-hook" {
		return 2
	}
	return 0
}

// misplacedMode is true when the guard arguments hold a mode flag, or a spelling of one (--cursor-adapter=1), anywhere
// HookMain does not read it, `--` included: HookMain has no end of options. A mode flag further on silently fell back
// to Claude hook mode, where a Cursor payload without tool_name was allowed with exit 0 (T-2332).
func misplacedMode(args []string) bool {
	at := modeAt(args)
	for i, a := range args {
		if strings.HasPrefix(a, "--cursor-adapter") || strings.HasPrefix(a, "--boss-inbox") {
			if i != at || (a != "--cursor-adapter" && a != "--boss-inbox") {
				return true
			}
		}
	}
	return false
}

// cursorPayload is true for a Cursor hook payload (a JSON object with a command and no tool_name). Claude hook mode
// allows any object without tool_name, so one without --cursor-adapter was allowed with exit 0 unjudged (T-2332).
func cursorPayload(raw []byte) bool {
	var data map[string]any
	if json.Unmarshal(raw, &data) != nil {
		return false
	}
	_, tool := data["tool_name"]
	_, command := data["command"]
	return !tool && command
}

// hookMain runs the guard, blocking a call whose mode flag HookMain would not read, or a Cursor payload in Claude hook
// mode.
func hookMain(args []string, raw []byte, stdout, stderr io.Writer) int {
	if misplacedMode(args) {
		fmt.Fprintln(stderr, "hivemill guard: blocked: --cursor-adapter and --boss-inbox go first, right after --home DIR")
		return 2
	}
	if at := modeAt(args); (len(args) <= at || args[at] != "--cursor-adapter") && cursorPayload(raw) {
		fmt.Fprintln(stderr, "hivemill guard: blocked: a Cursor payload (command, no tool_name) needs --cursor-adapter --event EVENT")
		return 2
	}
	return guard.HookMain(args, bytes.NewReader(raw), stdout, stderr)
}

// runGuard is the guard run of cmdGuard, its output written to stdout as it is.
func runGuard(args []string, stdin io.Reader, stdout, stderr io.Writer) (code int) {
	defer func() {
		if p := recover(); p != nil {
			fmt.Fprintf(stderr, "hivemill guard: internal error: %v; blocking\n", p)
			code = 2
		}
	}()
	if len(args) < 2 || args[0] != "--home" || !filepath.IsAbs(args[1]) {
		fmt.Fprintln(stderr, "hivemill guard: usage: hivemill guard --home /abs/home (--role ROLE | --hq); blocking")
		return 2
	}
	home, rest := filepath.Clean(args[1]), args[2:]
	// stdin is read once, for the release limit, and the guard gets the same bytes (one past its cap still blocks).
	raw, err := io.ReadAll(io.LimitReader(stdin, guard.MaxHookInput+1))
	if err != nil {
		fmt.Fprintln(stderr, "hivemill guard: reading stdin:", err, "; blocking")
		return 2
	}
	if releaseRefused(home, raw) {
		fmt.Fprintln(stderr, "hivemill guard: blocked: App Store release refused: the owner has not answered release build N for this build")
		return 2
	}
	guard.SetLiveHome(home)
	for _, a := range rest {
		if a == "--py-hook" {
			return hookMain(rest, raw, stdout, stderr)
		}
	}
	// The repo layout under the home: the checkout the hook belongs to is the home (its ci/scrub_allowlist.txt for a
	// push check). The shell shim is only a checkout marker; HookMain never executes it.
	py := filepath.Join(home, "roles", "hooks", "worker-guard")
	return hookMain(append([]string{"--py-hook", py}, rest...), raw, stdout, stderr)
}

// releaseRefused is true for a Bash call that submits or releases to the App Store while the home's DB holds no owner
// answer for its build. A DB that cannot be read holds no answer. Any other payload is left to the guard.
func releaseRefused(home string, raw []byte) bool {
	var call struct {
		Tool  string `json:"tool_name"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(raw, &call) != nil || call.Tool != "Bash" {
		return false
	}
	submit, build := hm.ReleaseAction(call.Input.Command)
	if !submit {
		return false
	}
	asks, err := answeredAsks(home)
	return err != nil || !hm.ReleaseAllowed(asks, build)
}

// answeredAsks reads the answered owner questions of the home's factory DB, read-only.
func answeredAsks(home string) ([]hm.Ask, error) {
	con, err := openHomeDB(home)
	if err != nil {
		return nil, err
	}
	defer con.Close()
	rows, err := con.Query("SELECT status, answered_by, answer FROM hm_asks WHERE status='answered'")
	if err != nil {
		return nil, fmt.Errorf("read asks: %w", err)
	}
	defer rows.Close()
	var out []hm.Ask
	for rows.Next() {
		var a hm.Ask
		if err := rows.Scan(&a.Status, &a.AnsweredBy, &a.Answer); err != nil {
			return nil, fmt.Errorf("scan asks: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read asks: %w", err)
	}
	return out, nil
}

// cmdCheck is `hivemill check public-text --home DIR REMOTE URL`: the git pre-push hook of a task clone (the Go port
// of ci-pre-push-public-text, same arguments, stdin and exit codes).
func cmdCheck(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "public-text" {
		fmt.Fprintln(stderr, "usage: hivemill check public-text --home DIR REMOTE URL (git pre-push hook: pushed refs on stdin)")
		return 2
	}
	return guard.CIPrePushPublicTextMain(args[1:], stdin, stderr, prePushConfig)
}

// prePushConfig is pre_push_public_text.read_config: public_text_repos and scrub_terms_file of the home's factory
// DB, read-only. A directory in the DB's place marks a clone-mode session machine (docs/machines.md): the two keys come
// from the guard export the coordinator writes there.
func prePushConfig(home string) (map[string]string, error) {
	if fi, err := os.Stat(filepath.Join(home, "db", "factory.db")); err == nil && fi.IsDir() {
		return exportConfig(home)
	}
	con, err := openHomeDB(home)
	if err != nil {
		return nil, err
	}
	defer con.Close()
	rows, err := con.Query("SELECT key, value FROM config WHERE key IN ('public_text_repos','scrub_terms_file')")
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if err := rows.Scan(&k, &v); err != nil {
			return nil, fmt.Errorf("scan config: %w", err)
		}
		out[k] = v.String
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return out, nil
}

// openHomeDB opens the factory DB of a home (db/factory.db, else the legacy file) read-only.
func openHomeDB(home string) (*sql.DB, error) {
	db := filepath.Join(home, "db", "factory.db")
	if _, err := os.Stat(db); err != nil {
		legacy := filepath.Join(home, "factory.db")
		if _, lerr := os.Stat(legacy); lerr != nil {
			return nil, fmt.Errorf("factory db: %w", err)
		}
		db = legacy
	}
	dsn := "file:" + (&url.URL{Path: db}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(5000)"
	con, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open factory db: %w", err)
	}
	return con, nil
}

// exportConfig reads the config of <home>/run/guard-export.json; a missing, unreadable or stale one (older than the
// guard accepts) is an error (the push is refused).
func exportConfig(home string) (map[string]string, error) {
	b, err := os.ReadFile(filepath.Join(home, "run", "guard-export.json"))
	if err != nil {
		return nil, fmt.Errorf("guard export: %w", err)
	}
	var doc struct {
		GeneratedAt string            `json:"generated_at"`
		Config      map[string]string `json:"config"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("guard export: %w", err)
	}
	if at, err := time.Parse(time.RFC3339, doc.GeneratedAt); err != nil || time.Since(at) > guard.GuardExportMaxAge {
		return nil, fmt.Errorf("guard export: stale or undated (generated_at %q, limit %s)", doc.GeneratedAt, guard.GuardExportMaxAge)
	}
	if doc.Config == nil {
		return nil, errors.New("guard export: no config")
	}
	return map[string]string{"public_text_repos": doc.Config["public_text_repos"], "scrub_terms_file": doc.Config["scrub_terms_file"]}, nil
}

// cmdMachine is `hivemill machine add NAME --mode clone [--coordinator NAME] [--binary PATH]` (docs/machines.md).
func cmdMachine(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill machine add NAME --mode clone [--coordinator NAME] [--binary PATH]"
	if len(args) < 2 || args[0] != "add" || strings.HasPrefix(args[1], "-") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := newFlags("machine add", stderr)
	mode := fs.String("mode", "", "clone (a shared-home machine needs no setup here: docs/hivemill-machines.md)")
	coord := fs.String("coordinator", "", "the ssh name under which the machine reaches this coordinator")
	binary := fs.String("binary", "", "a hivemill binary built for the machine")
	if fs.Parse(args[2:]) != nil || fs.NArg() > 0 || *mode != "clone" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	err := r.MachineAdd(hm.MachineOpts{Name: args[1], Coordinator: *coord, Binary: *binary})
	switch {
	case errors.Is(err, hm.ErrUsage):
		fmt.Fprintln(stderr, "hivemill:", err)
		return 2
	case errors.Is(err, hm.ErrRefused):
		fmt.Fprintln(stderr, "hivemill:", err)
		return 3
	case err != nil:
		return fail(stderr, err)
	}
	return 0
}

// cmdAffected is `hivemill affected --base REF [--head REF] [--list|--run] [--quick] [--budget S] [--root DIR]`, the Go
// validation entry point. Changed Go checkouts run the full package suite within the requested deadline.
func cmdAffected(args []string, stdout, stderr io.Writer) int {
	return affected.Main(args, stdout, stderr)
}

// cmdProofs is `hivemill proofs touched`: the tests of every JS package changed since REF and, with --ios-dir, an
// xcodebuild of the app when iOS files changed; a project's gate proof. The test and build output goes to stderr, one
// line per proof to stdout.
func cmdProofs(args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill proofs touched --base REF [--root DIR] " +
		"[--ios-dir DIR --xcode-workspace PATH|--xcode-project PATH --xcode-scheme NAME]"
	if len(args) == 0 || args[0] != "touched" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := newFlags("proofs touched", stderr)
	base := fs.String("base", "", "the ref the branch is compared with")
	root := fs.String("root", ".", "the checkout")
	iosDir := fs.String("ios-dir", "", "the iOS app directory under the root; a change under it runs xcodebuild")
	workspace := fs.String("xcode-workspace", "", "the .xcworkspace, relative to --ios-dir")
	project := fs.String("xcode-project", "", "the .xcodeproj, relative to --ios-dir")
	scheme := fs.String("xcode-scheme", "", "the scheme to build")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *base == "" || (*workspace != "" && *project != "") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	run := hm.TouchedRun{Root: *root, Base: *base, Out: stdout, IOSDir: *iosDir, Workspace: *workspace, Project: *project,
		Scheme: *scheme}
	run.Exec = func(dir string, argv []string) (int, error) {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = dir, stderr, stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), nil
		}
		return 0, err
	}
	return run.Run()
}

// cmdPR is `hivemill pr create --title TITLE --body - | pr body --body - | pr ready` for a task session.
func cmdPR(r *hm.Runner, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	usage := "usage: hivemill pr create --title 'T-1234: what the change does' --body - (body on stdin) | pr body --body - (replace the body of your open PR) | pr ready"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	action, title, body := args[0], "", ""
	switch action {
	case "create":
		fs := newFlags("pr create", stderr)
		t := fs.String("title", "", "PR title: the task id, a colon and what the change does")
		b := fs.String("body", "", "`-`: read the body from stdin")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *b != "-" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return fail(stderr, err)
		}
		title, body = *t, string(raw)
	case "body": // the body of the own open PR only: no title, no PR number
		fs := newFlags("pr body", stderr)
		b := fs.String("body", "", "`-`: read the new body from stdin")
		if fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *b != "-" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return fail(stderr, err)
		}
		body = string(raw)
	case "ready":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "`hivemill pr ready` takes no arguments: it targets the PR of your own branch")
			return 2
		}
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	wd, err := os.Getwd()
	if err != nil {
		return fail(stderr, err)
	}
	out, err := r.PR(action, title, body, wd)
	fmt.Fprint(stdout, out)
	if errors.Is(err, hm.ErrUsage) {
		fmt.Fprintln(stderr, "hivemill:", err)
		return 2
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

// cmdProfile is `hivemill project profile ID [--sensitive GLOB]... [--tier-rules FILE] [--release-cmd CMD] [--clear]`: the
// project's own tier settings and release command (print them when no flag is given). --clear is for the tier settings;
// --release-cmd "" drops the command.
func cmdProfile(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill project profile ID [--sensitive GLOB]... [--tier-rules /abs/tier_rules.json] [--release-cmd CMD] [--clear]"
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	id := args[0]
	if !projectExists(s, id) {
		return fail(stderr, fmt.Errorf("%w: no project %s", hm.ErrRefused, id))
	}
	fs := newFlags("project profile", stderr)
	var sens multi
	fs.Var(&sens, "sensitive", "a sensitive path glob (repeat); replaces sensitive_paths of the tier rules for this project")
	rules := fs.String("tier-rules", "", "the project's own tier rules file (absolute path, the ci/tier_rules.json format)")
	clear := fs.Bool("clear", false, "drop the project's sensitive paths and rules file")
	release := fs.String("release-cmd", "", "the command a release task runs (without a shell; --dry-run is added for the dry run)")
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	setRelease := false
	fs.Visit(func(f *flag.Flag) { setRelease = setRelease || f.Name == "release-cmd" })
	*release = strings.TrimSpace(*release)
	if setRelease && *release != "" {
		if err := hm.CheckReleaseCmd(*release); err != nil {
			return fail(stderr, fmt.Errorf("%w: --release-cmd: %v", hm.ErrRefused, err))
		}
	}
	p, err := s.Profile(id)
	if err != nil {
		return fail(stderr, err)
	}
	changed := *clear || len(sens) > 0 || *rules != ""
	if *clear {
		p.SensitivePaths, p.TierRules = nil, ""
	}
	if len(sens) > 0 {
		p.SensitivePaths = nil
		for _, g := range sens {
			if g = strings.TrimSpace(g); g == "" || strings.Contains(g, ",") {
				return fail(stderr, fmt.Errorf("%w: --sensitive %q: one glob per flag, no commas", hm.ErrUsage, g))
			}
			p.SensitivePaths = append(p.SensitivePaths, g)
		}
	}
	if *rules != "" {
		if !filepath.IsAbs(*rules) {
			return fail(stderr, fmt.Errorf("%w: --tier-rules needs an absolute path", hm.ErrUsage))
		}
		p.TierRules = *rules
	}
	if changed {
		if p.TierRules != "" { // a rules file that does not load would leave every tier undecided: refuse it now
			if _, err := risktier.LoadRules(p.TierRules); err != nil {
				return fail(stderr, fmt.Errorf("%w: --tier-rules: %v", hm.ErrRefused, err))
			}
		}
		if err := s.SetProfile(p); err != nil {
			return fail(stderr, err)
		}
	}
	if setRelease { // after every other flag was accepted
		if err := s.SetReleaseCmd(id, *release); err != nil {
			return fail(stderr, err)
		}
	}
	_, from, err := r.TierRules(id)
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "%s sensitive_paths %q tier_rules %q (tier rules: %s)\n", id, strings.Join(p.SensitivePaths, ","), p.TierRules, from)
	cmd, err := s.ReleaseCmd(id)
	if err != nil {
		return fail(stderr, err)
	}
	if cmd != "" {
		fmt.Fprintf(stdout, "%s release_cmd %q\n", id, cmd)
	}
	return 0
}

func projectExists(s *hm.SQLite, id string) bool {
	ps, err := s.Projects()
	if err != nil {
		return false
	}
	for _, p := range ps {
		if p.ID == id {
			return true
		}
	}
	return false
}

// cmdConfig is `hivemill config [KEY [VALUE]]`: the runner's keys (hm_config) and the factory keys a standalone home
// needs (noreply_email, scrub_terms_file, public_text_repos, frozen_repos, required_checks), each checked.
func cmdConfig(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	if len(args) == 2 && args[0] == "task_total_budget_usd" && r.Env.Actor != "" && r.Env.Actor != "owner" && r.OwnerWords == "" {
		fmt.Fprintln(stderr, "task_total_budget_usd requires the owner")
		return 3
	}
	if len(args) == 2 && (args[0] == "max_day_pct" || args[0] == "day_start_hour") && r.Env.Actor != "" && r.Env.Actor != "owner" && r.OwnerWords == "" {
		fmt.Fprintln(stderr, "daily usage settings require the owner")
		return 3
	}
	if len(args) == 2 && args[0] == "task_budget_usd" && r.OwnerWords == "" && r.Env.Actor != "" && r.Store.AgentRole(r.Env.Actor) == hm.BossName {
		// the boss's own decision up to boss_budget_max_usd (ownerWordsGate let it through): recorded and told to the owner
		if err := r.BossSetTaskBudgetUSD(args[1], r.BossReason); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	_, factoryKey := hm.FactoryKeys[arg0(args)]
	switch {
	case len(args) == 0:
		for _, k := range hm.DefaultKeys() {
			fmt.Fprintf(stdout, "%s=%s\n", k, r.Store.Cfg(k))
		}
		for _, k := range hm.FactoryKeyNames() {
			fmt.Fprintf(stdout, "%s=%s\n", k, r.Store.FactoryCfg(k))
		}
		ids, err := r.Store.ProjectIDs()
		if err != nil {
			return fail(stderr, err)
		}
		for _, id := range ids {
			fmt.Fprintf(stdout, "project.%s.channel=%s\n", id, r.Channel(id))
		}
	case len(args) == 1 && factoryKey:
		fmt.Fprintln(stdout, r.Store.FactoryCfg(args[0]))
	case len(args) == 1 && strings.HasPrefix(args[0], "project.") && strings.HasSuffix(args[0], ".channel"):
		fmt.Fprintln(stdout, r.Channel(strings.TrimSuffix(strings.TrimPrefix(args[0], "project."), ".channel")))
	case len(args) == 1:
		fmt.Fprintln(stdout, r.Store.Cfg(args[0]))
	case len(args) == 2 && factoryKey:
		s := sqliteOf(r, stderr)
		if s == nil {
			return 1
		}
		if err := hm.SetFactoryKey(s, args[0], args[1]); err != nil {
			return fail(stderr, err)
		}
	case len(args) == 2:
		if err := r.Store.SetCfg(args[0], args[1]); err != nil {
			return fail(stderr, err)
		}
	default:
		fmt.Fprintln(stderr, "usage: hivemill config [KEY [VALUE]]")
		return 2
	}
	return 0
}

func arg0(a []string) string {
	if len(a) == 0 {
		return ""
	}
	return a[0]
}
