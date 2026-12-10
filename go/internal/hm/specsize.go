package hm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"factory/go/internal/shlex"
)

func init() {
	// the size rules of the spec gate (owner 2026-12-09): tasks with many criteria, most of them manual:, cost 3 to 9
	// times more and failed on budget, so filing refuses them and the planner splits them
	Defaults["spec_max_criteria"] = "6" // a task filed with more criteria is refused; off or 0 = no limit
	Defaults["spec_max_files"] = "6"    // a task whose spec FILES: line lists more paths is refused; off or 0 = no limit
	Defaults["spec_manual_rule"] = "on" // on: a task filed with more manual: criteria than cmd:/test:/flow: ones is refused; off = no rule
}

// SizeProblems are the size rules of the spec gate for a task being filed or having its spec or criteria changed (task
// add, task update of the spec or criteria or a draft promoted, upstream add) and for task lint and show. They are cost
// rules, like the whole-module proof rule: dispatch and retry never apply them, so a task filed before them still runs.
func SizeProblems(spec, acceptance string, cfg func(string) string) []string {
	crit := Criteria(acceptance)
	var probs []string
	if limit := specLimit(cfg("spec_max_criteria"), "spec_max_criteria"); limit > 0 && len(crit) > limit {
		probs = append(probs, fmt.Sprintf("task has %d criteria, over spec_max_criteria %d: split it into smaller tasks", len(crit), limit))
	}
	probs = append(probs, FileCountProblems(spec, cfg)...)
	probs = append(probs, specProofProblems(crit, liveProofEnv)...)
	if strings.TrimSpace(cfg("spec_manual_rule")) != "off" {
		manual, auto := 0, 0
		for _, c := range crit {
			switch c.Kind {
			case "manual":
				manual++
			case "cmd", "test", "flow":
				auto++
			}
		}
		if manual > auto {
			probs = append(probs, fmt.Sprintf("task has %d manual: criteria and %d automatic (cmd:/test:/flow:) ones, "+
				"over spec_manual_rule (manual: criteria must not outnumber automatic ones): split it into smaller tasks, "+
				"or turn manual checks into cmd:/test:/flow: proofs", manual, auto))
		}
		probs = append(probs, UnprovableManualProblems(crit)...)
	}
	return probs
}

// OwnerCheckedMarker starts a manual: proof the filer keeps for the owner to check at merge on purpose
// (manual: [owner-checked at merge] why); UnprovableManualProblems lets it through.
const OwnerCheckedMarker = "[owner-checked at merge]"

var (
	// a head a review is bound to ("the final head"); headline, header and heading are no head
	unprovHeadRe   = regexp.MustCompile(`\bhead\b`)
	unprovReviewRe = regexp.MustCompile(`\b(?:review\w*|visual\w*|compar\w*|parity|qa|screenshots?|captur\w*)\b`)
	// the owner confirms, approves, signs off or verifies something, or something is confirmed by the owner
	unprovOwnerRe = regexp.MustCompile(`\bowner(?:'s)?\b[^.;]{0,40}?\b(?:confirm\w*|approv\w*|signs? off|sign-off|verif\w*)` +
		`|\b(?:confirm\w*|approv\w*|signed off|verified)\b[^.;]{0,30}?\bby the owner\b`)
	// a capture made by hand: screenshots, recordings, screens at a width, screens next to a design reference, or
	// states the PR body shows
	unprovCaptureRe = regexp.MustCompile(`\b(?:screenshots?|screen ?shots?|screen recordings?|recordings?|captures?|captured|capturing)\b` +
		`|\b\d{3,4} ?px\b|\bnext to (?:the |its |each )?(?:matching |approved )?(?:packet|prototype|design|reference)` +
		`|\bside by side\b|\bpr (?:body|comment) (?:shows|lists|links)\b`)
)

