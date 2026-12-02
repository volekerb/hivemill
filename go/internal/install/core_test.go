package install

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func coreFixture(t *testing.T, darwin bool) (*fakeHost, *Ctx) {
	t.Helper()
	f := newFake(t)
	f.tools["hc"] = false
	key := "x86_64"
	members := map[string]byte{"herdr-core": tar.TypeReg}
	if darwin {
		f.goos, f.machine, key = "darwin", "aarch64", "darwin/aarch64"
		members = map[string]byte{}
		for _, name := range []string{"Contents/Info.plist", "Contents/CodeResources", "Contents/_CodeSignature/CodeResources", "Contents/MacOS/herdr-core"} {
			members["Herdr Core.app/"+name] = tar.TypeReg
		}
	}
	archive := filepath.Join(t.TempDir(), "core.tar.gz")
	writeTarGz(t, archive, members, "verified fixture")
	data, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	asset := CoreAssets[key]
	asset.Size, asset.SHA256 = int64(len(data)), shaHex(data)
	pinTest(t, CoreAssets, key, asset)
	f.assets[asset.URL] = data
	c := NewCtx(f, &Args{}, &bytes.Buffer{}, false)
	c.tmp = t.TempDir()
	if err := os.MkdirAll(c.bindir, 0755); err != nil {
		t.Fatal(err)
	}
	return f, c
}

func TestCorePreservesExistingAndRefusesConflicts(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		rc           int
		file         string
		wantErr      bool
	}{
		{"existing", "hc 0.1.22", 0, "", false},
		{"other command", "unrelated tool", 0, "", true},
		{"broken link", "", 127, "hc", true},
		{"existing binary", "", 127, "herdr-core", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			c := NewCtx(f, &Args{}, &bytes.Buffer{}, false)
			f.rules = func(a []string) (int, string, bool) { return tc.rc, tc.output, true }
			if tc.file != "" {
				if err := os.MkdirAll(c.bindir, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("missing", filepath.Join(c.bindir, tc.file)); err != nil {
					t.Fatal(err)
				}
			}
			_, err := installCore(c)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error=%v", err)
			}
			if len(f.downs) != 0 || len(f.muts) != 0 {
				t.Fatal("existing installation modified")
			}
		})
	}
}

func TestCoreLinuxVerifiedInstallAndRefusal(t *testing.T) {
	for _, mode := range []string{"success", "size", "hash", "cannot run"} {
		t.Run(mode, func(t *testing.T) {
			f, c := coreFixture(t, false)
			asset := CoreAssets["x86_64"]
			switch mode {
			case "size":
				f.assets[asset.URL] = []byte("short")
			case "hash":
				f.assets[asset.URL][0] ^= 1
			}
			f.rules = func(a []string) (int, string, bool) {
				if a[0] == filepath.Join(c.bindir, "herdr-core") {
					if mode == "cannot run" {
						return 1, "", true
					}
					return 0, "hc 0.1.23", true
				}
				return 0, "", false
			}
			_, err := installCore(c)
			link := filepath.Join(c.bindir, "hc")
			if mode != "success" {
				if err == nil || f.Exists(link) {
					t.Fatalf("err=%v linked=%v", err, f.Exists(link))
				}
				if mode != "cannot run" && f.Exists(filepath.Join(c.bindir, "herdr-core")) {
					t.Fatal("unverified binary installed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.Readlink(link)
			if err != nil || got != filepath.Join(c.bindir, "herdr-core") {
				t.Fatalf("link=%q err=%v", got, err)
			}
			st, err := os.Stat(link)
			if err != nil || st.Mode()&0111 == 0 {
				t.Fatalf("not executable: %v", err)
			}
		})
	}
}

func TestCoreMacRequiresSignatureBeforeBundleInstall(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid", true: "valid"}[valid], func(t *testing.T) {
			f, c := coreFixture(t, true)
			verified, installed := false, false
			f.rules = func(a []string) (int, string, bool) {
				if a[0] == "/usr/bin/codesign" {
					if !strings.Contains(strings.Join(a, " "), "2W9652Q7QR") {
						t.Fatal("missing signer requirement")
					}
					verified = valid
					if !valid {
						return 1, "invalid signature", true
					}
					return 0, "", true
				}
				if len(a) > 1 && a[1] == "--hc-install-bundle" {
					if !verified {
						t.Fatal("bundle install before signature validation")
					}
					installed = true
					return 0, "", true
				}
				if a[0] == filepath.Join(c.bindir, "herdr-core") {
					return 0, "hc 0.1.23", true
				}
				return 0, "", false
			}
			_, err := installCore(c)
			if valid && (err != nil || !installed) {
				t.Fatalf("installed=%v err=%v", installed, err)
			}
			if !valid && (err == nil || installed || f.Exists(filepath.Join(c.bindir, "hc"))) {
				t.Fatal("invalid signature accepted")
			}
		})
	}
}

func TestCheckReportsMissingNativeCore(t *testing.T) {
	f := newFake(t)
	f.tools["hc"] = false
	f.login(t)
	rc, out, _ := runMain(t, f, "--check", "--no-systemd")
	if rc != 3 || !strings.Contains(out, "missing hc herdr-core is required") {
		t.Fatalf("rc=%d output=%s", rc, out)
	}
	if len(f.muts) != 0 || len(f.downs) != 0 {
		t.Fatal("check mutated the system")
	}
}
