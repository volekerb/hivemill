package hm

// Build drift (G-094 step 6): how far this runner, its clone-mode session machines and its peers are behind main.
// `hivemill health` prints one line per runner and machine; OwnerChecks raises build_behind past update_behind_max
// commits or update_behind_hours hours. Behind is counted against this home's origin/main as the last `hivemill update`
// (or `update --check`) fetched it: no fetch here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BuildState is one runner's build against origin/main.
type BuildState struct {
	Kind      string // runner | machine | peer
	Label     string
	Commit    string // the commit it runs ("" = unknown); "dev" for a build that carries none
	HasRecord bool   // its build.json exists: `hivemill update` installed it (a peer: unknown, false)
	Behind    int    // main commits not installed; -1 = unknown
	Oldest    time.Duration
	Err       string // why Behind is unknown
	NoSource  bool   // the runner's install source has no remote for the hivemill repo: it cannot see newer builds
	Down      bool   // a peer that did not answer: kept for the alert, not printed
	Broken    bool   // a machine whose hivemill printed no commit or is a modified build: alerted, not compared
	Unread    bool   // its build could not be read now (ssh failed, peer down), as against read and not comparable
	URL       string // a peer's address
	Machine   string // a session machine's name
}

// Dev reports a build without a commit: reported, never alerted.
func (b BuildState) Dev() bool { return b.Commit == "dev" }

// selfVersion is a test seam: the commit this binary was built from, versionModified for a build from a dirty tree.
var selfVersion = func() string {
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			if s.Key == "vcs.modified" && s.Value == "true" {
				return versionModified
			}
		}
	}
	return buildVersion()
}

// buildCommitRe is a commit id a peer or machine may report; anything else never reaches git.
var buildCommitRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

const buildLogRef = "origin/main"

// suNoSourceLine is the health text of a runner whose update source does not track main.
func suNoSourceLine(why string) string {
	return "update source not tracking main: " + why + "; fix: " + suSourceFix
}

// mainBehind is how many origin/main commits commit lacks, and the age of the oldest of them.
func (r *Runner) mainBehind(commit string, now time.Time) (int, time.Duration, error) {
	if !buildCommitRe.MatchString(commit) {
		return -1, 0, fmt.Errorf("commit %q is not a commit id", truncate(commit, 40))
	}
	home := r.Env.Home
	ref := buildLogRef
	if remote, _, err := r.suSource(); err == nil {
		ref = remote + "/main"
	}
	if rc, _, _ := r.Tools.Git(home, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); rc != 0 {
		return -1, 0, fmt.Errorf("this home has no %s (run hivemill update --check)", ref)
	}
	if rc, _, _ := r.Tools.Git(home, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); rc != 0 {
		return -1, 0, fmt.Errorf("commit %s is not in this home (run hivemill update --check)", short(commit))
	}
	rc, out, errs := r.Tools.Git(home, "log", "--first-parent", "--format=%ct", commit+".."+ref)
	if rc != 0 {
		return -1, 0, fmt.Errorf("git log: exit %d: %s", rc, firstLine(errs))
	}
	n, oldest := 0, int64(0)
	for _, l := range strings.Fields(out) {
		ct, err := strconv.ParseInt(l, 10, 64)
		if err != nil {
			return -1, 0, fmt.Errorf("git log: unreadable commit time %q", truncate(l, 40))
		}
		n++
		if oldest == 0 || ct < oldest {
			oldest = ct
		}
	}
	if n == 0 {
		return 0, 0, nil
	}
	return n, max(0, now.Sub(time.Unix(oldest, 0))), nil
}

// fill sets Behind, Oldest and Err of b from its Commit.
func (r *Runner) fill(b *BuildState, now time.Time) {
	b.Behind = -1
	switch {
	case b.Dev():
		b.Err = "dev build: no commit to compare"
	case b.Commit == "":
		if b.Err == "" {
			b.Err = "commit unknown"
		}
	default:
		n, age, err := r.mainBehind(b.Commit, now)
		if err != nil {
			b.Err = err.Error()
			return
		}
		b.Behind, b.Oldest = n, age
	}
}

