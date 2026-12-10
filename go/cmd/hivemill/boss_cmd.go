package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"factory/go/internal/hm"
)

// The boss chat (docs/hivemill-planner.md#boss-chat): `boss start|stop|status`, the boss's hooks `boss hook`
// (UserPromptSubmit) and `boss guard` (PreToolUse), `brief`, and the owner-words check of a boss command.

func cmdBoss(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill boss start|stop|status"
	if len(args) != 1 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "start":
		err = r.BossStart()
	case "stop":
		err = r.BossStop()
	case "status":
		err = r.BossStatus()
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

// cmdBossGuard is the boss's PreToolUse hook. It needs no DB and fails closed: exit 2 blocks the tool call.
func cmdBossGuard(stdin io.Reader, stderr io.Writer) int {
	if why := hm.BossGuard(stdin); why != "" {
		fmt.Fprintln(stderr, "hivemill boss guard:", why)
		return 2
	}
	return 0
}

// cmdBrief is `hivemill brief [--since-cursor]`: the factory at a glance, or (with --since-cursor) only what changed
// since the last cursor read, which moves the cursor (the boss hook reads it the same way). The whole brief prints every
// line: it is where the capped hook text sends the reader for the lines it cut ("+N more").
func cmdBrief(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 0:
		fmt.Fprintln(stdout, strings.Join(r.Brief(time.Now()), "\n"))
	case len(args) == 1 && args[0] == "--since-cursor":
		fmt.Fprintln(stdout, r.BriefDelta(time.Now()))
	default:
		fmt.Fprintln(stderr, "usage: hivemill brief [--since-cursor]")
		return 2
	}
	return 0
}

// takeOwnerWords removes `--owner-words TEXT` (or `--owner-words=TEXT`) from args, wherever it is.
func takeOwnerWords(args []string) (string, []string, error) {
	var out []string
	words, seen := "", false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, eq := strings.CutPrefix(a, "--owner-words=")
		if a != "--owner-words" && !eq {
			out = append(out, a)
			continue
		}
		if seen {
			return "", nil, fmt.Errorf("--owner-words given twice")
		}
		seen = true
		if !eq {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("--owner-words needs the owner's exact words")
			}
			v = args[i+1]
			i++
		}
		words = v
	}
	return words, out, nil
}

// takeBossReason removes `--reason TEXT` (or `--reason=TEXT`) from a merge, config, task budget, task update, project
// checks or gate retry command, wherever it is, into r.BossReason: the reason of a decision the boss takes on its own (bossDecides).
// Other commands keep their own --reason (lesson reopen).
func takeBossReason(r *hm.Runner, args []string) ([]string, error) {
	sub := func(c, s string) bool { return len(args) > 1 && args[0] == c && args[1] == s }
	if len(args) == 0 || !(args[0] == "merge" || args[0] == "config" || sub("task", "budget") || sub("task", "update") || sub("project", "checks") || sub("gate", "retry")) {
		return args, nil
	}
	var out []string
	seen := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v, eq := strings.CutPrefix(a, "--reason=")
		if a != "--reason" && !eq {
			out = append(out, a)
			continue
		}
		if seen {
			return nil, fmt.Errorf("--reason given twice")
		}
		seen = true
		if !eq {
			if i+1 >= len(args) {
				return nil, fmt.Errorf("--reason needs the decision's reason")
			}
			v = args[i+1]
			i++
		}
		r.BossReason = strings.TrimSpace(v)
	}
	return out, nil
}

