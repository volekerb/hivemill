package workercred

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestShimExecEnvironmentAndArguments(t *testing.T) {
	env := []string{"GH_TOKEN=zz-worker", "GH_CONFIG_DIR=/owner-config", "GITHUB_TOKEN=zz-owner", "GH_ENTERPRISE_TOKEN=zz-other", "GITHUB_ENTERPRISE_TOKEN=zz-other2", "KEPT=yes"}
	var out, errs bytes.Buffer
	called := false
	code := Run([]string{"gh-shim", "/bin/gh", "/worker-config", "pr", "view", "--help"}, env, nil, &out, &errs, func(path string, args, env []string) error {
		called = true
		if path != "/bin/gh" || !reflect.DeepEqual(args, []string{"/bin/gh", "pr", "view", "--help"}) {
			t.Fatal("arguments changed")
		}
		want := []string{"GH_CONFIG_DIR=/worker-config", "GH_PROMPT_DISABLED=1", "GH_TOKEN=zz-worker", "KEPT=yes"}
		if !reflect.DeepEqual(env, want) {
			t.Fatal("credential environment not isolated")
		}
		return errors.New("private exec diagnostic")
	})
	if !called || code != 4 || out.Len() != 0 || errs.String() != "cannot run worker gh executable\n" {
		t.Fatalf("result %d %q %q", code, out.String(), errs.String())
	}
}

func TestShimRefusesBeforeExec(t *testing.T) {
	for _, tc := range []struct{ args, env []string }{
		{[]string{"gh-shim", "/bin/gh", "/worker"}, nil},
		{[]string{"gh-shim", "/bin/gh", "/worker"}, []string{"GH_TOKEN=bad token"}},
		{[]string{"gh-shim", "gh", "/worker"}, []string{"GH_TOKEN=zz-worker"}},
		{[]string{"gh-shim", "/bin/gh", "relative"}, []string{"GH_TOKEN=zz-worker"}},
	} {
		var out, errs bytes.Buffer
		code := Run(tc.args, tc.env, nil, &out, &errs, func(string, []string, []string) error { t.Fatal("refused shim executed"); return nil })
		if code != 4 || out.Len() != 0 || strings.Contains(errs.String(), "zz-worker") {
			t.Fatal("unsafe refusal")
		}
	}
}

func TestCredentialCommandDispatch(t *testing.T) {
	var out, errs bytes.Buffer
	code := Run([]string{"git-credential", "org/repo", "get"}, []string{"GH_TOKEN=zz-worker"}, strings.NewReader("protocol=https\nhost=github.com\npath=org/repo\n"), &out, &errs, nil)
	if code != 0 || out.String() != "username=x-access-token\npassword=zz-worker\n" || errs.Len() != 0 {
		t.Fatal("helper command failed")
	}
	out.Reset()
	errs.Reset()
	if Run([]string{"unknown-private-input"}, nil, nil, &out, &errs, nil) != 2 || out.Len() != 0 || strings.Contains(errs.String(), "unknown-private-input") {
		t.Fatal("usage leaked input")
	}
}