// parseBuildRecord parses a build.json ("" = none).
func parseBuildRecord(s string) (BuildRecord, bool) {
	var rec BuildRecord
	if strings.TrimSpace(s) == "" || json.Unmarshal([]byte(s), &rec) != nil || !shaRe.MatchString(rec.Installed) {
		return BuildRecord{}, false
	}
	return rec, true
}

// installedCommit is the commit a runner runs: its build.json's when that is the binary's commit or the binary carries
// none, else the binary's own (a binary put in place another way leaves build.json stale).
func installedCommit(rec BuildRecord, has bool, binary string) string {
	switch {
	case binary == versionModified || binary == versionMissing:
		return ""
	case has && (binary == "" || binary == "dev" || binary == "unknown" || strings.HasPrefix(rec.Installed, binary)):
		return rec.Installed
	case binary == "unknown":
		return ""
	}
	return binary
}

// SelfBuild is this runner's build.
func (r *Runner) SelfBuild(now time.Time) BuildState {
	b := BuildState{Kind: "runner", Label: or(strings.TrimSpace(r.Store.Cfg("obs_label")), "this runner")}
	raw, _ := os.ReadFile(filepath.Join(r.Env.StateDir(), "build.json"))
	rec, has := parseBuildRecord(string(raw))
	b.HasRecord = has
	v := selfVersion()
	if v == versionModified {
		b.Err = "this hivemill is a modified build"
	}
	b.Commit = installedCommit(rec, has, v)
	if _, _, err := r.suSource(); v != versionModified && errors.Is(err, errSuNoSource) {
		b.Behind, b.NoSource = -1, true
		b.Err = suNoSourceLine(strings.TrimPrefix(err.Error(), errSuNoSource.Error()+": "))
		return b
	}
	r.fill(&b, now)
	return b
}

// cloneMachines are the session_machines in clone mode.
func (r *Runner) cloneMachines() []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range csv(r.Store.Cfg("session_machines")) {
		if !seen[m] && validMachine(m) && r.cloneMode(m) {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// MachineBuilds reads the build.json and `hivemill --version` of every clone-mode session machine over ssh.
func (r *Runner) MachineBuilds(now time.Time) []BuildState {
	labels := MachineLabels(r.Store.Cfg("obs_machine_labels"))
	machines := r.cloneMachines()
	type read struct {
		res string
		err error
	}
	reads := make([]read, len(machines))
	rec := path.Join("hivemill", "state", "hivemill", "build.json")
	script := fmt.Sprintf(`cat "$HOME"/%s 2>/dev/null; echo; echo ---hivemill-version---; "$HOME"/.local/bin/hivemill --version || true`, rec)
	// One ssh round per machine, all at once: health is the dead-man check and must not wait machine after machine.
	var wg sync.WaitGroup
	for i, m := range machines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := r.rshOK(m, "", 15*time.Second, script)
			reads[i] = read{res, err}
		}()
	}
	wg.Wait()
	var out []BuildState
	for i, m := range machines {
		b := BuildState{Kind: "machine", Label: oneLineText(or(labels[m], m), 80), Machine: m}
		if err := reads[i].err; err != nil {
			b.Err = oneLineText(err.Error(), 200)
			b.Behind = -1
			b.Unread = true
			out = append(out, b)
			continue
		}
		js, ver, _ := strings.Cut(reads[i].res, "---hivemill-version---")
		record, has := parseBuildRecord(js)
		b.HasRecord = has
		v := versionCommit(ver)
		switch v {
		case versionModified:
			b.Err, b.Broken = "its hivemill is a modified build", true
		case versionMissing:
			b.Err, b.Broken = "its hivemill --version printed no commit", true
		}
		b.Commit = oneLineText(installedCommit(record, has, v), 64)
		r.fill(&b, now)
		out = append(out, b)
	}
	return out
}

