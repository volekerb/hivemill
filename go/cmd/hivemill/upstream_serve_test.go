package main

import (
	"strings"
	"testing"
)

func TestUpstreamServeCommandRefusesOnOneLine(t *testing.T) {
	t.Setenv("FACTORY_HOME", t.TempDir())
	for _, command := range []string{"", "id; rm -rf x"} {
		t.Setenv("SSH_ORIGINAL_COMMAND", command)
		var out, errs strings.Builder
		code := Main([]string{"upstream", "serve"}, strings.NewReader(""), &out, &errs)
		if code != 3 || out.Len() != 0 || strings.Count(errs.String(), "\n") != 1 {
			t.Errorf("%q: exit %d, stdout %q, stderr %q", command, code, out.String(), errs.String())
		}
	}
}
