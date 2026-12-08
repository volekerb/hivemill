package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallWrapper(t *testing.T) {
	wrapper, err := os.ReadFile("../../../plugins/hivemill/scripts/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"source", "build-fails", "packaged"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			scripts := filepath.Join(root, "plugins/hivemill/scripts")
			bin := filepath.Join(root, "bin")
			tmp := filepath.Join(root, "tmp")
			for _, d := range []string{scripts, bin, tmp} {
				if err := os.MkdirAll(d, 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(p, text string) {
				t.Helper()
				if err := os.WriteFile(p, []byte(text), 0700); err != nil {
					t.Fatal(err)
				}
			}
			entry := filepath.Join(scripts, "install.sh")
			write(entry, string(wrapper))
			write(filepath.Join(scripts, "install"), "#!/bin/sh\nprintf 'packaged:%s\\n' \"$@\"\nexit 19\n")
			if mode != "packaged" {
				src := filepath.Join(root, "go/cmd/hivemill-install")
				if err := os.MkdirAll(src, 0700); err != nil {
					t.Fatal(err)
				}
				write(filepath.Join(src, "main.go"), "package main\n")
				write(filepath.Join(root, "go/go.mod"), "module example.test/installer\n")
			}
			goStub := `#!/bin/sh
[ "$1" = version ] && { echo 'go version go1.27.0 linux/amd64'; exit 0; }
[ "$GOWORK" = off ] && [ -z "$GOFLAGS" ] || exit 92
[ "$1" = build ] && [ "$2" = -buildvcs=false ] && [ "$3" = -o ] && [ "$5" = ./cmd/hivemill-install ] || exit 93
cat > "$4" <<'BIN'
#!/bin/sh
printf 'source:%s\n' "$@"
printf 'plugin:%s\n' "$HIVEMILL_PLUGIN_ROOT"
exit 17
BIN
chmod 700 "$4"
`
			if mode == "build-fails" {
				goStub = "#!/bin/sh\n[ \"$1\" = version ] && { echo 'go version go1.27.0 linux/amd64'; exit 0; }\nexit 23\n"
			}
			write(filepath.Join(bin, "go"), goStub)
			cmd := exec.Command("/bin/sh", entry, "one argument", "--check")
			cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin", "HOME="+root, "HIVEMILL_GO=", "TMPDIR="+tmp, "GOWORK=invalid", "GOFLAGS=-invalid")
			out, err := cmd.CombinedOutput()
			want := 17
			if mode == "packaged" {
				want = 19
			}
			if mode == "build-fails" {
				want = 23
			}
			if err == nil || cmd.ProcessState.ExitCode() != want {
				t.Fatalf("exit: %v, output: %s", err, out)
			}
			if mode == "source" && (!strings.Contains(string(out), "source:one argument\nsource:--check\n") || !strings.Contains(string(out), "plugin:"+scripts+"/..")) {
				t.Fatalf("lost args or plugin root: %s", out)
			}
			if mode == "build-fails" && len(out) != 0 {
				t.Fatalf("build failure unexpectedly ran fallback: %s", out)
			}
			if mode == "packaged" && !strings.Contains(string(out), "packaged:one argument\npackaged:--check\n") {
				t.Fatalf("fallback args: %s", out)
			}
			entries, err := os.ReadDir(tmp)
			if err != nil || len(entries) != 0 {
				t.Fatalf("temporary build leaked: %v %v", entries, err)
			}
		})
	}
}
