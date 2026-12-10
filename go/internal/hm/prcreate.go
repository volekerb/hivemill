package hm

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"factory/go/internal/guard"
)

// `hivemill pr create|ready`: the task session opens (or marks ready) the PR of its own task without the old factory
// CLI. It mirrors the old `factory pr` (cmd_pr): the repo and base come from the task's project in the DB
// and the head from the session's own branch, never from arguments or GH_REPO/GH_HOST, so the PR cannot be aimed at
// another repo; the body comes on stdin; in a public_text_repos repo the title, body and branch must pass the
// public-text check (raw `gh pr create` stays denied by the settings).

var (
	slugRe       = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	scTitleTagRe = regexp.MustCompile(`^\[SC\d+(?:\s*,\s*SC\d+)*\]\s*`)
	prTitleSepRe = regexp.MustCompile(`^[ :-]+`)
)

// ErrUsage is a wrong call of a command (exit 2).
var ErrUsage = fmt.Errorf("usage")

// PRTitle is _pr_create_gh_title: "<task id>: <description>", the description from the given title (a leading task
// id and separator dropped) or else from the task title.
func PRTitle(id, given, taskTitle string) (string, error) {
	given = strings.TrimSpace(given)
	emit := func(d string) (string, error) {
		d = strings.TrimSpace(d)
		if d == "" || strings.EqualFold(d, id) {
			return "", fmt.Errorf("%w: title needs a description", ErrUsage)
		}
		return id + ": " + d, nil
	}
	dbDesc := strings.TrimSpace(scTitleTagRe.ReplaceAllString(strings.TrimSpace(taskTitle), ""))
	if len(given) >= len(id) && strings.EqualFold(given[:len(id)], id) {
		after := given[len(id):]
		if after == "" {
			return emit(dbDesc)
		}
		if m := prTitleSepRe.FindStringIndex(after); m != nil {
			rem := strings.TrimSpace(after[m[1]:])
			if rem == "" || strings.EqualFold(rem, id) {
				return emit(dbDesc)
			}
			return emit(rem)
		}
	}
	return emit(given)
}

