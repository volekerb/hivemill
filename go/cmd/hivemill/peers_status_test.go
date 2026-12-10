package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"factory/go/internal/hm"
)

// peersHome is a standalone home with obs_peers set to the peers.
func peersHome(t *testing.T, peers ...string) cli {
	c, home := standalone(t)
	r, err := hm.NewRunner(hm.Env{Home: home, UserHome: t.TempDir()}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Store.Close()
	if err := r.Store.SetCfg("obs_peers", strings.Join(peers, ",")); err != nil {
		t.Fatal(err)
	}
	return c
}

// summaryPeer answers the summary and counts every request that is not that GET.
func summaryPeer(t *testing.T, other *atomic.Int32) string {
	sum := hm.Summary{API: hm.ObsAPI, Runner: hm.RunnerInfo{ID: "r-workshop", Label: "Workshop"}, Cap: 3, Counts: hm.SummaryCounts{Working: 1, Held: 1},
		Planner:   hm.SummaryPlanner{On: true, Pending: "debounce: queue_low"},
		NeedKinds: map[string]int{"question": 1, "held": 1, "failed": 3, "system": 1},
		NeedsYou: []hm.Need{
			{Kind: "question", Ask: 7, Project: "www", Task: "T-0001", Text: "merge or fix?\x1b[31m first", AgeSec: 7200},
			{Kind: "held", Project: "www", Task: "T-0002", Text: "the judge says hold"},
			{Kind: "failed", Task: "T-0003", Text: "tests failed " + strings.Repeat("x", 387)},
			{Kind: "system", Text: "the planner is off"},
		}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/api/obs/v1/summary" {
			other.Add(1)
		}
		_ = json.NewEncoder(w).Encode(sum)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func downPeer() string {
	s := httptest.NewServer(http.NotFoundHandler())
	s.Close()
	return s.URL
}

func TestPeersStatusPrintsAGoodAndADownPeer(t *testing.T) {
	var other atomic.Int32
	c := peersHome(t, summaryPeer(t, &other), downPeer())
	out := c.ok("run", "status", "--peers")
	for _, want := range []string{
		"Workshop: reachable\n",
		"counts: working 1, ci 0, merge 0, held 1 (max_concurrent 3)",
		"planner: on, pending: debounce: queue_low",
		"needs you (5):",
		"question #7 [www T-0001] 2h",
		"merge or fix? first",
		"held [www T-0002]",
		"the judge says hold",
		"tests failed",
		"x [cut by the peer]\n",
		"2 more not listed by the peer",
		"Factory 2: error: unreachable\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "the planner is off") || strings.Contains(out, "\x1b") {
		t.Errorf("a system row or a control character is printed: %q", out)
	}
	if n := other.Load(); n != 0 {
		t.Errorf("%d requests other than the summary GET", n)
	}
}

func TestPeersStatusWithNoPeer(t *testing.T) {
	c := peersHome(t)
	if out := c.ok("run", "status", "--peers"); out != noPeers+"\n" {
		t.Errorf("no peers: %q", out)
	}
	var got struct {
		Peers []peerStatus
		Note  string
	}
	if err := json.Unmarshal([]byte(c.ok("run", "status", "--peers", "--json")), &got); err != nil || got.Peers == nil || len(got.Peers) != 0 || got.Note != noPeers {
		t.Errorf("no peers as JSON: %v %+v", err, got)
	}
}

func TestPeersStatusJSON(t *testing.T) {
	var other atomic.Int32
	c := peersHome(t, summaryPeer(t, &other), downPeer())
	var got struct {
		Peers []peerStatus `json:"peers"`
	}
	if err := json.Unmarshal([]byte(c.ok("run", "status", "--peers", "--json")), &got); err != nil || len(got.Peers) != 2 {
		t.Fatalf("%v %+v", err, got)
	}
	good, down := got.Peers[0], got.Peers[1]
	if !good.Reachable || good.Label != "Workshop" || len(good.NeedsYou) != 3 || good.Counts == nil || good.Counts.Held != 1 || good.Planner == nil || !good.Planner.On {
		t.Errorf("good peer: %+v", good)
	}
	if down.Reachable || down.Error != "unreachable" || down.Counts != nil {
		t.Errorf("down peer: %+v", down)
	}
}

func TestPeersStatusRefusesBadArgsAndConfig(t *testing.T) {
	c := peersHome(t, "not a url")
	if code, _, errs := c.run("", "run", "status", "--peers"); code == 0 || !strings.Contains(errs, "obs peer") {
		t.Errorf("bad obs_peers: %d %q", code, errs)
	}
	if code, _, errs := c.run("", "run", "status", "--peers", "extra"); code != 2 || !strings.Contains(errs, "usage") {
		t.Errorf("extra argument: %d %q", code, errs)
	}
}

// peerAt answers a summary whose runner reports version.
func peerAt(t *testing.T, label, version string) string {
	sum := hm.Summary{API: hm.ObsAPI, Runner: hm.RunnerInfo{ID: "r-" + strings.ToLower(label), Label: label, Version: version}}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(sum) }))
	t.Cleanup(s.Close)
	return s.URL
}

// homeMain makes the factory home a git repository whose origin/main has n commits, oldest first.
func homeMain(t *testing.T, home string, n int) []string {
	t.Helper()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", home, "-c", "user.name=zz-test", "-c", "user.email=zz-test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	var shas []string
	for i := 0; i < n; i++ {
		git("commit", "-q", "--allow-empty", "-m", "zz-test commit")
		shas = append(shas, git("rev-parse", "HEAD"))
	}
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	return shas
}

func TestPeersBuild(t *testing.T) {
	c, home := standalone(t)
	shas := homeMain(t, home, 3)
	peers := []string{peerAt(t, "Workshop", shas[0][:8]), peerAt(t, "Lab", shas[2][:8]), peerAt(t, "Laptop", "dev"), peerAt(t, "Odd", "--output=x")}
	r, err := hm.NewRunner(hm.Env{Home: home, UserHome: t.TempDir()}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Store.SetCfg("obs_peers", strings.Join(peers, ",")); err != nil {
		t.Fatal(err)
	}
	r.Store.Close()
	out := c.ok("run", "status", "--peers")
	for _, want := range []string{
		"Workshop: reachable\n",
		"  build: " + shas[0][:8] + ", 2 commits behind origin/main\n",
		"  build: " + shas[2][:8] + ", up to date with origin/main\n",
		"  build: dev, behind main unknown: dev build: no commit to compare\n",
		"  build: --output=x, behind main unknown: commit \"--output=x\" is not a commit id\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	var got struct {
		Peers []struct {
			Label  string `json:"label"`
			Build  string `json:"build"`
			Behind *int   `json:"behind"`
		} `json:"peers"`
	}
	if err := json.Unmarshal([]byte(c.ok("run", "status", "--peers", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	behind := map[string]string{}
	for _, p := range got.Peers {
		v := "none"
		if p.Behind != nil {
			v = strconv.Itoa(*p.Behind)
		}
		behind[p.Label] = p.Build + " " + v
	}
	if behind["Workshop"] != shas[0][:8]+" 2" || behind["Lab"] != shas[2][:8]+" 0" || behind["Laptop"] != "dev none" {
		t.Errorf("json builds: %v", behind)
	}
}
