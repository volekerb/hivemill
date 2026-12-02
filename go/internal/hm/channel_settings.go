package hm

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"factory/go/internal/shlex"
)

// stableSettings routes direct native hook commands and the known guard shim.
// Other settings strings and shell programs are preserved, not reinterpreted.
func stableSettings(text string, e Env, stable string) (string, error) {
	if !filepath.IsAbs(stable) {
		return "", fmt.Errorf("stable settings need an absolute binary path")
	}
	if !json.Valid([]byte(text)) {
		return "", fmt.Errorf("invalid settings JSON")
	}
	self, err := SelfBinary()
	if err != nil {
		return "", err
	}
	var doc any
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", err
	}
	rewrite := func(command string) string {
		shim := "sh " + GuardShim(e.Home)
		if command == shim || strings.HasPrefix(command, shim+" ") {
			return StandaloneGuardCommand(stable, e.Home) + strings.TrimPrefix(command, shim)
		}
		for _, bin := range []string{filepath.Join(e.UserHome, ".local", "bin", "hivemill"), self, "hivemill"} {
			for _, prefix := range []string{shlex.Quote(bin), bin, `"` + bin + `"`} {
				if command == prefix || strings.HasPrefix(command, prefix+" ") {
					return shlex.Quote(stable) + strings.TrimPrefix(command, prefix)
				}
			}
		}
		return command
	}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, v := range x {
				if k == "command" {
					if cmd, ok := v.(string); ok {
						x[k] = rewrite(cmd)
						continue
					}
				}
				walk(v)
			}
		case []any:
			for _, v := range x {
				walk(v)
			}
		}
	}
	walk(doc)
	data, err := json.Marshal(doc)
	return string(data), err
}
