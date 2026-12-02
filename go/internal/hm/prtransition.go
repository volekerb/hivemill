package hm

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// prTransition identifies close/reopen history without relying on timestamp
// resolution. A failed or incomplete observation never authorizes reopening.
type prTransition struct {
	State    string `json:"state"`
	Timeline struct {
		Count *int `json:"filteredCount"`
		Nodes []struct {
			Kind string `json:"__typename"`
			ID   string `json:"id"`
		} `json:"nodes"`
	} `json:"timelineItems"`
}

func readPRTransition(tools Tools, rawURL string) (*prTransition, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" {
		return nil, fmt.Errorf("invalid PR URL")
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(p) != 4 || p[2] != "pull" || !slugRe.MatchString(p[0]+"/"+p[1]) {
		return nil, fmt.Errorf("invalid PR URL")
	}
	n, err := strconv.Atoi(p[3])
	if err != nil || n < 1 {
		return nil, fmt.Errorf("invalid PR number")
	}
	query := fmt.Sprintf(`query { repository(owner:%s,name:%s) { pullRequest(number:%d) { state timelineItems(last:1,itemTypes:[CLOSED_EVENT,REOPENED_EVENT]) { filteredCount nodes { __typename ... on ClosedEvent { id } ... on ReopenedEvent { id } } } } } }`, strconv.Quote(p[0]), strconv.Quote(p[1]), n)
	rc, out, errs := tools.GH("", "api", "graphql", "-f", "query="+query)
	if rc != 0 {
		return nil, fmt.Errorf("PR transition read: %s", firstLine(errs))
	}
	var response struct {
		Errors []json.RawMessage `json:"errors"`
		Data   struct {
			Repository *struct {
				PR *prTransition `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &response); err != nil {
		return nil, err
	}
	if len(response.Errors) > 0 || response.Data.Repository == nil || response.Data.Repository.PR == nil {
		return nil, fmt.Errorf("PR transition response incomplete")
	}
	tr := response.Data.Repository.PR
	if tr.Timeline.Count == nil || *tr.Timeline.Count < 0 || (tr.State != "OPEN" && tr.State != "CLOSED" && tr.State != "MERGED") {
		return nil, fmt.Errorf("PR transition metadata missing")
	}
	if *tr.Timeline.Count == 0 {
		if len(tr.Timeline.Nodes) != 0 || tr.State != "OPEN" {
			return nil, fmt.Errorf("inconsistent empty PR transition history")
		}
	} else {
		if len(tr.Timeline.Nodes) != 1 {
			return nil, fmt.Errorf("PR transition identity missing")
		}
		last := tr.Timeline.Nodes[0]
		if last.ID == "" || (last.Kind != "ClosedEvent" && last.Kind != "ReopenedEvent") {
			return nil, fmt.Errorf("invalid PR transition identity")
		}
		if tr.State == "OPEN" && last.Kind != "ReopenedEvent" || tr.State == "CLOSED" && last.Kind != "ClosedEvent" {
			return nil, fmt.Errorf("PR state changed during observation")
		}
	}
	return tr, nil
}

// oneCloseAfter detects intervening reopen/close cycles, even within one second.
// This compares observations; it is not an atomic GitHub mutation precondition.
func (after *prTransition) oneCloseAfter(before *prTransition) bool {
	return before != nil && after != nil && before.State == "OPEN" && after.State == "CLOSED" &&
		before.Timeline.Count != nil && after.Timeline.Count != nil && *after.Timeline.Count == *before.Timeline.Count+1 &&
		len(after.Timeline.Nodes) == 1 && after.Timeline.Nodes[0].Kind == "ClosedEvent" && after.Timeline.Nodes[0].ID != "" &&
		(len(before.Timeline.Nodes) == 0 || before.Timeline.Nodes[0].ID != after.Timeline.Nodes[0].ID)
}