// PR runs `hivemill pr create` (title, body) or `hivemill pr ready` for the calling session, from the clone dir cwd.
// It returns gh's output.
func (r *Runner) PR(action, title, body, cwd string) (string, error) {
	s, ok := r.Store.(*SQLite)
	if !ok {
		return "", fmt.Errorf("pr needs the SQLite store")
	}
	actor := r.Env.Actor
	role := s.AgentRole(actor)
	if actor == "" || (role != "task" && role != "coder") {
		return "", fmt.Errorf("%w: `hivemill pr` is for a task session (role task), not %q (role %q)", ErrRefused, actor, role)
	}
	var tid string
	_ = s.db.QueryRow(`SELECT COALESCE(task_id,'') FROM agents WHERE name=?`, actor).Scan(&tid)
	if tid == "" {
		return "", fmt.Errorf("%w: %s has no task: `hivemill pr` opens the PR of your own task", ErrRefused, actor)
	}
	t, err := s.Task(tid)
	if err != nil {
		return "", err
	}
	repo := strings.TrimSpace(t.GHRepo)
	if !slugRe.MatchString(repo) {
		return "", fmt.Errorf("%w: %s: its project has no valid gh_repo (%q)", ErrRefused, tid, repo)
	}
	git := r.Tools.Git
	run, err := r.Store.Run(tid)
	if err != nil {
		return "", err
	}
	if run.cloned() { // the call was forwarded from a clone-mode machine: the task clone is there
		git, cwd = r.at(run).git, run.Worktree
	}
	rc, branch, errs := git(cwd, "branch", "--show-current")
	if rc != 0 {
		return "", fmt.Errorf("%w: cannot read the current git branch (%s); run `hivemill pr` from your task clone", ErrRefused, firstLine(errs))
	}
	branch = strings.TrimSpace(branch)
	want := "factory/" + strings.ToLower(tid)
	dbOK := t.Branch != "" && branch == t.Branch &&
		regexp.MustCompile(`(?i)^factory/`+regexp.QuoteMeta(tid)+`(-v[0-9]+)?$`).MatchString(branch)
	old := "" // the older task whose branch and PR this run continues
	if run != nil && branch == run.Branch {
		old = r.continuedTask(run)
	}
	if branch != want && !dbOK && old == "" {
		return "", fmt.Errorf("%w: current branch is %q, not %q or the task's recorded branch: run `hivemill pr` from your own task clone",
			ErrRefused, branch, want)
	}
	// gh reads GH_REPO and GH_HOST; --repo is explicit, and the host must be github.com's own
	os.Unsetenv("GH_REPO")
	os.Unsetenv("GH_HOST")
	var argv []string
	input, updated := "", ""
	switch action {
	case "create":
		if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
			return "", fmt.Errorf("%w: `hivemill pr create` needs a non-empty --title and a body on stdin (--body - with a heredoc)", ErrUsage)
		}
		ghTitle, err := PRTitle(tid, title, t.Title)
		if err != nil {
			return "", err
		}
		public, err := r.publicTextRepo(repo)
		if err != nil {
			return "", fmt.Errorf("%w: pr create refused (public text): %v", ErrRefused, err)
		}
		if public {
			if why := r.prTextHits(ghTitle, body, branch); why != "" {
				return "", fmt.Errorf("%w: pr create refused (public text): %s", ErrRefused, why)
			}
		}
		// after the check: a body that holds a key block is still refused, not sent redacted
		ghTitle, body = ScrubSecrets(ghTitle), ScrubSecrets(body)
		argv = []string{"pr", "create", "--repo", repo, "--base", t.Base, "--head", branch, "--title", ghTitle, "--body-file", "-"}
		input = body
		if old != "" {
			input = withNote(body, refileNote(tid, old))
		}
		// the gate's body check on the text gh will receive (scrubbed, with any re-file note), before anything is sent:
		// the worker fixes the whole body in one round
		if probs := BodyProblems(input, r.testsDropped(git, cwd, t.Base)); len(probs) > 0 {
			return "", fmt.Errorf("%w: pr create refused, the body departs from docs/pr-descriptions.md (nothing was sent to GitHub): %s",
				ErrRefused, strings.Join(probs, "; "))
		}
		if old != "" {
			if url, err := r.ownOpenPR(repo, branch); err != nil {
				return "", err
			} else if url != "" {
				argv, updated = ghEditArgv(url, ghTitle), url
			}
		}
		if updated == "" && keepsDraft(t) {
			argv = append(argv, "--draft")
		}
	case "body":
		// T-2436: replace the body of the open PR of the session's own branch, and nothing else: no title, state, base,
		// label or other PR is named, so a body the gate blocked can be fixed without `gh pr edit`
		if strings.TrimSpace(body) == "" {
			return "", fmt.Errorf("%w: `hivemill pr body` needs the whole new body on stdin (--body - with a heredoc)", ErrUsage)
		}
		public, err := r.publicTextRepo(repo)
		if err != nil {
			return "", fmt.Errorf("%w: pr body refused (public text): %v", ErrRefused, err)
		}
		if public {
			if why := r.prTextHits("", body, branch); why != "" {
				return "", fmt.Errorf("%w: pr body refused (public text): %s", ErrRefused, why)
			}
		}
		body = ScrubSecrets(body)
		if probs := BodyProblems(body, r.testsDropped(git, cwd, t.Base)); len(probs) > 0 {
			return "", fmt.Errorf("%w: pr body refused, the body departs from docs/pr-descriptions.md (nothing was sent to GitHub): %s",
				ErrRefused, strings.Join(probs, "; "))
		}
		url, err := r.ownOpenPR(repo, branch)
		if err != nil {
			return "", err
		}
		if url == "" {
			return "", fmt.Errorf("%w: no open PR for %s: open it with `hivemill pr create`", ErrRefused, branch)
		}
		argv, input, updated = []string{"pr", "edit", url, "--body-file", "-"}, body, url
	case "ready":
		if keepsDraft(t) { // success, so the role's closing steps go on; only `run handoff` marks it ready
			_ = r.Store.Event(actor, "task", tid, "pr-ready-skipped", repo+" "+branch)
			return "keep-draft: the PR stays a draft until an external handoff. Do not mark it ready: push and stop\n", nil
		}
		argv = []string{"pr", "ready", branch, "--repo", repo}
	default:
		return "", fmt.Errorf("%w: hivemill pr create --title TITLE --body - | pr body --body - | pr ready", ErrUsage)
	}
	rc, out, errs := r.Tools.GH(input, argv...)
	if rc != 0 && action == "create" && strings.Contains(errs, "already exists") {
		// the PR opened since the lookup (or the lookup failed): rewrite its title and body the same way
		url, lerr := r.ownOpenPR(repo, branch)
		if lerr != nil {
			return "", lerr
		}
		if url != "" {
			argv, updated = ghEditArgv(url, PRTitleOf(argv)), url
			rc, out, errs = r.Tools.GH(input, argv...)
		} else {
			return out, fmt.Errorf("gh pr create: a PR for %s exists but could not be found to rewrite its body: %s", branch, strings.TrimSpace(errs))
		}
	}
	if rc != 0 {
		verb := action
		if updated != "" {
			verb = "edit"
		}
		return out, fmt.Errorf("gh pr %s exited %d: %s", verb, rc, strings.TrimSpace(errs))
	}
	eventAction := action
	if updated != "" {
		eventAction = "edit" // adopting an existing PR is not evidence that this run created it
	}
	_ = r.Store.Event(actor, "task", tid, "pr-"+eventAction, repo+" "+branch)
	if updated != "" {
		if action == "body" {
			return updated + " updated: the body of the open PR for " + branch + " was replaced; its title is unchanged\n", nil
		}
		if action == "create" {
			return updated + " updated: the title and body of the open PR for " + branch + " were rewritten\n", nil
		}
		out = updated // the PR's URL, as `gh pr create` prints it
	}
	return out, nil
}

