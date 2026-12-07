package main

import (
	"fmt"
	"io"
	"runtime/debug"
)

// Version reporting must work before initialization and without git, Python,
// a source checkout, or permission to open a factory database.
func cmdVersion(args []string, out, errOut io.Writer) int {
	if len(args) != 0 {
		fmt.Fprintln(errOut, "usage: hivemill --version")
		return 2
	}
	info, _ := debug.ReadBuildInfo()
	fmt.Fprintln(out, versionText(info))
	return 0
}

func versionText(info *debug.BuildInfo) string {
	version := "dev"
	revision, modified := "", false
	if info != nil {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			version = v
		}
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				revision = setting.Value
			case "vcs.modified":
				modified = setting.Value == "true"
			}
		}
	}
	// The revision comes only from the executable's build info, never from git in
	// the working directory or the installed checkout.
	if revision == "" {
		revision = "unknown"
	} else if len(revision) > 12 {
		revision = revision[:12]
	}
	text := "hivemill " + version + " (git " + revision + ")"
	if modified {
		text += " modified"
	}
	return text
}