// versionCommit sentinels: a binary that is a modified build, and one that printed no commit (missing or broken).
// Neither runs the commit its build.json names.
const (
	versionModified = "modified"
	versionMissing  = "missing"
)

// versionCommit is the commit of a `hivemill --version` line: versionMissing when it has none, versionModified for a
// modified build, "unknown" when the build carries none.
func versionCommit(v string) string {
	i := strings.Index(v, "(git ")
	if i < 0 {
		return versionMissing
	}
	head, rest, _ := strings.Cut(v[i+5:], ")")
	f := strings.Fields(head)
	if len(f) != 1 {
		return versionMissing
	}
	if strings.HasPrefix(strings.TrimSpace(rest), "modified") {
		return versionModified
	}
	if f[0] == "unknown" {
		return "unknown"
	}
	return f[0]
}

// PeerBuild is a peer's build from the version its obs summary reports.
func (r *Runner) PeerBuild(label, version string, now time.Time) BuildState {
	b := BuildState{Kind: "peer", Label: label, Commit: oneLineText(version, 64)}
	if b.Commit == "" {
		b.Commit = "dev"
	}
	r.fill(&b, now)
	return b
}

// peerRows fetches the obs_peers' summaries (network only, so it runs beside the machine reads).
func (r *Runner) peerRows() []HubRow {
	peers, err := ParsePeers(r.Store.Cfg("obs_peers"))
	if err != nil || len(peers) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return BuildHubPage(NewHub(peers).Factories(ctx, nil)).Rows
}

// peerBuilds are the builds of the obs_peers; one that did not answer is Down.
func (r *Runner) peerBuilds(rows []HubRow, now time.Time) []BuildState {
	var out []BuildState
	for _, row := range rows {
		label := oneLineText(row.Label, 80)
		if row.Error != "" || row.Summary == nil {
			out = append(out, BuildState{Kind: "peer", Label: label, URL: row.URL, Behind: -1, Down: true, Unread: true, Err: "unreachable"})
			continue
		}
		b := r.PeerBuild(label, row.Summary.Runner.Version, now)
		b.URL = row.URL
		out = append(out, b)
	}
	return out
}

// oneLineText keeps another machine's text to one printable line.
func oneLineText(s string, n int) string {
	s = strings.Map(func(c rune) rune {
		if c < 0x20 || c == 0x7f {
			return ' '
		}
		return c
	}, s)
	return truncate(strings.Join(strings.Fields(s), " "), n)
}

// Line is one build as health prints it.
func (b BuildState) Line() string {
	what := b.Kind + " " + b.Label
	commit := short(b.Commit)
	if b.Commit == "" {
		commit = "unknown"
	}
	line := fmt.Sprintf("build: %s at %s", what, commit)
	if b.NoSource {
		return line + ", " + b.Err
	}
	if b.Behind < 0 {
		return line + ", behind main unknown: " + b.Err
	}
	if b.Behind == 0 {
		return line + ", up to date with origin/main"
	}
	return line + fmt.Sprintf(", %d commits behind origin/main, oldest not installed %s old", b.Behind, b.Oldest.Round(time.Minute))
}

// buildMemo keeps the last BuildStates, so health's lines and its checks at the same now share one ssh round and one
// peer fetch.
var buildMemo struct {
	sync.Mutex
	r      *Runner
	now    time.Time
	states []BuildState
}

// BuildStates are this runner, each clone-mode session machine and each reachable peer, in that order.
func (r *Runner) BuildStates(now time.Time) []BuildState {
	buildMemo.Lock()
	defer buildMemo.Unlock()
	if buildMemo.r == r && buildMemo.now.Equal(now) {
		return buildMemo.states
	}
	rows := make(chan []HubRow, 1)
	go func() { rows <- r.peerRows() }()
	all := append([]BuildState{r.SelfBuild(now)}, r.MachineBuilds(now)...)
	all = append(all, r.peerBuilds(<-rows, now)...)
	buildMemo.r, buildMemo.now, buildMemo.states = r, now, all
	return all
}

