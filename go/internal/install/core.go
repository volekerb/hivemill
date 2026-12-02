package install

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const coreVersion = "0.1.23"
const coreRelease = "https://releases.herdr.dev/core/" + coreVersion

// CoreAssets pins the official versioned manifest's hashes and verified sizes.
// Existing hc installations are never upgraded by the Hivemill installer.
var CoreAssets = map[string]Asset{
	"x86_64":         {coreRelease + "/herdr-core-linux-x86_64.tar.gz", 3407044, "c2779a183d8dae5183e08a3492b7fcb24e95d5da26386428365a884a9c02066d"},
	"aarch64":        {coreRelease + "/herdr-core-linux-aarch64.tar.gz", 3132165, "7ea2d4a3ed1d5b8b93331f72666aabf6e219dc73c1791a84ab4ff4a6ef93483d"},
	"darwin/aarch64": {coreRelease + "/herdr-core-macos-aarch64.tar.gz", 5610084, "42627cb9328d181b80aaa82f64e4f404fd7df12f9f8c723269d7208d5ea76d09"},
}

func coreVersionOK(out string) bool { return strings.HasPrefix(strings.TrimSpace(out), "hc ") }
func installCore(c *Ctx) (string, error) {
	rc, out := c.read([]string{"hc", "--version"}, 60*time.Second)
	if rc == 0 {
		if !coreVersionOK(out) {
			return "", stepf("hc on PATH is not herdr-core; resolve the command conflict before installing")
		}
		return "", nil
	}
	target := filepath.Join(c.bindir, "herdr-core")
	link := filepath.Join(c.bindir, "hc")
	for _, p := range []string{target, link} {
		if c.host.Exists(p) {
			return "", stepf("%s exists but hc does not run; repair it before installing (nothing overwritten)", p)
		}
	}
	as, err := assetFor(CoreAssets, c.host.GOOS(), c.host.Machine(), "herdr-core")
	if err != nil {
		return "", err
	}
	archive, err := fetchVerified(c, "herdr-core.tar.gz", as)
	if err != nil {
		return "", err
	}
	if c.plan {
		c.note("install verified herdr-core as " + link + " (macOS: verify and install the signed app bundle); do not start a core")
		return "hc " + coreVersion + " (size+sha256 verified)", nil
	}
	if c.host.GOOS() == "darwin" {
		// Only these regular files are extracted. Archive paths and symlinks are
		// never used to choose destinations outside this private staging directory.
		bundle := filepath.Join(c.tmp, "Herdr Core.app")
		for i, member := range []string{"Contents/Info.plist", "Contents/CodeResources", "Contents/_CodeSignature/CodeResources", "Contents/MacOS/herdr-core"} {
			dest := filepath.Join(bundle, member)
			if err := c.host.Mkdirs(filepath.Dir(dest)); err != nil {
				return "", err
			}
			extracted := filepath.Join(c.tmp, fmt.Sprintf("core-member-%d", i))
			if err := c.host.ExtractMember(archive, "Herdr Core.app/"+member, extracted); err != nil {
				return "", err
			}
			mode := uint32(0644)
			if member == "Contents/MacOS/herdr-core" {
				mode = 0755
			}
			if err := c.host.InstallFile(extracted, dest, os.FileMode(mode)); err != nil {
				return "", err
			}
		}
		if _, err := c.doDefault([]string{"/usr/bin/codesign", "--verify", "--strict", "-R", `=identifier "dev.herdr.core" and anchor apple generic and certificate leaf[subject.OU] = "2W9652Q7QR"`, bundle}, "verify Herdr Core.app signature"); err != nil {
			return "", err
		}
		binary := filepath.Join(bundle, "Contents", "MacOS", "herdr-core")
		if _, err := c.doDefault([]string{binary, "--hc-install-bundle", binary, target}, "install Herdr Core.app"); err != nil {
			return "", err
		}
	} else {
		src := filepath.Join(c.tmp, "core-binary")
		if err := c.host.ExtractMember(archive, "herdr-core", src); err != nil {
			return "", err
		}
		if err := c.host.InstallFile(src, target, 0755); err != nil {
			return "", err
		}
	}
	rc, out = c.read([]string{target, "--version"}, 60*time.Second)
	if rc != 0 || !coreVersionOK(out) {
		return "", stepf("installed herdr-core does not run; hc was not linked")
	}
	if c.host.Exists(link) {
		return "", stepf("hc appeared during installation; it was not overwritten")
	}
	if err := c.host.Symlink(target, link); err != nil {
		return "", err
	}
	return "hc " + coreVersion + " (size+sha256 verified)", nil
}
