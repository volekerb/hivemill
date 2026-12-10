package hm

import (
	"regexp"
	"strconv"
	"strings"
)

// The rows of the Overview's "Needs you" tab. A question's text is written for a terminal: it starts with a task id,
// carries a bare PR address and ends with standing advice. A row shows the task, the reason in two lines and the PR
// as a button; the whole text stays behind a disclosure.

var (
	// heldAskRe is the start of the question the runner files for a held run (fileHeldAsk).
	heldAskRe = regexp.MustCompile(`^(T-\d+) is held for (?:you|the boss|the planner): `)
	// leadTaskRe is a task id as the first word of a question.
	leadTaskRe = regexp.MustCompile(`^(T-\d+)\b`)
	// askPRRe is a pull request's address, with "PR " before it when the text says so.
	askPRRe = regexp.MustCompile(`(?:\bPR )?(https://[\w.-]+/[\w.-]+/[\w.-]+/pull/(\d+))\b(?:/\w+)*`)
	// cutURLRe is an address the summary's cut left unfinished at the end of a text.
	cutURLRe = regexp.MustCompile(`\s*(?:\bPR )?https://\S*$`)
	// heldAskEnds are where the reason of a held run's question ends and its standing advice starts.
	heldAskEnds = []string{". PR https://", ". PR -.", ". It has no open PR", ". Merge it by hand", ". The gate ran this head", ". No gate job is recorded", ". Automatic retries are exhausted"}
)

