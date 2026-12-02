package remotegate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunRootSelection(t *testing.T) {
	f := newFixture(t)
	// The driver targets Linux. Stub only the filesystem probe, so these
	// contracts also execute on development hosts without GNU stat.
	f.write(filepath.Join(f.stub, "stat"), `#!/bin/sh
case "$5" in
 */ram*) echo tmpfs ;;
 */unreadable) exit 1 ;;
 *) echo ext2/ext3 ;;
esac
`, 0700)
	short, err := os.MkdirTemp("/tmp", "gate-root-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	roots := map[string]string{}
	for _, name := range []string{"ram1", "disk1", "ram2", "unreadable", "gone"} {
		roots[name] = filepath.Join(short, name)
		if name != "gone" {
			if err := os.Mkdir(roots[name], 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	pick := func(tail string, names ...string) (string, int) {
		args := []string{filepath.Join(f.root, "ci/remote_gate_driver.sh"), "--pick-root", tail}
		for _, name := range names {
			args = append(args, roots[name])
		}
		return f.command("bash", args...)
	}
	check := func(out string, rc int, want string, note string) {
		t.Helper()
		if rc != 0 || !strings.HasSuffix(out, want+"\n") || !strings.Contains(out, note) {
			t.Fatalf("rc=%d output=%q; want root %q, note %q", rc, out, want, note)
		}
	}
	out, rc := pick("0", "gone", "ram1", "disk1", "ram2")
	check(out, rc, roots["disk1"], "tmpfs is RAM-backed")
	out, rc = pick("0", "ram1", "ram2")
	check(out, rc, roots["ram2"], "WARNING: no disk-backed run root")
	tail := 107 - len("/fg-XXXXXX/tmp") - len(roots["disk1"])
	out, rc = pick(fmt.Sprint(tail), "disk1", "ram1")
	check(out, rc, roots["disk1"], "")
	out, rc = pick(fmt.Sprint(tail+1), "disk1", "ram1")
	check(out, rc, roots["ram1"], "exceeds a unix socket path")
	out, rc = pick("0", "unreadable", "disk1")
	check(out, rc, roots["disk1"], "cannot read its file system type")
	for _, names := range [][]string{{"gone"}, {"unreadable"}} {
		out, rc = pick("0", names...)
		if rc != 2 || !strings.Contains(out, "no usable run root") {
			t.Fatalf("%d %s", rc, out)
		}
	}
	out, rc = pick("x", "disk1")
	if rc != 2 || !strings.Contains(out, "must be an integer") {
		t.Fatalf("%d %s", rc, out)
	}
	// Verify the standard root still fits the documented 82-character tail.
	roots["standard"] = "/var/tmp"
	out, rc = pick("82", "standard")
	check(out, rc, "/var/tmp", "")
	f.noSSH()
}

func TestSandboxAvailabilityDiagnostic(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ script, want, reason string }{
		{"echo 'unshare: Operation not permitted' >&2; exit 1", "user namespaces unavailable", "Operation not permitted"},
		{"exit 0", "user namespaces available", "nsbox-dependent tests run"},
	} {
		f.write(filepath.Join(f.stub, "unshare"), "#!/bin/sh\n"+tc.script+"\n", 0700)
		out, rc := f.command("bash", filepath.Join(f.root, "ci/remote_gate_driver.sh"), "--sandbox-note")
		if rc != 0 || !strings.Contains(out, tc.want) || !strings.Contains(out, tc.reason) {
			t.Fatalf("%d %s", rc, out)
		}
	}
	f.noSSH()
}
