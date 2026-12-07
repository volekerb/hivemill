package hm

import (
	"strings"
	"testing"
)

func TestMergeIdentityReadFailsClosed(t *testing.T) {
	t.Parallel()
	const address = "1+t@users.noreply.github.com"
	const valid = address + "\t" + address
	for _, tc := range []struct {
		name string
		rc   int
		out  string
	}{
		{"command failed", 128, ""},
		{"partial output on failure", 128, valid},
		{"missing committer", 0, address},
		{"extra field", 0, valid + "\textra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newT3(t, t3Clean)
			git := f.r.Tools.Git
			f.r.Tools.Git = func(dir string, args ...string) (int, string, string) {
				if len(args) > 1 && args[0] == "log" && args[1] == "--format=%ae%x09%ce" {
					return tc.rc, tc.out, "private command diagnostic"
				}
				return git(dir, args...)
			}
			f.r.Merge(f.run)
			if len(f.merges) != 0 || f.run.State != Merging || !strings.Contains(f.run.MergeHold, "commit identities") {
				t.Fatalf("state %s, hold %q, merges %v", f.run.State, f.run.MergeHold, f.merges)
			}
			if strings.Contains(f.run.MergeHold, "private command diagnostic") {
				t.Fatal("hold exposed command output")
			}
			f.r.Tools.Git = git
			f.r.Merge(f.run)
			if f.run.State != Merged || len(f.merges) != 1 {
				t.Fatalf("recovered read: state %s, hold %q, merges %v", f.run.State, f.run.MergeHold, f.merges)
			}
		})
	}
}