// bossDecides says whether the boss may run this owner-only command on its own, without the owner's words (owner
// 2026-12-09), and if not why ("" with ok = it may): a merge of a held run with --reason (BossMergeTask refuses what
// stays the owner's), task_budget_usd or a task budget up to boss_budget_max_usd with --reason, an amendment of
// manual: criteria with --reason (hm.BossAmendAcceptance refuses any other change) and an addition of required checks
// with --reason (hm.SetProjectChecks refuses a removal or a replacement), and a gate retry with --reason (hm.RetryGate
// allows only a held gate infrastructure or baseline failure on a green main, once per head).
func bossDecides(r *hm.Runner, args []string) (why string, ok bool) {
	switch {
	case args[0] == "gate" && len(args) > 1 && args[1] == "retry":
		if r.BossReason == "" {
			return "or, as the boss's own decision, give --reason 'WHY' (only a held gate infrastructure or baseline failure while main is green, once per head)", false
		}
		return "", true
	case args[0] == "task" && len(args) > 1 && args[1] == "update":
		if r.BossReason == "" {
			return "or, to amend only manual: criteria so they accept equivalent evidence, as the boss's own decision with --reason 'WHY'", false
		}
		return "", true
	case args[0] == "project" && len(args) > 2 && args[1] == "checks":
		if checks, clear, parsed := parseChecksArgs(args[3:]); !parsed || clear || len(checks) == 0 {
			return "removing or replacing required checks stays the owner's; adding checks (the new list keeps every current one) is your own decision with --reason 'WHY'", false
		}
		if r.BossReason == "" {
			return "or, to add checks (the new list keeps every current one), as the boss's own decision with --reason 'WHY'", false
		}
		return "", true
	case args[0] == "merge":
		if r.BossReason == "" {
			return "or, as the boss's own decision, give --reason 'WHY' (not for T3 hard limits of deny/hooks, guard tests, workflows or merge rights, nor over a judge HOLD)", false
		}
		return "", true
	case args[0] == "config" && len(args) == 3 && args[1] == "task_budget_usd":
		if why := r.BossBudgetWhy(args[1], args[2]); why != "" {
			return "the boss sets it on its own only up to boss_budget_max_usd: " + why, false
		}
	case args[0] == "task" && len(args) == 4 && args[1] == "budget":
		if why := r.BossBudgetWhy("", args[3]); why != "" {
			return "the boss sets it on its own only up to boss_budget_max_usd: " + why, false
		}
	default:
		return "", false
	}
	if r.BossReason == "" {
		return "or, up to boss_budget_max_usd, as the boss's own decision with --reason 'WHY'", false
	}
	return "", true
}

// bossBudgetHint points a boss whose quoted words do not fit a budget command within its own ceiling at --reason.
func bossBudgetHint(r *hm.Runner, args []string) string {
	key, value := "", ""
	switch {
	case args[0] == "config" && len(args) == 3 && args[1] == "task_budget_usd":
		key, value = args[1], args[2]
	case args[0] == "task" && len(args) == 4 && args[1] == "budget":
		value = args[3]
	default:
		return ""
	}
	if r.BossBudgetWhy(key, value) != "" {
		return ""
	}
	return "; or drop --owner-words and give --reason 'WHY': up to boss_budget_max_usd this is your own decision"
}

// bossOwnerOnly names the owner-only command a boss runs ("" = none): resume, release promote, requeue of a cancelled
// task, gate retry of a task, a project's gate command or required checks and the owner-reserved config keys. The boss runs them only with the owner's words.
func bossOwnerOnly(r *hm.Runner, args []string) string {
	switch args[0] {
	case "resume":
		return "resume"
	case "release":
		return "release " + strings.Join(args[1:], " ")
	case "task":
		if len(args) > 2 && args[1] == "budget" {
			return "task budget " + strings.ToUpper(args[2])
		}
		if len(args) > 2 && args[1] == "update" && setsAcceptance(args[3:]) {
			// a task with a run: its criteria change only through the gate again (never-run tasks stay as they were)
			if run, err := r.Store.Run(strings.ToUpper(args[2])); err != nil || run != nil {
				return "acceptance change of " + strings.ToUpper(args[2]) + ", which has a run,"
			}
		}
		if len(args) > 2 && args[1] == "requeue" {
			if t, err := r.Store.Task(strings.ToUpper(args[2])); err == nil && t != nil && t.Status == "cancelled" {
				return "requeue of the cancelled task " + strings.ToUpper(args[2])
			}
		}
	case "project":
		if len(args) > 2 && (args[1] == "gate" || args[1] == "checks" || args[1] == "review") {
			return "project " + args[1] + " " + args[2]
		}
	case "config":
		if len(args) >= 3 && hm.BossConfigReserved(args[1]) {
			return "config " + args[1]
		}
	case "gate":
		if len(args) > 2 && args[1] == "retry" {
			return "gate retry " + strings.ToUpper(args[2])
		}
	case "merge":
		if len(args) >= 2 && !(len(args) >= 3 && args[2] == "--dry-run") {
			return "merge " + strings.ToUpper(args[1])
		}
	}
	return ""
}

var (
	resumeWordsRe  = regexp.MustCompile(`(?i)\b(resume|unpause|restart|continue|start|go)\b`)
	requeueWordsRe = regexp.MustCompile(`(?i)\b(requeue|retry|redo|again|reopen)\b`)
	mergeWordsRe   = regexp.MustCompile(`(?i)\b(merge|approved?|ship)\b`)
	gateWordsRe    = regexp.MustCompile(`(?i)\bgates?\b`)
	reviewWordsRe  = regexp.MustCompile(`(?i)\breview\b`)
	acceptWordsRe  = regexp.MustCompile(`(?i)\b(acceptance|criteri(on|a))\b`)
	checksWordsRe  = regexp.MustCompile(`(?i)\brequired\s+checks?\b`)
	// the required checks are only changed on words that ask for this change, not a complaint about them: a verb that
	// opens a clause ("clear the required checks of app", "OK, add ..."), never one used as a noun or an adjective
	// ("it's clear the ...", "the last update to ..."); --clear needs a removing verb, a new list a setting one
	checksClearRe = regexp.MustCompile(`(?i)(?:^\s*|[.!?;:,]\s*|\bplease\s+)(?:clear|remove|drop)\b`)
	checksSetRe   = regexp.MustCompile(`(?i)(?:^\s*|[.!?;:,]\s*|\bplease\s+)(?:set|change|add|update|replace)\b`)
	// a negation asks for no change ("don't remove the required checks of app")
	negationRe = regexp.MustCompile(`(?i)\b(don['’]?t|do\s+not|never|not|no)\b`)
)