// HealthBuildLines are health's build lines: this runner, each clone-mode session machine, each reachable peer.
func (r *Runner) HealthBuildLines(now time.Time) []string {
	var out []string
	for _, b := range r.BuildStates(now) {
		if b.Down {
			continue
		}
		out = append(out, b.Line())
	}
	if s := r.staleFetch(now); s != "" {
		out = append(out, "build: "+s)
	}
	return out
}

// buildStep is what a runner past the limit needs.
func buildStep(b BuildState) string {
	where := "on that runner"
	if b.Kind == "machine" {
		where = "on machine " + b.Machine
	}
	return where + " run hivemill update once by hand if its build predates the update command, otherwise read its update log (hivemill update --check)"
}

// behindLimit says why b is past update_behind_max or update_behind_hours ("" = within both, or unknown).
func (r *Runner) behindLimit(b BuildState) string {
	if b.Dev() || b.Behind <= 0 {
		return ""
	}
	maxN, hours := cfgInt(r.Store, "update_behind_max"), cfgInt(r.Store, "update_behind_hours")
	var why []string
	if maxN > 0 && b.Behind > maxN {
		why = append(why, fmt.Sprintf("%d commits behind (update_behind_max %d)", b.Behind, maxN))
	}
	if hours > 0 && b.Oldest > time.Duration(hours)*time.Hour {
		why = append(why, fmt.Sprintf("oldest main commit not installed is %s old (update_behind_hours %d)", b.Oldest.Round(time.Minute), hours))
	}
	return strings.Join(why, ", ")
}

// buildBehindCheck is the build_behind owner check over this runner, its clone-mode machines and reachable peers.
func (r *Runner) buildBehindCheck(now time.Time) *OwnerAlert {
	_, open := r.openBuildRef()
	// a stale fetch is a health line, not an alert: nothing runs update on a schedule, so it would never clear
	return r.buildBehindAlert(r.BuildStates(now), "", open)
}

const buildRefPrefix = "build behind main: "

// openBuildRef is the open build_behind alert's ref and the runners it names, one "<kind> <key> at <commit>" each.
func (r *Runner) openBuildRef() (string, []string) {
	s, err := r.sq()
	if err != nil {
		return "", nil
	}
	var ref string
	if s.db.QueryRow(`SELECT ref FROM owner_alert_feed WHERE kind='build_behind' AND closed IS NULL ORDER BY rowid DESC LIMIT 1`).Scan(&ref) != nil {
		return "", nil
	}
	rest, ok := strings.CutPrefix(ref, buildRefPrefix)
	if !ok || rest == "" {
		return "", nil
	}
	return ref, strings.Split(rest, "; ")
}

// staleFetch says when this home's origin/main was last fetched longer than update_behind_hours ago ("" = recently,
// limit off, or never fetched): every behind count is then measured against an old main.
func (r *Runner) staleFetch(now time.Time) string {
	hours := cfgInt(r.Store, "update_behind_hours")
	if hours <= 0 {
		return ""
	}
	rc, out, _ := r.Tools.Git(r.Env.Home, "rev-parse", "--path-format=absolute", "--git-path", "FETCH_HEAD")
	if rc != 0 || strings.TrimSpace(out) == "" {
		return ""
	}
	st, err := os.Stat(strings.TrimSpace(out))
	if err != nil {
		return ""
	}
	if age := now.Sub(st.ModTime()); age > time.Duration(hours)*time.Hour {
		return fmt.Sprintf("this home last fetched origin/main %s ago (update_behind_hours %d), so behind counts are stale; read the update log: hivemill update --check", age.Round(time.Minute), hours)
	}
	return ""
}

