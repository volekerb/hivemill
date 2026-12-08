package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// A command is named in code: a fenced block or an inline span, which may wrap onto the next line.
	docsFence   = regexp.MustCompile("(?ms)^[ \t]*```[^\n]*\n(.*?)^[ \t]*```")
	docsSpan    = regexp.MustCompile("`(?:[^`\n]|\n[^`\n])+`")
	docsCommand = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])hivemill[ \t\n]+([a-z][a-z|-]*)`)
	// The pattern characters are matched so that a glob or placeholder is not read as the file before it.
	docsRolePath = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(roles/[A-Za-z0-9_./<>{}*-]+)`)
	// The output of `hivemill --version`, which is not a command.
	docsVersionLine = regexp.MustCompile(`hivemill (?:dev|v[0-9]\S*) \(git `)
)

func docsHivemillCommands(text string) (words []string) {
	text = docsVersionLine.ReplaceAllString(text, "")
	var code []string
	for _, m := range docsFence.FindAllStringSubmatch(text, -1) {
		code = append(code, strings.Split(m[1], "\n")...)
	}
	code = append(code, docsSpan.FindAllString(docsFence.ReplaceAllString(text, ""), -1)...)
	for _, c := range code {
		c = strings.ReplaceAll(c, `\|`, "|") // a pipe inside a Markdown table
		for _, m := range docsCommand.FindAllStringSubmatch(c, -1) {
			words = append(words, strings.Split(strings.Trim(m[1], "|"), "|")...)
		}
	}
	return words
}

func docsRoleFiles(text string) (paths []string) {
	for _, m := range docsRolePath.FindAllStringSubmatch(text, -1) {
		if p := strings.TrimRight(m[1], "."); !strings.ContainsAny(p, "<>{}*") {
			paths = append(paths, p)
		}
	}
	return paths
}

func docsHistorical(text string) bool {
	lines := strings.SplitN(text, "\n", 11)
	return slices.ContainsFunc(lines[:min(len(lines), 10)], func(l string) bool { return strings.HasPrefix(l, "Historical:") })
}

func TestDocsCommandsAndRolesExist(t *testing.T) {
	var out, errs bytes.Buffer
	if code := Main([]string{"--help"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("--help exited %d: %s", code, errs.String())
	}
	var known []string
	for _, part := range strings.Split(strings.TrimPrefix(strings.TrimSpace(out.String()), "usage: hivemill "), " | ") {
		word, _, _ := strings.Cut(part, " ")
		known = append(known, word)
	}
	known = append(known, rolesHidden...) // dispatched, but left out of the usage text

	// The scan must see what it is meant to see, and only that.
	sample := "the hivemill repo\n`hivemill one`, `x/hivemill two|three`, `hivemill\nfour`\n```sh\nhivemill five # hivemill six\n```\n`hivemill dev (git unknown)` `hivemill v1.2.3 (git unknown)` `hivemill v0.6.0-rc1+dirty (git unknown)`\n"
	if got := docsHivemillCommands(sample); !slices.Equal(got, []string{"five", "six", "one", "two", "three", "four"}) {
		t.Fatalf("command scan: %q", got)
	}
	sample = "(roles/a.md) `~/factory/roles/b/c.json.in`. per-roles/no roles/*.md roles/<role>.md roles/d."
	if got := docsRoleFiles(sample); !slices.Equal(got, []string{"roles/a.md", "roles/b/c.json.in", "roles/d"}) {
		t.Fatalf("role file scan: %q", got)
	}
	if !docsHistorical("# t\n\nHistorical: gone.\n") || docsHistorical("# t\nmarked `Historical:` pages\n") || docsHistorical("# t"+strings.Repeat("\n", 10)+"Historical: late\n") {
		t.Fatal("the Historical: marker counts in the first 10 lines only")
	}

	root := filepath.Join("..", "..", "..")
	docs := filepath.Join(root, "docs")
	commands, files := 0, 0
	err := filepath.WalkDir(docs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel, _ := filepath.Rel(docs, path); rel == "releases" || rel == "adr" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(data)
		if docsHistorical(text) {
			return nil
		}
		for _, word := range docsHivemillCommands(text) {
			commands++
			if !slices.Contains(known, word) {
				t.Errorf("%s names %q, which hivemill does not have", path, "hivemill "+word)
			}
		}
		for _, p := range docsRoleFiles(text) {
			files++
			if _, err := os.Stat(filepath.Join(root, p)); errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s names %s, which does not exist", path, p)
			} else if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if commands == 0 || files == 0 {
		t.Fatalf("scan found %d commands and %d role files under docs/", commands, files)
	}
}
