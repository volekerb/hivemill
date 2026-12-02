package freshbox

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

type fakeSafety struct {
	uid                                     int
	tty, busy                               bool
	users                                   map[string]Account
	paths                                   map[string]bool
	resolves                                map[string]string
	lookupErr, pathErr, resolveErr, portErr error
}

func (h *fakeSafety) EUID() int { return h.uid }
func (h *fakeSafety) TTY() bool { return h.tty }
func (h *fakeSafety) Lookup(n string) (Account, error) {
	if h.lookupErr != nil {
		return Account{}, h.lookupErr
	}
	if a, ok := h.users[n]; ok {
		return a, nil
	}
	return Account{}, fs.ErrNotExist
}
func (h *fakeSafety) Exists(p string) (bool, error) { return h.paths[p], h.pathErr }
func (h *fakeSafety) Resolve(p string) (string, error) {
	if h.resolveErr != nil {
		return "", h.resolveErr
	}
	if v, ok := h.resolves[p]; ok {
		return v, nil
	}
	return p, nil
}
func (h *fakeSafety) PortBusy(int) (bool, error) { return h.busy, h.portErr }
func fixture() (*fakeSafety, Options) {
	return &fakeSafety{tty: true, users: map[string]Account{"owner": {1000, 1000, "/srv/owner"}}, paths: map[string]bool{}, resolves: map[string]string{}}, Options{User: "fbtest", Invoker: "owner", Home: "/home/fbtest", Results: "/srv/owner/result.log", Port: 8799}
}
func TestPreflight(t *testing.T) {
	h, o := fixture()
	if a, err := Preflight(h, o); err != nil || a.UID != 1000 {
		t.Fatalf("valid preflight: %+v %v", a, err)
	}
	cases := []struct {
		name   string
		change func(*fakeSafety, *Options)
	}{
		{"scratch under owner", func(h *fakeSafety, o *Options) { h.resolves["/var/tmp"] = "/srv/owner/tmp" }},
		{"not root", func(h *fakeSafety, o *Options) { h.uid = 1000 }},
		{"no terminal", func(h *fakeSafety, o *Options) { h.tty = false }},
		{"existing account", func(h *fakeSafety, o *Options) { h.users[o.User] = Account{1001, 1001, o.Home} }},
		{"root user", func(h *fakeSafety, o *Options) { o.User = "root" }},
		{"invalid user", func(h *fakeSafety, o *Options) { o.User = "../other" }},
		{"same invoker", func(h *fakeSafety, o *Options) { o.Invoker = o.User }},
		{"missing invoker", func(h *fakeSafety, o *Options) { o.Invoker = "" }},
		{"unknown invoker", func(h *fakeSafety, o *Options) { o.Invoker = "absent" }},
		{"root invoker", func(h *fakeSafety, o *Options) { h.users[o.Invoker] = Account{0, 0, "/root"} }},
		{"busy port", func(h *fakeSafety, o *Options) { h.busy = true }},
		{"bad port", func(h *fakeSafety, o *Options) { o.Port = 65536 }},
		{"leftover home", func(h *fakeSafety, o *Options) { h.paths[o.Home] = true }},
		{"leftover mailbox", func(h *fakeSafety, o *Options) { h.paths["/var/mail/fbtest"] = true }},
		{"foreign home", func(h *fakeSafety, o *Options) { o.Home = "/srv/data" }},
		{"home symlink into owner", func(h *fakeSafety, o *Options) { h.resolves[o.Home] = "/srv/owner/test" }},
		{"results in test home", func(h *fakeSafety, o *Options) { o.Results = o.Home + "/out" }},
		{"results symlink into home", func(h *fakeSafety, o *Options) { h.resolves[o.Results] = o.Home + "/out" }},
		{"existing results", func(h *fakeSafety, o *Options) { h.paths[o.Results] = true }},
		{"lookup error", func(h *fakeSafety, o *Options) { h.lookupErr = errors.New("lookup failed") }},
		{"path error", func(h *fakeSafety, o *Options) { h.pathErr = errors.New("stat failed") }},
		{"resolve error", func(h *fakeSafety, o *Options) { h.resolveErr = errors.New("resolve failed") }},
		{"port error", func(h *fakeSafety, o *Options) { h.portErr = errors.New("bind failed") }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, o := fixture()
			c.change(h, &o)
			if _, err := Preflight(h, o); err == nil {
				t.Fatal("unsafe preflight accepted")
			}
		})
	}
}
func TestPathBoundary(t *testing.T) {
	for _, c := range []struct {
		p, r string
		want bool
	}{
		{"/srv/owner", "/srv/owner", true}, {"/srv/owner/a", "/srv/owner", true}, {"/srv/owner-two", "/srv/owner", false}, {"/srv/other", "/srv/owner", false}, {"/srv/owner/../other", "/srv/owner", false},
	} {
		if got := Under(c.p, c.r); got != c.want {
			t.Errorf("%q under %q=%v", c.p, c.r, got)
		}
	}
}
func TestClaimAndCleanupIdentity(t *testing.T) {
	for _, code := range []int{0, 124, 143} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			h, o := fixture()
			h.users[o.User] = Account{2000, 2000, o.Home}
			own, err := Claim(h, o, code)
			if err != nil || !own.Created || own.UID != 2000 {
				t.Fatalf("%+v %v", own, err)
			}
			if err := own.CheckIdentity(h); err != nil {
				t.Fatal(err)
			}
			h.users[o.User] = Account{2001, 2001, o.Home}
			if own.CheckIdentity(h) == nil {
				t.Fatal("replaced account allowed")
			}
		})
	}
	h, o := fixture()
	h.users[o.User] = Account{2000, 2000, o.Home}
	if own, err := Claim(h, o, 9); err == nil || own.Created {
		t.Fatal("concurrent creator claimed")
	}
	delete(h.users, o.User)
	if own, err := Claim(h, o, 1); err != nil || own.Created {
		t.Fatal("missing account claimed")
	}
	for _, a := range []Account{{0, 0, o.Home}, {2000, 2000, "/srv/other"}} {
		h.users[o.User] = a
		if own, err := Claim(h, o, 0); err == nil || own.Created {
			t.Fatal("foreign identity claimed")
		}
	}
	if (Ownership{}).CheckIdentity(h) == nil {
		t.Fatal("unowned account cleanup allowed")
	}
}

func TestResolveMissingLeavesAndDanglingLinks(t *testing.T) {
	d := t.TempDir()
	real := filepath.Join(d, "owner")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(d, "alias")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	h := OSHost{}
	got, err := h.Resolve(filepath.Join(link, "new", "child"))
	wantRoot, _ := filepath.EvalSymlinks(real)
	if err != nil || got != filepath.Join(wantRoot, "new", "child") {
		t.Fatalf("%q %v", got, err)
	}
	dangling := filepath.Join(d, "dangling")
	if err := os.Symlink(filepath.Join(d, "absent"), dangling); err != nil {
		t.Fatal(err)
	}
	if exists, err := h.Exists(dangling); err != nil || !exists {
		t.Fatal("dangling link not treated as leftover", err)
	}
	if _, err := h.Resolve(filepath.Join(dangling, "new")); err == nil {
		t.Fatal("unresolvable link accepted")
	}
}
