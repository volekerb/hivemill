//go:build unix

package hm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// The process table for reap.go: /proc on linux, ps and lsof on darwin (and the other unixes with them).

func listProcs() ([]procInfo, error) {
	if runtime.GOOS == "linux" {
		return listProcfs()
	}
	out, err := psOut("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,lstart=")
	if err != nil {
		return nil, err
	}
	var procs []procInfo
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		pgid, e3 := strconv.Atoi(f[2])
		if e1 == nil && e2 == nil && e3 == nil {
			procs = append(procs, procInfo{pid: pid, ppid: ppid, pgid: pgid, zombie: strings.HasPrefix(f[3], "Z"), start: lstart(f[4:])})
		}
	}
	return procs, nil
}

// lstart joins the fields of ps's lstart column into one token ("" when there are none).
func lstart(f []string) string { return strings.Join(f, "_") }

// procStart reads the start time of pid: /proc/<pid>/stat starttime (clock ticks since boot) on linux, ps lstart
// elsewhere. It returns errProcGone when no such process exists.
func procStart(pid int) (string, error) {
	if pid <= 0 {
		return "", errProcGone
	}
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if os.IsNotExist(err) {
			return "", errProcGone
		}
		if err != nil {
			return "", err
		}
		if st := statStart(b); st != "" {
			return st, nil
		}
		return "", fmt.Errorf("/proc/%d/stat: no start time", pid)
	}
	out, err := psOut("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	st := lstart(strings.Fields(out))
	if st == "" {
		var ee *exec.ExitError
		if err == nil || errors.As(err, &ee) { // ps exits 1 and prints nothing for a pid it does not find
			return "", errProcGone
		}
		return "", err
	}
	return st, nil
}

// statStart is field 22 (starttime) of a /proc/<pid>/stat line, "" when it cannot be parsed.
func statStart(b []byte) string {
	i := bytes.LastIndexByte(b, ')') // comm may hold spaces and parentheses
	if i < 0 {
		return ""
	}
	f := strings.Fields(string(b[i+1:])) // f[0] is field 3 (state)
	if len(f) < 20 {
		return ""
	}
	if _, err := strconv.ParseUint(f[19], 10, 64); err != nil {
		return ""
	}
	return f[19]
}

func listProcfs() ([]procInfo, error) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var procs []procInfo
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue // gone
		}
		// pid (comm) state ppid pgrp ...; comm may hold spaces and parentheses
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(b[i+1:]))
		if len(f) < 3 {
			continue
		}
		ppid, e1 := strconv.Atoi(f[1])
		pgid, e2 := strconv.Atoi(f[2])
		if e1 == nil && e2 == nil {
			procs = append(procs, procInfo{pid: pid, ppid: ppid, pgid: pgid, zombie: f[0] == "Z" || f[0] == "X", start: statStart(b)})
		}
	}
	return procs, nil
}

// procCwds maps pid to cwd for the processes it can read.
func procCwds(procs []procInfo) map[int]string {
	out := map[int]string{}
	if runtime.GOOS == "linux" {
		for _, p := range procs {
			if c, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(p.pid), "cwd")); err == nil {
				out[p.pid] = c
			}
		}
		return out
	}
	// lsof exits 1 when some process could not be read; its output still holds the others
	text, _ := psOut("lsof", "-n", "-P", "-w", "-a", "-d", "cwd", "-Fpn", "-u", strconv.Itoa(os.Getuid()))
	pid := 0
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			pid, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "n") && pid > 0:
			out[pid] = line[1:]
		}
	}
	return out
}

// procMarked reports whether pid carries exactly the run marker <task>/<round> in its environment; false when it
// cannot be read.
func procMarked(pid int, marker string) bool {
	_, _, ok := parseMarker(marker)
	return ok && procMarker(pid) == marker
}

// procMarker is the run marker in pid's environment; "" when it has none or the environment cannot be read.
func procMarker(pid int) string {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
		if err != nil {
			return ""
		}
		return envMarker(strings.Split(string(b), "\x00"))
	}
	// ps -E appends the environment to the command line: read both and keep what follows the command
	cmdline, err := psOut("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid))
	if err != nil {
		return ""
	}
	withEnv, err := psOut("ps", "-ww", "-E", "-o", "command=", "-p", strconv.Itoa(pid))
	cmdline, withEnv = strings.TrimRight(cmdline, "\n"), strings.TrimRight(withEnv, "\n")
	envText, ok := strings.CutPrefix(withEnv, cmdline)
	if err != nil || !ok {
		return ""
	}
	return envMarker(strings.Fields(envText))
}

func psOut(argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	return string(out), err
}
