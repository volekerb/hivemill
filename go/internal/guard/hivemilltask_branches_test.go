package guard

import "testing"

// T-2406: a task session may run the read-only `hivemill branches audit`; every other branches form stays refused.
func TestTaskHivemillAllowsBranchesAudit(t *testing.T) {
	clearTermsEnv(t)
	for _, cmd := range []string{"hivemill branches audit", "hivemill branches audit --json"} {
		if err := Check(cmd, "/", "coder", false); err != nil {
			t.Errorf("%q refused: %v", cmd, err)
		}
	}
	for _, cmd := range []string{"hivemill branches", "hivemill branches delete x", "hivemill branches prune", "hivemill branches --audit", "./bin/hivemill branches audit"} {
		if err := Check(cmd, "/", "coder", false); err == nil {
			t.Errorf("%q allowed, want refused", cmd)
		}
	}
	for _, cmd := range []string{"timeout 5 hivemill branches prune", "env hivemill branches delete x"} {
		if err := Check(cmd, "/", "coder", false); err == nil {
			t.Errorf("wrapped %q allowed, want refused", cmd)
		}
	}
}
