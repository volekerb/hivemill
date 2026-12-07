package hm

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Flow's HTML views are bounded independently of the full API/report cohort.
const flowHistorySize = 50
const flowExceptionsShown = 5

type flowStageTotal struct {
	Name    string
	Seconds int64
}

func (f *FlowPage) StageTotals() []flowStageTotal {
	out := make([]flowStageTotal, 0, len(f.Stages)+1)
	for _, stage := range append(slices.Clone(f.Stages), "held") {
		var seconds int64
		for _, task := range f.Tasks {
			seconds += task.Seconds[stage]
		}
		out = append(out, flowStageTotal{stage, seconds})
	}
	return out
}

func (f *FlowPage) CompactStuck() []FlowTask { return f.Stuck[:min(len(f.Stuck), flowExceptionsShown)] }
func (f *FlowPage) CompactLong() []FlowTask  { return f.Long[:min(len(f.Long), flowExceptionsShown)] }

type flowHistory struct {
	Tasks                           []FlowTask
	Sort, Dir, Status, Stage        string
	Page, Pages, Total, First, Last int
	Prev, Next                      string
}

var flowSorts = map[string]string{
	"task": "asc", "machine": "asc", "outcome": "asc", "total": "desc", "held": "desc",
	"dispatched": "desc", "gate": "desc", "ci": "desc", "judge": "desc", "merge": "desc",
}

func (p *obsPage) FlowTiming() bool { return p.Sel.Get("view") == "timing" }

// FlowQ carries the current view's filters and sort while dropping the old page.
func (p *obsPage) FlowQ(kv ...string) string {
	extra := []string{"view", "timing"}
	for _, key := range []string{"status", "stage", "sort", "dir"} {
		if value := p.Sel.Get(key); value != "" {
			extra = append(extra, key, value)
		}
	}
	return p.Q("/flow", append(extra, kv...)...)
}

func (p *obsPage) FlowHistory() *flowHistory {
	f := p.FlowPg
	h := &flowHistory{Sort: p.Sel.Get("sort"), Dir: p.Sel.Get("dir"), Status: p.Sel.Get("status"), Stage: p.Sel.Get("stage")}
	if _, ok := flowSorts[h.Sort]; !ok {
		h.Sort = "total"
	}
	if h.Dir != "asc" && h.Dir != "desc" {
		h.Dir = flowSorts[h.Sort]
	}
	if !slices.Contains([]string{"", "running", "merged", "held", "failed", "stuck", "long"}, h.Status) {
		h.Status = ""
	}
	if !slices.Contains(append(slices.Clone(f.Stages), "", "held"), h.Stage) {
		h.Stage = ""
	}
	tasks := f.Tasks
	if h.Status == "stuck" {
		tasks = f.Stuck
	}
	if h.Status == "long" {
		tasks = f.Long
	}
	for _, task := range tasks {
		if h.Stage != "" && task.Stage != h.Stage {
			continue
		}
		switch h.Status {
		case "running":
			if task.Stage == "" || task.Stage == "held" {
				continue
			}
		case "merged":
			if task.Outcome != "merged" {
				continue
			}
		case "held":
			if task.Stage != "held" {
				continue
			}
		case "failed":
			if !strings.HasPrefix(task.Outcome, "FAIL") {
				continue
			}
		}
		h.Tasks = append(h.Tasks, task)
	}
	slices.SortFunc(h.Tasks, func(a, b FlowTask) int {
		var n int
		switch h.Sort {
		case "task":
			n = cmp.Compare(a.Task, b.Task)
		case "machine":
			n = cmp.Compare(a.Machine, b.Machine)
		case "outcome":
			n = cmp.Compare(a.Outcome, b.Outcome)
		case "total":
			n = cmp.Compare(a.Total, b.Total)
		default:
			n = cmp.Compare(a.Seconds[h.Sort], b.Seconds[h.Sort])
		}
		if n == 0 {
			return cmp.Compare(a.Key, b.Key)
		}
		if h.Dir == "desc" {
			return -n
		}
		return n
	})
	h.Total = len(h.Tasks)
	h.Pages = max(1, (h.Total+flowHistorySize-1)/flowHistorySize)
	var err error
	h.Page, err = strconv.Atoi(p.Sel.Get("p"))
	if err != nil {
		h.Page = 1
	}
	h.Page = min(max(1, h.Page), h.Pages)
	start := (h.Page - 1) * flowHistorySize
	h.Last = min(start+flowHistorySize, h.Total)
	if h.Total > 0 {
		h.First = start + 1
	}
	h.Tasks = h.Tasks[start:h.Last]
	if h.Page > 1 {
		h.Prev = p.FlowQ("p", strconv.Itoa(h.Page-1))
	}
	if h.Page < h.Pages {
		h.Next = p.FlowQ("p", strconv.Itoa(h.Page+1))
	}
	return h
}

func (p *obsPage) FlowCols(h *flowHistory) []QualitySortCol {
	keys := append([]string{"task", "machine", "outcome"}, p.FlowPg.Stages...)
	keys = append(keys, "held", "total")
	cols := make([]QualitySortCol, 0, len(keys))
	for _, key := range keys {
		col := QualitySortCol{Key: key, Label: key, Num: flowSorts[key] == "desc"}
		dir := flowSorts[key]
		if h.Sort == key {
			col.Aria = map[string]string{"asc": "ascending", "desc": "descending"}[h.Dir]
			dir = map[string]string{"asc": "desc", "desc": "asc"}[h.Dir]
		}
		col.Href = p.FlowQ("sort", key, "dir", dir)
		cols = append(cols, col)
	}
	return cols
}

// FlowFilterFields preserves scope and range on a native GET form.
func (p *obsPage) FlowFilterFields(h *flowHistory) []struct{ K, V string } {
	values := []struct{ K, V string }{{"view", "timing"}, {"sort", h.Sort}, {"dir", h.Dir},
		{"project", p.PFilter}, {"machine", p.F.Machine}, {"harness", p.F.Harness}, {"theme", p.Theme}}
	if p.Range.Custom() {
		values = append(values, struct{ K, V string }{"from", p.Range.From}, struct{ K, V string }{"to", p.Range.To})
	} else {
		values = append(values, struct{ K, V string }{"days", strconv.Itoa(p.Days)})
	}
	return values
}