// ownerWordsFit says why the owner's words do not ask for this owner-only command ("" = they do): a quote must be the
// owner asking for it, not any sentence the owner typed.
func ownerWordsFit(args []string, words string) string {
	ok := true
	switch args[0] {
	case "resume":
		ok = resumeWordsRe.MatchString(words)
	case "release":
		ok = strings.Contains(strings.ToLower(words), "release")
	case "task":
		if len(args) > 2 && args[1] == "update" {
			// the words name the task and its acceptance or criteria, and hold no negation
			ok = strings.Contains(strings.ToUpper(words), strings.ToUpper(args[2])) && acceptWordsRe.MatchString(words) && !negationRe.MatchString(words)
			break
		}
		// a budget's words are checked whole, against the owner's message (hm.TaskBudgetWords)
		ok = len(args) > 1 && args[1] == "budget" || requeueWordsRe.MatchString(words)
	case "project":
		// whole words: "investigate" asks for no gate, "app" is not in "happy", and since ids may hold '.', "app" is
		// not in "app.web" (a sentence's closing period still ends the id)
		// The id is cut out before looking for "gate", so "gate-svc" alone does not ask to change gate-svc's gate.
		if len(args) >= 3 {
			idRe := regexp.MustCompile(`(?i)(^|[^\w.-])` + regexp.QuoteMeta(args[2]) + `($|[^\w.-]|\.($|[^\w-]))`)
			rest := words
			for cut := idRe.ReplaceAllString(rest, " "); cut != rest; cut = idRe.ReplaceAllString(rest, " ") {
				rest = cut // a match eats the separator after it, so ids side by side need another pass
			}
			ok = idRe.MatchString(words) && gateWordsRe.MatchString(rest)
			if args[1] == "review" {
				ok = idRe.MatchString(words) && reviewWordsRe.MatchString(rest) && !negationRe.MatchString(rest)
			}
			if args[1] == "checks" {
				// the verb is chosen from the flags as `project checks` itself parses them, so "--check --clear" (a check
				// named "--clear") or "--clear=false" cannot pass a set under words that ask to clear
				_, clearFlag, parsed := parseChecksArgs(args[3:])
				verbRe := checksSetRe
				if clearFlag {
					verbRe = checksClearRe
				}
				ok = parsed && idRe.MatchString(words) && checksWordsRe.MatchString(rest) && verbRe.MatchString(rest) && !negationRe.MatchString(rest)
			}
		}
	case "config":
		low := strings.ToLower(words)
		ok = len(args) >= 3 && (strings.Contains(low, strings.ToLower(args[1])) || strings.Contains(low, strings.ToLower(args[2])))
	case "merge":
		ok = mergeWordsRe.MatchString(words)
	case "gate":
		// the words name this exact task and no other, ask for a retry and hold no negation
		ok = len(args) > 2 && hm.GateRetryWords(args[2], hm.GateRetryRequest(words)) == ""
	}
	if ok {
		return ""
	}
	return "the quoted owner words do not ask for this command: propose it instead (`hivemill ask add --action '<the command>' 'plain question'`) and record the owner's plain answer with `hivemill ask answer N --owner-words`; or, when the owner did say it explicitly (for example \"resume\", \"release build N\", \"requeue T-1234\", \"change the gate of PROJECT\", \"set the required checks of PROJECT\", \"merge T-1234\" or the config key and value), quote that"
}

