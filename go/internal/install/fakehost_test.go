package install

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testRepo = "https://github.com/volekerb/hivemill.git"

const testAgents = "NAME ORG ROLE STATUS\nboss claude boss live\ndirector claude director live\n"

const testTags = "aaaa\trefs/tags/v0.1.0\naaaa\trefs/tags/v0.10.0\naaaa\trefs/tags/v0.9.0\naaaa\trefs/tags/v1.0.0-rc1\n"

// fakeHost runs the installer over a temporary HOME. Reads of the file system are real; every command, download and
// background process is answered by the test, so nothing here touches the network, herdr, systemd or the real home.
type fakeHost struct {
	*OSHost
	mu      sync.Mutex
	euid    int
	machine string
	goos    string // "" means linux
	memsize string // darwin: the `sysctl -n hw.memsize` output; "fail" makes it exit 1
	mem     float64
	cpus    int
	tools   map[string]bool
	ghAuth  bool
	systemd bool
	tags    string
	origin  string
	rules   func(argv []string) (int, string, bool)
	assets  map[string][]byte
	httpRC  map[string]int

	tty     bool
	ttyRuns [][]string
	ttyRun  func(f *fakeHost, argv []string) (int, string) // the fake `gh auth login`; its output goes to ttyOut only
	ttyOut  strings.Builder                                // what the user would see on the terminal; never the installer log
	enters  int                                            // Enter presses the test will give
	typed   string                                         // what ReadLine returns
	waited  int
	onEnter func(f *fakeHost)

	calls   [][]string
	muts    [][]string
	popens  [][]string
	downs   []string
	removed []string
}

func newFake(t *testing.T) *fakeHost {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{"PATH": filepath.Join(home, ".local", "bin") + ":/usr/bin"}
	f := &fakeHost{
		OSHost: &OSHost{HomeDir: home, Env: env}, euid: 1000, machine: "x86_64", mem: 16, cpus: 8,
		tools:  map[string]bool{"git": true, "hc": true, "herdr": true, "gh": true, "claude": true, "python3": true, "go": true},
		ghAuth: true, systemd: true, tags: testTags, origin: testRepo, assets: map[string][]byte{}, httpRC: map[string]int{},
	}
	return f
}

