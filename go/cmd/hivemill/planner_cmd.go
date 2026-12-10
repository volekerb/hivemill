package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"factory/go/internal/hm"
)

// The planner commands: `planner start|stop|wake|status|hook`, the owner queue `ask add|list|answer|withdraw` and the
// morning `digest` (docs/hivemill-planner.md).

// plannerMay is what the planner session may run: goals and tasks, run status, the report, health, filing and following
// factory tasks upstream, owner-queue decisions and the existing queue/config controls.
// Dispatch, direct merge and owner-reserved config remain unavailable.
func plannerMay(args []string) bool {
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch args[0] {
	case "goal", "task", "report", "health", "update":
		return true
	case "lesson":
		return sub == "list" || sub == "show"
	case "run":
		return sub == "status" || sub == "handoff" // handoff releases a keep-draft run to the gate
	case "planner":
		return sub == "done" || sub == "wake"
	case "upstream":
		return sub == "add" || sub == "status"
	case "ask":
		return sub == "add" || sub == "list" || sub == "answer" || sub == "withdraw"
	case "config":
		return hm.PlannerConfigRefused(args[1:]) == ""
	case "branches": // T-2406: the read-only audit only; any future delete or prune stays refused
		return sub == "audit"
	case "drain": // resume stays the owner's: a pause the owner set is never lifted by the planner
		return true
	}
	return false
}

// cmdPlannerHook is the planner's PreToolUse hook. It needs no DB and fails closed: exit 2 blocks the tool call.
func cmdPlannerHook(stdin io.Reader, stderr io.Writer) int {
	uh, _ := os.UserHomeDir()
	if why := hm.PlannerHook(stdin, uh); why != "" {
		fmt.Fprintln(stderr, "hivemill planner hook:", why)
		return 2
	}
	return 0
}

func cmdPlanner(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill planner start|stop|status | planner wake [REASON]"
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	now := time.Now()
	var err error
	switch args[0] {
	case "start":
		err = r.PlannerStart(now)
	case "stop":
		err = r.PlannerStop()
	case "status":
		err = r.PlannerStatus(now)
	case "wake":
		err = r.PlannerWake(now, strings.Join(args[1:], " "))
		if err == nil {
			fmt.Fprintln(stdout, "planner woken")
		}
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

// cmdHerdr prints the space and tab names the Herdr app should show.
func cmdHerdr(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] != "names" {
		fmt.Fprintln(stderr, "usage: hivemill herdr names")
		return 2
	}
	spaces, err := r.HerdrNames()
	if err != nil {
		return fail(stderr, err)
	}
	b, err := json.MarshalIndent(map[string]any{"spaces": spaces}, "", " ")
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "%s\n", b)
	return 0
}

