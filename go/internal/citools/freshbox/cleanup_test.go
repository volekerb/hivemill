package freshbox

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cleanupFake struct {
	*fakeSafety
	calls                    [][]string
	deleteAt, deletes, count int
	countErr                 error
	run                      func([]string) (int, error)
	sleep                    func()
}

func (h *cleanupFake) RunCleanup(a []string, _ time.Duration) (int, error) {
	h.calls = append(h.calls, append([]string(nil), a...))
	if h.run != nil {
		return h.run(a)
	}
	if a[0] == "userdel" {
		h.deletes++
		if h.deletes >= h.deleteAt {
			delete(h.users, "fbtest")
		}
	}
	return 0, nil
}
func (h *cleanupFake) CountUID(int) (int, error) { return h.count, h.countErr }
func (h *cleanupFake) Sleep(time.Duration) {
	if h.sleep != nil {
		h.sleep()
	}
}
func owned() (*cleanupFake, Ownership) {
	h, o := fixture()
	h.users[o.User] = Account{2000, 2000, o.Home}
	return &cleanupFake{fakeSafety: h, deleteAt: 1}, Ownership{o.User, o.Home, 2000, true}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }
func TestCleanupRetriesAndVerifies(t *testing.T) {
	h, o := owned()
	h.deleteAt = 3
	if err := Cleanup(h, o, nil, true, brokenWriter{}); err != nil {
		t.Fatal(err)
	}
	if h.deletes != 3 {
		t.Fatal(h.deletes)
	}
	var calls []string
	for _, a := range h.calls {
		calls = append(calls, strings.Join(a, " "))
	}
	all := strings.Join(calls, "\n")
	if strings.Index(all, "gh auth logout") > strings.Index(all, "pkill") || !strings.Contains(all, "hc server stop") || !strings.Contains(all, "pkill -KILL -u 2000") {
		t.Fatal(all)
	}
}
func TestCleanupContinuesAfterLogoutFailure(t *testing.T) {
	for _, panicCall := range []bool{false, true} {
		h, o := owned()
		h.run = func(a []string) (int, error) {
			if a[0] == "runuser" {
				if panicCall {
					panic("failure")
				}
				return 2, errors.New("logout failed")
			}
			if a[0] == "userdel" {
				delete(h.users, o.User)
			}
			return 0, nil
		}
		if err := Cleanup(h, o, nil, false, brokenWriter{}); err != nil {
			t.Fatal(err)
		}
		for _, a := range h.calls {
			if strings.Contains(strings.Join(a, " "), "hc server") {
				t.Fatal("stopped a server not started")
			}
		}
	}
}
func TestCleanupRefusesReplacement(t *testing.T) {
	h, o := owned()
	h.sleep = func() { h.users[o.User] = Account{2001, 2001, o.Home} }
	if Cleanup(h, o, nil, false, io.Discard) == nil {
		t.Fatal("replacement accepted")
	}
	for _, a := range h.calls {
		if a[0] == "userdel" {
			t.Fatal("replacement deleted")
		}
	}
	h, o = owned()
	h.users[o.User] = Account{2001, 2001, o.Home}
	if Cleanup(h, o, nil, true, io.Discard) == nil || len(h.calls) != 0 {
		t.Fatal("preexisting replacement touched")
	}
}
func TestCleanupLeftoversFail(t *testing.T) {
	for _, kind := range []string{"user", "process", "inspection", "home", "mailbox", "path inspection"} {
		t.Run(kind, func(t *testing.T) {
			h, o := owned()
			switch kind {
			case "home":
				h.paths[o.Home] = true
			case "mailbox":
				h.paths[filepath.Join("/var/mail", o.User)] = true
			case "path inspection":
				h.pathErr = errors.New("cannot inspect path")
			case "user":
				h.deleteAt = 6
			case "process":
				h.count = 1
			case "inspection":
				h.countErr = errors.New("cannot inspect")
			}
			if Cleanup(h, o, nil, false, io.Discard) == nil {
				t.Fatal("cleanup falsely passed")
			}
		})
	}
}
func TestCleanupUnownedAndAbsent(t *testing.T) {
	h, o := owned()
	o.Created = false
	if err := Cleanup(h, o, nil, true, io.Discard); err != nil || len(h.calls) != 0 {
		t.Fatal("unowned account touched", err)
	}
	o.Created = true
	delete(h.users, o.User)
	if err := Cleanup(h, o, nil, true, io.Discard); err != nil || len(h.calls) != 0 {
		t.Fatal("absent account touched", err)
	}
	h.count = 1
	if Cleanup(h, o, nil, true, io.Discard) == nil {
		t.Fatal("orphaned uid process missed")
	}
}

func TestProcessVerificationFailsClosed(t *testing.T) {
	root := t.TempDir()
	write := func(pid, body string) {
		t.Helper()
		d := filepath.Join(root, pid)
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "status"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("101", "Name: worker\nUid:\t2000\t2000\t2000\t2000\n")
	write("102", "Uid:\t1000\t1000\t1000\t1000\n")
	if err := os.Mkdir(filepath.Join(root, "103"), 0755); err != nil {
		t.Fatal(err)
	} // process exited
	if n, err := countUID(root, 2000); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	for _, bad := range []string{"Uid:\n", "Uid: invalid\n", "Name: missing-uid\n"} {
		write("104", bad)
		if _, err := countUID(root, 2000); err == nil {
			t.Fatal("malformed status accepted")
		}
	}
	if _, err := countUID(root, 0); err == nil {
		t.Fatal("root uid accepted")
	}
	if _, err := countUID(filepath.Join(root, "absent"), 2000); err == nil {
		t.Fatal("missing procfs accepted")
	}
}

func TestCleanupIdleCommandsAreNotFailures(t *testing.T) {
	h, o := owned()
	h.run = func(args []string) (int, error) {
		if args[0] == "userdel" {
			delete(h.users, o.User)
			return 0, nil
		}
		return 1, nil // already logged out or no remaining process/session
	}
	var out strings.Builder
	if err := Cleanup(h, o, nil, true, &out); err != nil || strings.Contains(out.String(), "command failed") {
		t.Fatalf("idle cleanup reported failure: %v output=%s", err, &out)
	}
}
