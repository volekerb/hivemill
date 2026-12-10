package hm

import (
	"context"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const readinessShotDir = "../../../docs/releases/img/v0.6.0"

// readinessPages is one screenshot per template of assets/obs: the route that renders it and the desktop height. A
// page with narrow (a height) also has a phone-width shot. page.html is the shell of every page; it is shot around
// Goals. drill has no fixed path: the shoot looks up the key of a held task.
var readinessPages = []struct {
	name, path     string
	height, narrow int
}{
	{"home", "/", 1800, 1800},
	{"now", "/?tab=activity", 2200, 2800},
	{"board", "/board", 1000, 1800},
	{"changelog", "/changelog", 1000, 0},
	{"drill", "", 1600, 0},
	{"investigate", "", 1080, 0},
	{"flow", "/flow", 1500, 0},
	{"hub", "/all", 1000, 0},
	{"limits", "/limits", 1500, 0},
	{"machines", "/machines", 1500, 0},
	{"models", "/settings/models", 1500, 0},
	{"page", "/goals", 900, 0},
	{"quality", "/quality", 1200, 0},
	{"settings", "/settings/limits", 1200, 0},
	{"settings_agents", "/settings/agents", 1800, 0},
	{"settings_more", "/settings/guardrails", 1800, 0},
	{"settings_sys", "/settings/skills", 1400, 0},
	{"spend", "/spend", 1800, 0},
	{"work", "/tasks", 1100, 1800},
}

func TestReadinessScreenshotsCoverEveryPage(t *testing.T) {
	templates, err := filepath.Glob("assets/obs/*.html")
	if err != nil || len(templates) == 0 {
		t.Fatalf("no templates under assets/obs: %v", err)
	}
	narrow := map[string]int{}
	for _, p := range readinessPages {
		narrow[p.name] = p.narrow
	}
	for _, path := range templates {
		page := strings.TrimSuffix(filepath.Base(path), ".html")
		phone, listed := narrow[page]
		if !listed {
			t.Errorf("%s is not in readinessPages, so no run shoots it", path)
		}
		files := []string{page + ".png"}
		if phone > 0 {
			files = append(files, page+"-narrow.png")
		}
		for _, f := range files {
			if st, err := os.Stat(filepath.Join(readinessShotDir, f)); err != nil || st.Size() == 0 {
				t.Errorf("%s: no screenshot %s in docs/releases/img/v0.6.0 (see TestReadinessShoot)", path, f)
			}
		}
	}
}

// TestReadinessShoot re-shoots the release screenshots from demo factories. It runs only when -run names it
// exactly, with chrome-headless-shell in ~/.local/bin:
//
//	go test ./internal/hm/ -run TestReadinessShoot [-outputdir DIR]
//
// -outputdir also writes the same shots in the dark theme to DIR, for review. Every name in them is made up.
func TestReadinessShoot(t *testing.T) {
	if f := flag.Lookup("test.run"); f == nil || strings.Trim(f.Value.String(), "^$") != "TestReadinessShoot" {
		t.Skip("shoots only when -run names TestReadinessShoot")
	}
	// resolved before the fixtures, which may move HOME
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	chrome := filepath.Join(home, ".local", "bin", "chrome-headless-shell")
	dir, err := filepath.Abs(readinessShotDir)
	if err != nil {
		t.Fatal(err)
	}
	sets := map[string]string{"light": dir}
	// with -coverprofile and the like, go test passes the package folder as outputdir itself: not a wish for shots there
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if f := flag.Lookup("test.outputdir"); f != nil && f.Value.String() != "" && f.Value.String() != wd {
		sets["dark"] = f.Value.String()
	}
	for _, d := range sets {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	set := func(c *consoleRig, key, value string) {
		t.Helper()
		if err := c.r.Store.SetCfg(key, value); err != nil {
			t.Fatal(err)
		}
	}

	// a second factory, so All factories (/all) has a peer to show
	lab := shotDemo(t)
	set(lab, "obs_label", "Lab")
	labHandler, err := lab.r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	peer := httptest.NewServer(labHandler)
	defer peer.Close()

	demo := smokeHome(t)
	set(demo, "obs_label", "Workshop")
	// the peer is named, not numbered: no address shows in a screenshot
	set(demo, "obs_peers", strings.Replace(peer.URL, "127.0.0.1", "localhost", 1))
	h, err := demo.r.ObsHandler()
	if err != nil {
		t.Fatal(err)
	}
	demo.h = h
	s := h.(*obsServer)
	s.warmUsages()
	waitUsageRefresh(t, s)
	obsGet(t, h, "/all")
	s.hub.wait()

	// Machines has its own fixture: session machines, live agents and pinned readings, nothing of this host
	machines, msq := machinesV2Fixture(t)
	machines.warmUsages()
	waitUsageRefresh(t, machines)
	mrig := &consoleRig{t: t, r: machines.r, sq: msq, h: machines}
	o, _, err := s.load(ObsFilter{})
	if err != nil {
		t.Fatal(err)
	}
	drill := ""
	for key, task := range o.Tasks {
		if task.Task == "T-108" {
			drill = "/task?k=" + url.QueryEscape(key)
		}
	}
	if drill == "" {
		t.Fatal("the demo has no T-108 to drill into")
	}
	main := httptest.NewServer(&shotServer{h: demo.h, sess: demo.login()})
	defer main.Close()
	fleet := httptest.NewServer(&shotServer{h: machines, sess: mrig.login()})
	defer fleet.Close()

	snap := func(file, base, path string, width, height int) {
		t.Helper()
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		for theme, d := range sets {
			out := filepath.Join(d, file+".png")
			target := base + path + sep + "theme=" + theme
			// Chrome exits 0 on an error page too: ask first, so no run saves one
			res, err := http.Get(target)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: %d %v", path, res.StatusCode, err)
			}
			for _, mark := range obsErrorMarks {
				if strings.Contains(string(body), mark) {
					t.Fatalf("GET %s: error page (%s)", path, mark)
				}
			}
			// an old picture must not stand in for one Chrome did not write
			if err := os.Remove(out); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			cmd := exec.CommandContext(ctx, chrome, "--headless", "--no-sandbox", "--hide-scrollbars",
				"--window-size="+strconv.Itoa(width)+","+strconv.Itoa(height), "--screenshot="+out, target)
			b, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Fatalf("%s: %v %s", out, err, b)
			}
			if st, err := os.Stat(out); err != nil || st.Size() == 0 {
				t.Fatalf("%s: no screenshot written: %s", out, b)
			}
		}
	}
	for _, p := range readinessPages {
		base := main.URL
		if p.name == "machines" {
			base = fleet.URL
		}
		path := p.path
		if p.name == "drill" {
			path = drill
		}
		if p.name == "investigate" {
			path = drill + "&view=investigate"
		}
		snap(p.name, base, path, 1440, p.height)
		if p.narrow > 0 {
			snap(p.name+"-narrow", base, path, 390, p.narrow)
		}
	}
}