func ghEditArgv(url, title string) []string {
	return []string{"pr", "edit", url, "--title", title, "--body-file", "-"}
}

// PRTitleOf reads the --title value of a gh argv ("" when there is none).
func PRTitleOf(argv []string) string {
	for i, a := range argv {
		if a == "--title" && i+1 < len(argv) {
			return argv[i+1]
		}
	}
	return ""
}

// ownOpenPR is the open PR of the task's own branch in its own repo ("" when none). A URL that is not a pull request of
// repo is refused, so the edit can never reach another repo's PR.
func (r *Runner) ownOpenPR(repo, branch string) (string, error) {
	rc, out, _ := r.listOpenPR(repo, branch)
	url := strings.TrimSpace(out)
	if rc != 0 || url == "" {
		return "", nil
	}
	if !strings.HasPrefix(strings.ToLower(url), strings.ToLower("https://github.com/"+repo+"/pull/")) || strings.ContainsAny(url, " \t\n") {
		return "", fmt.Errorf("%w: the open PR %q is not a pull request of %s: not editing it", ErrRefused, url, repo)
	}
	return url, nil
}

// testsDropped is the gate's `Tests removed:` input: the branch has fewer tests than its merge base. False when the
// counts cannot be read.
func (r *Runner) testsDropped(git func(string, ...string) (int, string, string), cwd, base string) bool {
	rc, mb, _ := git(cwd, "merge-base", "HEAD", "origin/"+base)
	mb = strings.TrimSpace(mb)
	if rc != 0 || !commitRe.MatchString(mb) {
		return false
	}
	count := func(ref string) int {
		rc, out, _ := git(cwd, "grep", "-h", "-E", testDefRe, ref, "--", "tests")
		if rc != 0 && rc != 1 {
			return -1
		}
		if out == "" {
			return 0
		}
		return len(strings.Split(out, "\n"))
	}
	b, h := count(mb), count("HEAD")
	return b >= 0 && h >= 0 && h < b
}