// UnprovableManualProblems refuses, at filing, each manual: criterion that asks for something no worker can prove: an
// independent or visual review bound to one head (stale on every new head), an owner confirmation, or a manual
// capture. The refusal names the automated proof to write instead. A criterion the filer marks
// `manual: [owner-checked at merge] ...` on purpose passes, and so does an `[external]` handoff, which an outside
// reviewer releases on the exact head (hivemill run handoff). cmd:, test: and flow: criteria are proofs and pass.
func UnprovableManualProblems(crit []Criterion) []string {
	var probs []string
	for _, c := range crit {
		if c.Kind != "manual" {
			continue
		}
		proof := strings.ToLower(strings.TrimSpace(c.Proof))
		if strings.HasPrefix(proof, "[owner-checked") || externalCriterion(c) {
			continue
		}
		text := strings.ToLower(c.Text)
		var what, instead string
		switch {
		case unprovHeadRe.MatchString(text) && unprovReviewRe.MatchString(text):
			what = "a review tied to one head, which goes stale on every new head"
			instead = "write it as flow:<flow that drives each screen and compares it with its reference> or " +
				"test:<snapshot or parity test>, which the gate reruns on every head"
		case unprovOwnerRe.MatchString(text):
			what = "an owner confirmation"
			instead = "write what the owner would confirm as cmd:<the build or test command> => exit 0 or test:<test name>"
		case unprovCaptureRe.MatchString(text):
			what = "a manual capture"
			instead = "write it as flow:<flow that captures the screens> or test:<snapshot test>, or check committed " +
				"captures with cmd:<command> => exit 0"
		default:
			continue
		}
		probs = append(probs, fmt.Sprintf("criterion %d: manual: asks for %s, which no worker can prove: %s; "+
			"only if the owner checks it at merge on purpose, write manual: %s <why>", c.ID, what, instead, OwnerCheckedMarker))
	}
	return probs
}

// FileCountProblems is the spec_max_files rule of SizeProblems; task update of a filed task's spec applies it alone.
func FileCountProblems(spec string, cfg func(string) string) []string {
	if limit := specLimit(cfg("spec_max_files"), "spec_max_files"); limit > 0 {
		if n := SpecFileCount(spec); n > limit {
			return []string{fmt.Sprintf("task spec FILES: line lists %d paths, over spec_max_files %d: split it into smaller tasks", n, limit)}
		}
	}
	return nil
}

// SpecFiles are the distinct paths the spec's FILES: lines declare, read as DeclaredScope reads them (a directory is
// one path; every FILES: line counts; negated clauses such as "No roles/ change" do not); none when the spec has no
// FILES: line. Dotted prose ("e.g.", "v1.2") is no path.
func SpecFiles(spec string) map[string]bool {
	seen := map[string]bool{}
	for _, f := range DeclaredScope(&Task{Spec: spec}).Files {
		if fileLike(f) {
			seen[strings.TrimSuffix(f, "/")] = true
		}
	}
	return seen
}

// SpecFileCount is the number of SpecFiles.
func SpecFileCount(spec string) int { return len(SpecFiles(spec)) }

// AddedFileProblems is the spec_max_files rule for a spec edit of a filed task: the new spec is refused only when it
// names a path the old one did not and is over the limit, so a task filed before the rule keeps its other spec edits.
func AddedFileProblems(oldSpec, newSpec string, cfg func(string) string) []string {
	old := SpecFiles(oldSpec)
	for f := range SpecFiles(newSpec) {
		if !old[f] {
			return FileCountProblems(newSpec, cfg)
		}
	}
	return nil
}

// proseAbbrev are dotted words of prose that the scope tokenizer reads as names.
var proseAbbrev = map[string]bool{"e.g": true, "i.e": true, "a.k.a": true, "n.b": true, "cf": true, "etc": true, "vs": true}

// fileLike reports a FILES: token that names a path: one with a slash, or a dotted name whose extension holds a letter
// or a glob and that is no prose abbreviation (a.go, *.c and x.h, not e.g, i.e or v1.2).
func fileLike(tok string) bool {
	if strings.Contains(tok, "/") {
		return true
	}
	tok = strings.Trim(tok, ".")
	if proseAbbrev[strings.ToLower(tok)] {
		return false
	}
	parts := strings.Split(tok, ".")
	ext := parts[len(parts)-1]
	return len(parts) >= 2 && (strings.ContainsFunc(ext, unicode.IsLetter) || strings.Contains(ext, "*"))
}