// key is what names b in the alert's ref: a peer's address (a peer that does not answer has no runner label) and a
// machine's name (labels may repeat), with no "; " that would split the ref.
func (b BuildState) key() string {
	k := b.Label
	switch {
	case b.Kind == "peer" && b.URL != "":
		k = b.URL
	case b.Kind == "machine" && b.Machine != "":
		k = b.Machine
	}
	return strings.ReplaceAll(k, ";", "%3B")
}

// buildBehindAlert names each runner past a limit. A runner the open alert names that cannot be read now (ssh failed,
// peer down) stays in it as it was, so a short outage does not close the alert. The ref holds no count, and
// narrowBuildRef keeps a ref with fewer runners from sending it again.
func (r *Runner) buildBehindAlert(all []BuildState, stale string, open []string) *OwnerAlert {
	var refs, lines, dev []string
	for _, b := range all {
		if b.Dev() {
			if b.Kind == "peer" {
				dev = append(dev, b.Label)
			}
			continue
		}
		if b.NoSource { // once, with the one step that fixes it
			refs = append(refs, fmt.Sprintf("%s %s at none", b.Kind, b.key()))
			lines = append(lines, fmt.Sprintf("  %s %s: %s", b.Kind, b.Label, b.Err))
			continue
		}
		if b.Broken {
			refs = append(refs, fmt.Sprintf("%s %s at none", b.Kind, b.key()))
			lines = append(lines, fmt.Sprintf("  %s %s: %s; %s", b.Kind, b.Label, b.Err, buildStep(b)))
			continue
		}
		if b.Behind < 0 {
			if !b.Unread {
				continue // read, but not comparable (say a commit this home has not fetched): not "last seen" behind
			}
			for _, o := range open {
				if strings.HasPrefix(o, b.Kind+" "+b.key()+" at ") {
					refs = append(refs, o)
					lines = append(lines, fmt.Sprintf("  %s: cannot be read now (%s), last seen past the limit; %s", o, b.Err, buildStep(b)))
					break
				}
			}
			continue
		}
		why := r.behindLimit(b)
		if why == "" {
			continue
		}
		refs = append(refs, fmt.Sprintf("%s %s at %.8s", b.Kind, b.key(), b.Commit))
		lines = append(lines, fmt.Sprintf("  %s %s at %s: %s; %s", b.Kind, b.Label, short(b.Commit), why, buildStep(b)))
	}
	if stale != "" {
		refs = append(refs, "origin/main fetch")
		lines = append(lines, "  "+stale)
	}
	if len(refs) == 0 {
		return nil
	}
	text := fmt.Sprintf("%d runner build(s) behind main:\n%s", len(refs), strings.Join(lines, "\n"))
	if len(dev) > 0 {
		text += "\n  dev build, not checked: " + strings.Join(dev, ", ")
	}
	return &OwnerAlert{Kind: "build_behind", Ref: truncate(buildRefPrefix+strings.Join(refs, "; "), 1500), Text: text}
}

// subset reports whether every one of a is in b.
func subset(a, b []string) bool {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	for _, x := range a {
		if !in[x] {
			return false
		}
	}
	return true
}

// narrowBuildRef rewrites the open build_behind row's ref to ref when ref names no runner the open one does not: a
// runner catching up narrows the alert without sending it again, and the ref keeps naming only runners still behind.
func (s *SQLite) narrowBuildRef(ref string) error {
	var id int64
	var open string
	if s.db.QueryRow(`SELECT id, ref FROM owner_alert_feed WHERE kind='build_behind' AND closed IS NULL ORDER BY id DESC LIMIT 1`).Scan(&id, &open) != nil {
		return nil
	}
	have, ok := strings.CutPrefix(open, buildRefPrefix)
	want, ok2 := strings.CutPrefix(ref, buildRefPrefix)
	if !ok || !ok2 || open == ref || !subset(strings.Split(want, "; "), strings.Split(have, "; ")) {
		return nil
	}
	_, err := s.db.Exec(`UPDATE owner_alert_feed SET ref=? WHERE id=?`, ref, id)
	return err
}