// ownerWordsGate is the central owner-words check: --owner-words is the boss's only; a boss's owner-only command needs
// it, and it must quote what the owner typed in the boss pane (hm.AcceptOwnerWords). It returns an exit code (0 = go on)
// and, for a quoted command, the record and owner alert that the process running the command sends.
func ownerWordsGate(r *hm.Runner, actor string, args []string, words string, stderr io.Writer) (int, func()) {
	budget := len(args) > 2 && args[0] == "task" && args[1] == "budget"
	if actor == "" || actor == "owner" {
		if budget {
			r.OwnerWords = words // a task budget records the words, from the owner's shell too
		}
		return 0, nil // the owner's own command needs no quote; a given one is ignored
	}
	role := r.Store.AgentRole(actor)
	if role != hm.BossName {
		if words != "" {
			fmt.Fprintln(stderr, "hivemill: --owner-words is the boss's: it records what the owner typed in the boss pane")
			return 3, nil
		}
		return 0, nil
	}
	if args[0] == "boss" {
		fmt.Fprintln(stderr, "hivemill: boss start|stop|status is for the owner")
		return 3, nil
	}
	need := bossOwnerOnly(r, args)
	if words == "" {
		if need != "" {
			why, ok := bossDecides(r, args)
			if ok { // the boss's own decision: the command records it and alerts the owner (hm.bossDecision)
				return 0, nil
			}
			fmt.Fprintf(stderr, "hivemill: %s is the owner's: run it only on the owner's decision, with --owner-words 'EXACT WORDS' quoted from the owner's message, or propose it (`hivemill ask add --action`) and record the owner's plain answer", need)
			if why != "" {
				fmt.Fprintf(stderr, "; %s", why)
			}
			fmt.Fprintln(stderr)
			return 3, nil
		}
		return 0, nil
	}
	if err := r.AcceptOwnerWords(words, time.Now()); err != nil {
		return fail(stderr, err), nil
	}
	if need != "" {
		if why := ownerWordsFit(args, words); why != "" {
			fmt.Fprintf(stderr, "hivemill: %s: %s%s\n", need, why, bossBudgetHint(r, args))
			return 3, nil
		}
	}
	if need != "" && args[0] == "merge" {
		if why := r.OwnerMergeWords(strings.ToUpper(args[1])); why != "" {
			fmt.Fprintf(stderr, "hivemill: %s: %s: ask the owner to say it explicitly in one message (for example \"merge T-1234\"), then quote all of it; or propose it (`hivemill ask add --action '...'`) and record the owner's plain answer\n", need, why)
			return 3, nil
		}
	}
	if need != "" && budget && len(args) > 3 {
		id := strings.ToUpper(args[2])
		usd, _ := parseUSD(args[3])
		if _, why := r.TaskBudgetWords(id, usd); why != "" {
			fmt.Fprintf(stderr, "hivemill: %s: %s: ask the owner to say it explicitly in one message (for example \"raise %s's budget to $25\"), then quote all of it; or propose it (`hivemill ask add --action '...'`) and record the owner's plain answer\n", need, why, id)
			return 3, nil
		}
		if err := r.TaskBudgetRaise(id, usd); err != nil {
			return fail(stderr, err), nil
		}
	}
	if need != "" && args[0] == "gate" { // the whole message, before the owner is told the boss ran it
		if _, why := r.OwnerGateRetryWords(strings.ToUpper(args[2])); why != "" {
			fmt.Fprintf(stderr, "hivemill: %s: %s: ask the owner to say it explicitly (for example \"gate retry %s\"), then quote that; or retry it as your own decision with --reason 'WHY'\n", need, why, strings.ToUpper(args[2]))
			return 3, nil
		}
	}
	return 0, func() {
		cmd := strings.Join(args[:min(2, len(args))], " ")
		if need != "" && (args[0] == "project" || args[0] == "gate" || budget || args[0] == "task") {
			cmd = strings.Join(args[:3], " ") // identify the project or task without copying shell payloads into alerts
		}
		_ = r.Log.Emit("boss.owner_words", nil, hm.Event{Role: hm.BossName, Data: map[string]any{"command": cmd, "sha256": r.OwnerWordsSHA}})
		if need != "" && !budget { // ask answer and task budget alert by themselves
			if _, err := r.Alert("hivemill-boss-owner", fmt.Sprintf("boss ran `hivemill %s` on your words: %q", cmd, r.OwnerWords)); err != nil {
				fmt.Fprintln(os.Stderr, "hivemill: alert:", err)
			}
		}
	}
}

// parseChecksArgs parses the flags of `project checks P` as the command does: parsed is false for a call it refuses.
func parseChecksArgs(flags []string) (checks []string, clear, parsed bool) {
	fs := newFlags("project checks", io.Discard)
	var list multi
	fs.Var(&list, "check", "")
	clearFlag := fs.Bool("clear", false, "")
	parsed = fs.Parse(flags) == nil && fs.NArg() == 0 && (len(list) == 0) == *clearFlag
	return list, *clearFlag, parsed
}

// setsAcceptance reports whether the flags of `task update T` set the acceptance criteria, in any spelling the flag
// package takes (-acceptance, --acceptance-file=F ...). A value that looks like the flag counts too: fail closed.
func setsAcceptance(flags []string) bool {
	for _, a := range flags {
		if strings.HasPrefix(a, "-") && strings.HasPrefix(strings.TrimLeft(a, "-"), "acceptance") {
			return true
		}
	}
	return false
}