// publicTextRepo: the repo is in public_text_repos. A list that cannot be read or holds a bad entry (stored by
// another writer than `hivemill config`) is an error, never "not listed".
func (r *Runner) publicTextRepo(repo string) (bool, error) {
	list, err := r.Store.FactoryCfgErr("public_text_repos")
	if err != nil {
		return false, fmt.Errorf("cannot read public_text_repos: %w", err)
	}
	want, ok := repoEntry(repo) // as strict as a list entry: a longer path must not read as another repo
	if !ok {
		return false, fmt.Errorf("repo %q is not OWNER/NAME, so public_text_repos cannot be checked", repo)
	}
	listed := false
	for _, x := range strings.Split(list, ",") {
		if strings.TrimSpace(x) == "" {
			continue
		}
		s, ok := repoEntry(x)
		if !ok {
			return false, fmt.Errorf("public_text_repos: %q is not OWNER/NAME (the owner fixes it with `hivemill config public_text_repos OWNER/NAME,...`)", strings.TrimSpace(x))
		}
		listed = listed || s == want
	}
	return listed, nil
}

// prTextHits runs the public-text guard on the title, body and branch; "" = clean. A guard that cannot decide (no
// terms, any error) refuses.
func (r *Runner) prTextHits(title, body, branch string) string {
	args := []string{}
	if terms := r.Store.FactoryCfg("scrub_terms_file"); terms != "" {
		args = append(args, "--terms-file", terms)
	}
	var out, errb bytes.Buffer
	rc := guard.CIPublicTextGuardMain(append(args, "text", "-"), strings.NewReader(title+"\n"+body+"\n"+branch), &out, &errb)
	if rc != 0 {
		return fmt.Sprintf("exit %d: %s", rc, lastLines(strings.TrimSpace(out.String()+"\n"+errb.String()), 4))
	}
	return ""
}

// prReady marks a draft PR ready for review (`gh pr ready`), the runner's form of `hivemill pr ready`.
func prReady(t Tools, url string) error {
	if url == "" {
		return fmt.Errorf("the run has no PR")
	}
	if rc, _, errs := t.GH("", "pr", "ready", url); rc != 0 {
		return fmt.Errorf("gh pr ready %s: exit %d: %s", url, rc, firstLine(errs))
	}
	return nil
}

// prOpenedByRun reports whether the factory opened the run's PR for this run: its head branch is the run branch
// factory/<task> in the repo itself, and either the runner opened it (a revert run) or a session of the task opened it
// with `hivemill pr create` (its pr-create event) since the run was dispatched. A PR anyone else opened is not.
func (r *Runner) prOpenedByRun(run *Run, pr *PR) bool {
	if pr == nil || run.Branch == "" || !strings.HasPrefix(run.Branch, "factory/") ||
		!ownedContinuationPR(pr, run.Repo, run.Branch) {
		return false
	}
	if run.Kind == "revert" {
		return true // revertMerge opens the PR itself
	}
	s, ok := r.Store.(*SQLite)
	if !ok {
		return false
	}
	since, err := time.Parse(time.RFC3339, run.Dispatched)
	if err != nil {
		return false
	}
	rows, err := s.db.Query(`SELECT ts, COALESCE(actor,''), COALESCE(detail,'') FROM events
		WHERE entity='task' AND entity_id=? AND action='pr-create' ORDER BY id DESC`, run.Task)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var ts, actor, detail string
		if rows.Scan(&ts, &actor, &detail) != nil {
			return false
		}
		repo, branch, _ := strings.Cut(detail, " ")
		at, err := time.Parse(time.RFC3339, ts)
		if err == nil && !at.Before(since) && actor != "" && actor != "owner" && strings.EqualFold(repo, run.Repo) && branch == run.Branch {
			return true
		}
	}
	return false
}
