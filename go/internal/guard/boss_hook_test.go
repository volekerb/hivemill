package guard

import (
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBossHookWrapper(t *testing.T) {
	root := filepath.Join(t.TempDir(), "checkout with spaces")
	hooks := filepath.Join(root, "roles", "hooks")
	home := t.TempDir()
	lib := filepath.Join(home, ".local", "lib", "factory")
	for _, dir := range []string{hooks, lib, filepath.Join(root, "run")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"boss-inbox", "worker-guard"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "roles", "hooks", name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(hooks, name), b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	put := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(root, "run", "guard_impl"), "go test-hash\n")
	put(filepath.Join(lib, "worker-guard.stamp"), "test-hash\n")
	bin := filepath.Join(lib, "worker-guard")
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	invoke := func() runResult { return runCmd(t, env, "not JSON", "sh", filepath.Join(hooks, "boss-inbox")) }
	if got := invoke(); got.code != 0 || got.stdout != "" {
		t.Fatalf("missing binary blocked: %+v", got)
	}
	put(bin, "#!/bin/sh\n[ \"$1\" = --py-hook ] && [ \"$3\" = --boss-inbox ] || exit 9\nprintf 'context'\n")
	if got := invoke(); got.code != 0 || got.stdout != "context" {
		t.Fatalf("mode not dispatched: %+v", got)
	}
	put(filepath.Join(lib, "worker-guard.stamp"), "stale\n")
	if got := invoke(); got.code != 0 || got.stdout != "" {
		t.Fatalf("stale binary ran: %+v", got)
	}
	put(filepath.Join(lib, "worker-guard.stamp"), "test-hash\n")
	for _, script := range []string{"exit 2", "exit 7", "kill -TERM $$"} {
		put(bin, "#!/bin/sh\n"+script+"\n")
		if got := invoke(); got.code != 0 || got.stdout != "" {
			t.Fatalf("failed context blocked: %+v", got)
		}
	}
	// The ordinary permission shim still blocks the very same failing binary.
	got := runCmd(t, env, "{}", "sh", filepath.Join(hooks, "worker-guard"), "--role", "boss")
	if got.code != 2 {
		t.Fatalf("permission shim no longer fails closed: %+v", got)
	}
}

func TestBossSettingsNativeInbox(t *testing.T) {
	text, err := gtSettingsFromDir("../../../roles", "boss", "/fixture/live", "/fixture/home", "/fixture/config")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct {
		Env         map[string]string              `json:"env"`
		Permissions struct{ Allow, Deny []string } `json:"permissions"`
		Hooks       map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			}
		} `json:"hooks"`
	}
	if err = json.Unmarshal([]byte(text), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.Env["FACTORY_ROLE"] != "boss" || len(settings.Permissions.Allow) == 0 || len(settings.Permissions.Deny) == 0 {
		t.Fatal("role or permissions lost")
	}
	count := 0
	for _, group := range settings.Hooks["UserPromptSubmit"] {
		for _, hook := range group.Hooks {
			if strings.HasSuffix(hook.Command, "roles/hooks/boss-inbox") {
				count++
			}
			if strings.Contains(hook.Command, "python") {
				t.Fatal("Python hook remains")
			}
		}
	}
	if count != 1 {
		t.Fatalf("inbox hooks: %d", count)
	}
}

func TestBossNativeInboxAcknowledgesMail(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(dir, "hivemill"), "../../cmd/hivemill")
	cmd.Env = append(os.Environ(), "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "db", "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE agents(name TEXT,role TEXT,started TEXT,pane_id TEXT,status TEXT);
 CREATE TABLE messages(id INTEGER PRIMARY KEY,sender TEXT,recipient TEXT,kind TEXT,subject TEXT,body TEXT,goal_id TEXT,task_id TEXT,created TEXT,read_at TEXT);
 INSERT INTO agents VALUES ('boss','boss',NULL,NULL,'live');
 INSERT INTO messages VALUES(1,'sender','boss','msg','fixture subject','fixture body',NULL,NULL,'2026-12-01T10:00:00Z',NULL);`)
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + dir + ":" + os.Getenv("PATH"), "HOME=" + home, "FACTORY_HOME=" + home, "FACTORY_AGENT=boss", "HIVEMILL_COORDINATOR=off"}
	got := runCmd(t, env, "not JSON", guardBinary(t), "--boss-inbox")
	if got.code != 0 || !strings.Contains(got.stdout, "fixture subject") {
		t.Fatalf("native chain: %+v", got)
	}
	var read bool
	if err = db.QueryRow("SELECT read_at IS NOT NULL FROM messages WHERE id=1").Scan(&read); err != nil || !read {
		t.Fatal("mail not acknowledged", err)
	}
	got = runCmd(t, env, "{}", guardBinary(t), "--boss-inbox")
	if got.code != 0 || got.stdout != "" {
		t.Fatalf("empty inbox: %+v", got)
	}
}
