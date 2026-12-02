package main

import (
	"bytes"
	"database/sql"
	"os"
	"os/user"
	"path/filepath"
	"testing"
)

func TestEvaluatorHomeAliases(t *testing.T) {
	base := t.TempDir()
	live := filepath.Join(base, "factory")
	configured := filepath.Join(base, "configured")
	cfg := filepath.Join(base, ".config", "factory")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "live_home"), []byte(configured+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "alias")
	if err := os.Symlink(live, link); err != nil {
		t.Fatal(err)
	}
	loop := filepath.Join(base, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{"", " ", live, live + "/", link, link + "/", live + "/../factory", configured, loop} {
		if err := evaluatorHomeAt([]string{"inbox"}, home, base); err == nil {
			t.Errorf("accepted %q", home)
		}
	}
	if err := evaluatorHomeAt([]string{"task", "list"}, filepath.Join(base, "trial"), base); err != nil {
		t.Fatal(err)
	}
}

func TestEvaluatorRefusesBeforeDatabaseAndForwarding(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	alias := filepath.Join(temp, "live-alias")
	if err := os.Symlink(filepath.Join(u.HomeDir, "factory"), alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ROLE", "evaluator")
	t.Setenv("HOME", temp)
	t.Setenv("HIVEMILL_COORDINATOR", "must-not-contact")
	for _, home := range []string{"", " ", alias, alias + "/"} {
		t.Setenv("FACTORY_HOME", home)
		for _, args := range [][]string{{"task", "list"}, {"inbox"}, {"init", "--home", filepath.Join(temp, "forbidden")}, {"local", "trust", temp}} {
			var out, errs bytes.Buffer
			if _, done := preMain(args, bytes.NewReader(nil), &out, &errs); done {
				t.Fatal("evaluator forwarded or ran locally")
			}
			if code := Main(args, bytes.NewReader(nil), &out, &errs); code != 3 {
				t.Fatalf("%q %v: %d %s", home, args, code, errs.String())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(temp, "forbidden")); !os.IsNotExist(err) {
		t.Fatal("refused init touched destination", err)
	}
	if _, err := os.Stat(filepath.Join(temp, "factory")); !os.IsNotExist(err) {
		t.Fatal("spoofed HOME gained database", err)
	}
}

func TestEvaluatorTemporaryHomeAndOperationDenials(t *testing.T) {
	c, home := standalone(t)
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, role := range []string{"evaluator", "scout"} {
		if _, err := db.Exec("INSERT INTO agents(name,role,status) VALUES(?,?,'live')", role, role); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FACTORY_ROLE", role)
		t.Setenv("FACTORY_AGENT", role)
		c.ok("task", "list")
		for _, args := range [][]string{{"spawn", "coder"}, {"tick"}, {"judge", "T-0001", "--merge"}, {"verdict", "T-0001", "--pass"}, {"plan", "G-001", "x"}, {"task", "add", "--goal", "G-001", "--title", "x"}, {"lesson", "add", "--title", "x", "--rule", "y"}, {"goal", "new", "--title", "x"}} {
			if code, _, errs := c.run("", args...); code != 3 {
				t.Fatalf("%s %v: %d %s", role, args, code, errs)
			}
		}
	}
	t.Setenv("FACTORY_ROLE", "evaluator")
	t.Setenv("HIVEMILL_COORDINATOR", "must-not-contact")
	var output bytes.Buffer
	if _, done := preMain([]string{"inbox"}, bytes.NewReader(nil), &output, &output); done {
		t.Fatal("temporary evaluator home forwarded")
	}
	target := filepath.Join(t.TempDir(), "forbidden")
	if code, _, _ := c.run("", "init", "--home", target); code != 3 {
		t.Fatal("alternate home accepted", code)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal("alternate home touched", err)
	}
	t.Setenv("FACTORY_ROLE", "coder")
	if err := evaluatorHomeCheck([]string{"task", "list"}); err != nil {
		t.Fatal("other role affected", err)
	}
}
