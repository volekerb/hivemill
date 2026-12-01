package store

import (
	"fmt"
	"strings"
)

// ConfigDefault is one config key with its default.
type ConfigDefault struct{ Key, Value string }

// DefaultMap is DefaultConfig as a map.
func DefaultMap() map[string]string {
	m := make(map[string]string, len(DefaultConfig))
	for _, d := range DefaultConfig {
		m[d.Key] = d.Value
	}
	return m
}

// ValidateConfig refuses a config value the Go side does not accept. guard_impl takes only "go" since G-048: the
// Python guard and the shadow mode were removed, so python, shadow or any other word is an error naming the fix.
// Surrounding whitespace is ignored, as the Python side strips the value.
func ValidateConfig(key, value string) error {
	if key == "guard_impl" && strings.TrimSpace(value) != "go" {
		return fmt.Errorf("config guard_impl=%q is refused: only \"go\" is valid (python and shadow were removed in G-048); set it to go", value)
	}
	return nil
}