func (f *fakeHost) login(t *testing.T) {
	t.Helper()
	p := filepath.Join(f.HomeDir, ".claude")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, ".credentials.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeHost) Euid() int       { return f.euid }
func (f *fakeHost) Machine() string { return f.machine }
func (f *fakeHost) GOOS() string {
	if f.goos == "" {
		return "linux"
	}
	return f.goos
}
func (f *fakeHost) MemGiB() (float64, error) {
	return f.mem, nil
}

// LookGo finds the fake go when the test lists it as a tool.
func (f *fakeHost) LookGo() ([]string, error) {
	if !f.tools["go"] {
		return nil, stepf("%s", goNotFound)
	}
	return []string{"go"}, nil
}
func (f *fakeHost) CPUCount() int         { return f.cpus }
func (f *fakeHost) Sleep(d time.Duration) {}
func (f *fakeHost) HTTPStatus(url string) int {
	if rc, ok := f.httpRC[url]; ok {
		return rc
	}
	return 200
}
func (f *fakeHost) Download(url, dest string) error {
	f.mu.Lock()
	f.downs = append(f.downs, url)
	f.mu.Unlock()
	b, ok := f.assets[url]
	if !ok {
		return stepf("cannot fetch %s", url)
	}
	return os.WriteFile(dest, b, 0o644)
}
func (f *fakeHost) Popen(argv []string, logpath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.popens = append(f.popens, argv)
	return nil
}

func (f *fakeHost) Run(argv []string, cwd string, timeout time.Duration, mutate bool) (int, string) {
	f.mu.Lock()
	f.calls = append(f.calls, argv)
	if mutate {
		f.muts = append(f.muts, argv)
	}
	f.mu.Unlock()
	if f.rules != nil {
		if rc, out, ok := f.rules(argv); ok {
			return rc, out
		}
	}
	if len(argv) > len(goEnv) && strings.Join(argv[:len(goEnv)], " ") == strings.Join(goEnv, " ") { // goCmd
		argv = argv[len(goEnv):]
	} else if filepath.Base(argv[0]) == "go" {
		return 1, "go run outside goEnv"
	}
	joined := strings.Join(argv, " ")
	name := filepath.Base(argv[0])
	switch {
	case joined == "sysctl -n hw.memsize":
		if f.memsize == "fail" {
			return 1, "sysctl: unknown oid"
		}
		return 0, f.memsize + "\n"
	case len(argv) == 2 && argv[1] == "--version" && name == "python3":
		return 0, "Python 3.13.5\n"
	case len(argv) == 2 && argv[1] == "--version" && f.tools[name]:
		return 0, name + " version 1.2.3\n"
	case name == "go" && !f.tools["go"]:
		return 127, "go: not found"
	case name == "go" && len(argv) == 2 && argv[1] == "version":
		return 0, "go version go1.27.3 linux/amd64\n"
	case name == "go" && len(argv) == 5 && argv[1] == "build" && argv[2] == "-o": // writes the binary it is asked for
		if cwd != filepath.Join(f.HomeDir, "factory", "go") {
			return 1, "go build outside the clone's go/ folder: " + cwd
		}
		if err := os.MkdirAll(filepath.Dir(argv[3]), 0o755); err != nil {
			return 1, err.Error()
		}
		if err := os.WriteFile(argv[3], []byte(argv[4]), 0o755); err != nil {
			return 1, err.Error()
		}
		// the clone being built holds VERSION, which smoke reads; a --resume run never ran the fake clone
		if err := os.WriteFile(filepath.Join(filepath.Dir(cwd), "VERSION"), []byte("0.4.0\n"), 0o644); err != nil {
			return 1, err.Error()
		}
		return 0, ""
	case name == "gh" && joined == "gh auth status":
		if f.ghAuth {
			return 0, "Logged in"
		}
		return 1, "not logged in"
	case joined == "systemctl --user show-environment":
		if f.systemd {
			return 0, "HOME=x"
		}
		return 1, "Failed to connect to bus"
	case len(argv) >= 3 && argv[0] == "git" && f.tools["git"] && argv[1] == "ls-remote":
		return 0, f.tags
	case len(argv) >= 5 && argv[0] == "git" && argv[1] == "-C" && argv[3] == "remote":
		return 0, f.origin + "\n"
	case len(argv) >= 4 && argv[0] == "git" && argv[1] == "clone":
		if err := os.MkdirAll(argv[len(argv)-1], 0o755); err != nil {
			return 1, err.Error()
		}
		if err := os.WriteFile(filepath.Join(argv[len(argv)-1], "VERSION"), []byte("0.4.0\n"), 0o644); err != nil {
			return 1, err.Error()
		}
		return 0, "Cloning"
	case argv[0] == "git" && f.tools["git"]:
		return 0, ""
	case name == "hivemill" && len(argv) > 1 && argv[1] == "init":
		return 0, ""
	case name == "env" && len(argv) >= 5 && filepath.Base(argv[2]) == "hivemill" && argv[3] == "config":
		if len(argv) == 6 {
			return 0, ""
		}
		if argv[4] == "obs_port" {
			return 0, "7461\n"
		}
		return 0, "127.0.0.1\n"
	case name == "hivemill" && len(argv) == 2 && argv[1] == "health": // a new install: no database yet
		return 1, "hivemill: cannot open database /x/factory.db: no such file\n"
	case name == "herdr" && len(argv) == 3 && argv[1] == "workspace":
		return 0, "ok"
	case name == "bash" || name == "systemctl" || name == "loginctl" || name == "launchctl":
		return 0, ""
	}
	return 127, "not found: " + joined
}

func (f *fakeHost) mutated(sub string) bool {
	for _, m := range f.muts {
		if strings.Contains(strings.Join(m, " "), sub) {
			return true
		}
	}
	return false
}

func (f *fakeHost) IsTerminal() bool { return f.tty }

func (f *fakeHost) RunTTY(argv []string) int {
	f.mu.Lock()
	f.ttyRuns = append(f.ttyRuns, argv)
	f.mu.Unlock()
	if f.ttyRun == nil {
		return 1
	}
	rc, out := f.ttyRun(f, argv)
	f.ttyOut.WriteString(out)
	return rc
}

func (f *fakeHost) ReadLine() (string, error) { return f.typed, nil }

func (f *fakeHost) WaitEnter() error {
	f.waited++
	if f.waited > f.enters {
		return io.EOF
	}
	if f.onEnter != nil {
		f.onEnter(f)
	}
	return nil
}