// specLimit is a size limit read from config key: 0 = none (off, 0 or empty); a value that is no number is the default.
func specLimit(v, key string) int {
	v = strings.TrimSpace(v)
	if v == "" || v == "off" || v == "0" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		n, _ = strconv.Atoi(Defaults[key])
	}
	return n
}

// proofEnv is what a proof's first program is looked up in: lookPath is the PATH search and repoHas tells whether a
// relative path exists in the project repo at its default branch (nil = unknown here, so such a path is not checked).
// Tests inject both; SizeProblems uses the live host PATH. It has no project repo (the caller of task add and lint
// checks relative paths in ProofProgramProblems with the repo), so repoHas is nil there and such a path is not checked.
type proofEnv struct {
	lookPath func(string) error
	repoHas  func(path string) bool
}

var liveProofEnv = proofEnv{lookPath: func(n string) error { _, err := exec.LookPath(n); return err }}

// proseProofRe is a proof that starts as a sentence: a capitalised word, then a lower-case English word.
var proseProofRe = regexp.MustCompile(`^[A-Z][a-z]+\s+[a-z]+\b`)

// specProofProblems is the proof-program rule of the spec gate, a filing rule like the size rules (dispatch and retry
// never apply it, so a task filed before it still runs): the first program word of each cmd: and test: proof, after
// leading NAME=value assignments, must be a shell builtin or keyword, a program on PATH, a path that exists in the
// project repo or a ~/ path that exists. A proof that starts as prose is refused. A one-word test: proof is a test
// name or file, not a command, and is left to the test rules.
func specProofProblems(crit []Criterion, env proofEnv) []string {
	var probs []string
	for _, c := range crit {
		if (c.Kind != "cmd" && c.Kind != "test") || c.Proof == "" {
			continue
		}
		w, ok := firstProofWord(c.Proof)
		if !ok || slices.Contains(shellWords, w) || proofWordResolves(w, env) {
			continue
		}
		if c.Kind == "test" && len(strings.Fields(c.Proof)) == 1 {
			continue // a bare test name or file, not a command
		}
		if proseProofRe.MatchString(c.Proof) {
			probs = append(probs, fmt.Sprintf("criterion %d: %s: proof starts as prose: write the exact command", c.ID, c.Kind))
		} else if c.Kind == "test" && len(strings.Fields(c.Proof)) == 2 && assignRe.MatchString(strings.Fields(c.Proof)[0]) {
			continue // NAME=value TestName
		} else {
			probs = append(probs, fmt.Sprintf("criterion %d: %s: program %q is no shell builtin, program on PATH or existing path: "+
				"write the exact command", c.ID, c.Kind, truncate(w, 60)))
		}
	}
	return probs
}

// firstProofWord is the first program word of a proof, past leading NAME=value assignments, `!`, `{` and subshell
// openers; ok is false when only the shell can tell (PATH=, $(...), arithmetic, a redirect) or there is none.
func firstProofWord(proof string) (string, bool) {
	words, err := shlex.Script(proof)
	if err != nil {
		words = strings.Fields(proof)
	}
	for _, w := range words {
		switch {
		case w == "!" || w == "{" || w != "" && strings.Trim(w, "();&|") == "":
		case assignRe.MatchString(w):
			if strings.ContainsAny(w, "`$") || strings.HasPrefix(w, "PATH=") || strings.HasPrefix(w, "PATH+=") {
				return "", false
			}
		case strings.HasPrefix(w, "((") || strings.ContainsAny(w, "<>"):
			return "", false
		default:
			return w, true
		}
	}
	return "", false
}

func proofWordResolves(w string, env proofEnv) bool {
	switch {
	case strings.ContainsAny(w, "$`()<>"):
		return true // only the shell can tell
	case strings.HasPrefix(w, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return true
		}
		_, err = os.Stat(filepath.Join(home, w[2:]))
		return err == nil
	case filepath.IsAbs(w):
		_, err := os.Stat(w)
		return err == nil
	case strings.Contains(w, "/"):
		return env.repoHas == nil || env.repoHas(strings.TrimPrefix(w, "./"))
	}
	return env.lookPath(w) == nil
}