func cmdAsk(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	usage := "usage: hivemill ask add [--task T-1234|--goal G-001|--project ID] [--to owner|boss|planner] [--owner-item N] [--action 'HIVEMILL ARGS'] TEXT | ask list [--all] [N...] | ask answer N [--owner-words 'VERBATIM'] TEXT | ask withdraw N [WHY]"
	s := sqliteOf(r, stderr)
	if s == nil {
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	switch args[0] {
	case "add":
		fs := newFlags("ask add", stderr)
		task := fs.String("task", "", "the task the question is about")
		goal := fs.String("goal", "", "the goal the question is about")
		project := fs.String("project", "", "the project the question is about")
		action := fs.String("action", "", "the boss's proposal: the owner-only hivemill command the owner's plain approval runs")
		to := fs.String("to", "", "who decides it: owner, boss or planner (default: the boss for the planner, the owner otherwise)")
		item := fs.Int("owner-item", 0, "the item (1-5) of the owner list a question to the owner is about; the boss and the planner must name it")
		if fs.Parse(args[1:]) != nil || fs.NArg() == 0 || (*task != "" && !taskRe.MatchString(*task)) || (*goal != "" && !goalRe.MatchString(*goal)) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		stored := ""
		if strings.TrimSpace(*action) != "" {
			if !r.IsBoss() {
				return fail(stderr, fmt.Errorf("%w: --action is the boss's: it proposes an owner-only command the owner approves in plain words", hm.ErrRefused))
			}
			act, err := hm.ParseAction(*action)
			if err != nil {
				return fail(stderr, err)
			}
			if why := actionWhy(r, act); why != "" {
				return fail(stderr, fmt.Errorf("%w: --action %s: %s", hm.ErrRefused, hm.ActionText(act), why))
			}
			stored = hm.EncodeAction(act)
		}
		id, err := r.AskAdd(hm.Ask{Task: strings.ToUpper(*task), Goal: strings.ToUpper(*goal), Project: *project, Question: strings.Join(fs.Args(), " "), Action: stored, To: *to, OwnerItem: *item})
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "question #%d open\n", id)
		if stored != "" {
			fmt.Fprintf(stdout, "proposes: %s (runs when the owner approves it in plain words)\n", hm.ActionText(hm.ActionArgs(hm.Ask{Action: stored})))
		}
	case "list":
		fs := newFlags("ask list", stderr)
		all := fs.Bool("all", false, "answered and withdrawn questions too")
		if fs.Parse(args[1:]) != nil {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		var nums []int64
		for _, w := range fs.Args() {
			n, err := strconv.ParseInt(strings.TrimPrefix(w, "#"), 10, 64)
			if err != nil || n <= 0 {
				fmt.Fprintln(stderr, usage)
				return 2
			}
			nums = append(nums, n)
		}
		if len(nums) > 0 { // the named questions, whatever their status, each with its full text and answer
			asks, err := s.Asks("")
			if err != nil {
				return fail(stderr, err)
			}
			byID := map[int64]hm.Ask{}
			for _, a := range asks {
				byID[a.ID] = a
			}
			code := 0
			for _, n := range nums {
				a, ok := byID[n]
				if !ok {
					fmt.Fprintf(stderr, "hivemill: no question #%d\n", n)
					code = 1
					continue
				}
				fmt.Fprintln(stdout, hm.AskLine(a, time.Now()))
				if a.Status == "answered" && a.Answered != "" {
					fmt.Fprintf(stdout, "    answered at %s\n", a.Answered)
				}
			}
			return code
		}
		st := "open"
		if *all {
			st = ""
		}
		asks, err := s.Asks(st)
		if err != nil {
			return fail(stderr, err)
		}
		for _, a := range asks {
			fmt.Fprintln(stdout, hm.AskLine(a, time.Now()))
		}
		if len(asks) == 0 {
			fmt.Fprintln(stdout, "no open owner questions")
		}
	case "answer", "withdraw":
		if len(args) < 2 {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(args[1], "#"), 10, 64)
		if err != nil || (args[0] == "answer" && len(args) < 3) {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		if args[0] == "answer" && r.OwnerWords != "" && r.IsBoss() {
			// a proposal the owner's plain approval runs (hm.AnswerAction); any other question is answered as before
			ran, err := r.AnswerAction(id, strings.Join(args[2:], " "), func(act []string) error { return runAction(r, act, stdout, stderr) })
			if err != nil {
				return fail(stderr, err)
			}
			if ran {
				fmt.Fprintf(stdout, "question #%d answered: the owner approved it, its command ran\n", id)
				return 0
			}
		} else if err := r.AskClose(id, args[0] == "answer", strings.Join(args[2:], " ")); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "question #%d %s\n", id, map[bool]string{true: "answered", false: "withdrawn"}[args[0] == "answer"])
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	return 0
}

func cmdDigest(r *hm.Runner, args []string, stdout, stderr io.Writer) int {
	fs := newFlags("digest", stderr)
	date := fs.String("date", "", "the day to summarise, YYYY-MM-DD (default yesterday)")
	asJSON := fs.Bool("json", false, "print JSON")
	send := fs.Bool("send", false, "also write state/hivemill/digests/<date>.md and open one owner alert feed row for it")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: hivemill digest [--date YYYY-MM-DD] [--json] [--send]")
		return 2
	}
	now := time.Now()
	day := now.AddDate(0, 0, -1)
	if *date != "" {
		d, err := time.ParseInLocation("2006-01-02", *date, time.Now().Location())
		if err != nil {
			fmt.Fprintln(stderr, "hivemill: --date:", err)
			return 2
		}
		day = d
	}
	d, err := r.BuildDigest(day)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(d, "", " ")
		fmt.Fprintf(stdout, "%s\n", b)
	} else {
		fmt.Fprint(stdout, d.Markdown(now))
	}
	if *send {
		p, err := r.SendDigest(d, now)
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stderr, "digest written to %s\n", p)
	}
	return 0
}
