package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var readmeCommand = regexp.MustCompile(`\bhivemill[ \t]+([a-z][a-z-]*)`)

// unlistedReadmeCommands returns the command words text names after "hivemill" that are neither listed at the top
// level of usage nor in rolesHidden, and how many mentions it read.
func unlistedReadmeCommands(text, usage string) (unlisted []string, mentions int) {
	var top []string
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimSpace(usage), "usage: hivemill "), " | ") {
		word, _, _ := strings.Cut(part, " ")
		top = append(top, word)
	}
	found := readmeCommand.FindAllStringSubmatch(text, -1)
	for _, m := range found {
		if !slices.Contains(top, m[1]) && !slices.Contains(rolesHidden, m[1]) {
			unlisted = append(unlisted, m[1])
		}
	}
	return unlisted, len(found)
}

func TestReadmeCommandsExist(t *testing.T) {
	var out, errs bytes.Buffer
	if code := Main([]string{"--help"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("--help exited %d: %s", code, errs.String())
	}
	// "status" is only a subcommand, so it must not pass as a command.
	if bad, _ := unlistedReadmeCommands("`hivemill nope`, hivemill status, `hivemill report`", out.String()); !slices.Equal(bad, []string{"nope", "status"}) {
		t.Fatalf("scan of known-bad text: got %q", bad)
	}
	readme, err := os.ReadFile(filepath.Join("..", "..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	unlisted, mentions := unlistedReadmeCommands(string(readme), out.String())
	if mentions == 0 {
		t.Fatal("found no hivemill command in README.md")
	}
	for _, word := range unlisted {
		t.Errorf("README.md names %q, which is neither in hivemill --help nor a hidden command", "hivemill "+word)
	}
}