// askTask is the task a question names in its first word ("" when it names none).
func askTask(text string) string {
	if m := leadTaskRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// askPR is the one pull request a text names: its address and number. A text that names none, or two, gives "".
func askPR(text string) (url, num string) {
	for _, m := range askPRRe.FindAllStringSubmatch(text, -1) {
		if url != "" && m[1] != url {
			return "", ""
		}
		url, num = m[1], m[2]
	}
	return url, num
}

// askWhy is a question's reason for a row: without the leading "T-1 is held for you:", without the standing advice
// of a held run's question, and with each PR address as "PR #7". cut says the summary shortened the text.
func askWhy(text string, cut bool) string {
	s := strings.TrimSpace(text)
	if cut {
		s = cutURLRe.ReplaceAllString(s, "")
	}
	if loc := heldAskRe.FindStringIndex(s); loc != nil {
		s = s[loc[1]:]
		end := len(s)
		for _, mark := range heldAskEnds {
			if i := strings.Index(s, mark); i >= 0 && i < end {
				end = i
			}
		}
		s = s[:end]
	}
	s = askPRRe.ReplaceAllString(s, "PR #$2")
	return strings.TrimRight(strings.Join(strings.Fields(s), " "), ". ")
}

// NeedRow is one row of the tab: a held run or a question, or both when the question is the held run's own.
type NeedRow struct {
	Need
	TaskHref string // the task's page ("" when this factory has no page for it)
	Name     string // the task's title, or what the row is when the title is not known
	Why      string // the reason, short
	Full     string // the question's whole text, when it says more than Why
	Cut      bool   // the summary shortened the text
	PRN      string // "#7", the PR's number
}

// NeedGroup is the rows of one kind, oldest first; Rest are the rows behind the "more" disclosure.
type NeedGroup struct {
	Label, Noun string
	Rows, Rest  []NeedRow
}

// N is every row of the group.
func (g NeedGroup) N() int { return len(g.Rows) + len(g.Rest) }

// NeedList is the tab's rows in groups. Items counts what the rows stand for: a held run and its question are two
// items in one row.
type NeedList struct {
	Groups      []NeedGroup
	Rows, Items int
	Answer      bool // a row has a question to answer
}

// needsShown is how many rows the tab shows before the rest go behind a disclosure.
const needsShown = 8

// needWhyFits is the longest reason that surely fits a row's two lines; a longer one gets the disclosure.
const needWhyFits = 120

func needRow(n Need) NeedRow {
	row := NeedRow{Need: n, Name: n.Title, Why: n.Text}
	if _, num := askPR(n.PR); num != "" {
		row.PRN = "#" + num
	}
	if n.Kind != "question" {
		if row.Name == "" {
			row.Name = "Held run"
		}
		return row
	}
	row.Cut = len(n.Text) >= needTextMax
	row.Why = askWhy(n.Text, row.Cut)
	if strings.TrimRight(strings.TrimSpace(n.Text), ". ") != row.Why || len(row.Why) > needWhyFits {
		row.Full = n.Text
	}
	if row.Name == "" {
		switch {
		case heldAskRe.MatchString(n.Text):
			row.Name = "Held run"
		case n.Project != "":
			row.Name = "Question about " + n.Project
		default:
			row.Name = "Question"
		}
	}
	return row
}

// needList groups what waits for the owner: held runs, then questions, each in the order given (the summary lists
// the oldest first). The question the runner filed for a held run joins that run's row.
func needList(acts []Need, href func(key string) string) NeedList {
	var held, asks []NeedRow
	at, taken := map[int]int{}, map[int]bool{} // at: a held run's index in acts to its index in held
	for i, n := range acts {
		if n.Kind == "held" {
			at[i] = len(held)
			held = append(held, needRow(n))
		}
	}
	for _, n := range acts {
		if n.Kind != "question" {
			continue
		}
		row := needRow(n)
		if i := askedHeld(acts, n, taken); i >= 0 {
			taken[i] = true
			h := &held[at[i]]
			h.Ask, h.Full, h.Cut = n.Ask, n.Text, row.Cut
			if h.PR == "" {
				h.PR, h.PRN = row.PR, row.PRN
			}
			continue
		}
		asks = append(asks, row)
	}
	out := NeedList{Rows: len(held) + len(asks), Items: len(acts)}
	heldTop := len(held)
	if out.Rows > needsShown {
		heldTop = min(len(held), max(needsShown/2, needsShown-len(asks)))
	}
	askTop := min(len(asks), needsShown-heldTop)
	for _, g := range []NeedGroup{{Label: "Held runs", Noun: "held", Rows: held[:heldTop], Rest: held[heldTop:]},
		{Label: "Questions", Noun: "questions", Rows: asks[:askTop], Rest: asks[askTop:]}} {
		for _, rows := range [][]NeedRow{g.Rows, g.Rest} {
			for i := range rows {
				if rows[i].Key != "" {
					rows[i].TaskHref = href(rows[i].Key)
				}
				out.Answer = out.Answer || rows[i].Ask != 0
			}
		}
		if g.N() > 0 {
			out.Groups = append(out.Groups, g)
		}
	}
	return out
}

// ownerWaiting is the owner-waiting total of one project ("" = all): the one number Home, the header and the board
// show. It counts every open question and every held run once, so a held run and the question filed for it are one.
// needs must be the rows before the display cut. A row without a project counts under every project.
func ownerWaiting(needs []Need, project string) int {
	var acts []Need
	for _, n := range needs {
		if n.Act && needInProject(n, project) {
			acts = append(acts, n)
		}
	}
	return needList(acts, func(string) string { return "" }).Rows
}

// askedHeld is the index in needs of the held run that question q was filed for, or -1. A held run takes one question,
// and another machine's run with the same task id is not it.
func askedHeld(needs []Need, q Need, taken map[int]bool) int {
	if q.Kind != "question" || q.Task == "" || !heldAskRe.MatchString(q.Text) {
		return -1
	}
	for i, n := range needs {
		if n.Kind == "held" && !taken[i] && n.Task == q.Task && n.Key == q.Key {
			return i
		}
	}
	return -1
}

// foldHeldAsks is one factory's rows with the question filed for a held run folded into that run's row, which keeps
// its current reason and takes the question's link: a flat list then has one row for what ownerWaiting counts once.
func foldHeldAsks(needs []Need) []Need {
	rows := append([]Need(nil), needs...)
	taken, folded := map[int]bool{}, map[int]bool{}
	for j, q := range needs {
		i := askedHeld(needs, q, taken)
		if i < 0 {
			continue
		}
		taken[i], folded[j] = true, true
		rows[i].Ask, rows[i].Href = q.Ask, q.Href
		rows[i].PR = or(rows[i].PR, q.PR)
	}
	var out []Need
	for i, n := range rows {
		if !folded[i] {
			out = append(out, n)
		}
	}
	return out
}

// needInProject says whether a page narrowed to project ("" = all) shows the row.
func needInProject(n Need, project string) bool {
	return project == "" || n.Project == "" || or(n.Project, NoProject) == project
}

// NeedList is the first tab's rows, with task links that keep the page's filters.
func (p *obsPage) NeedList() NeedList {
	if p.Head == nil {
		return NeedList{}
	}
	return needList(p.Head.Acts, func(key string) string { return p.Q("/task", "k", key) })
}

// MoreLabel names the rows behind a group's disclosure: "4 more held runs", "1 more question".
func (g NeedGroup) MoreLabel() string {
	n := len(g.Rest)
	what := map[string][2]string{"held": {"held run", "held runs"}, "questions": {"question", "questions"}}[g.Noun]
	if n == 1 {
		return "1 more " + what[0]
	}
	return strconv.Itoa(n) + " more " + what[1]
}
