//go:build unix

package hm

import (
	"bytes"
	"context"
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
	out, err := psOut("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=")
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
			procs = append(procs, procInfo{pid: pid, ppid: ppid, pgid: pgid, zombie: strings.HasPrefix(f[3], "Z")})
		}
	}
	return procs, nil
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
			procs = append(procs, procInfo{pid: pid, ppid: ppid, pgid: pgid, zombie: f[0] == "Z" || f[0] == "X"})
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

// procMarked reports whether pid carries the marker of a run of task in its environment.
func procMarked(pid int, task string) bool {
	if runtime.GOOS == "linux" {
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "environ"))
		return err == nil && markedEnv(strings.Split(string(b), "\x00"), task)
	}
	// ps -E appends the environment to the command line: read both and keep what follows the command
	cmdline, err := psOut("ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid))
	if err != nil {
		return false
	}
	withEnv, err := psOut("ps", "-ww", "-E", "-o", "command=", "-p", strconv.Itoa(pid))
	cmdline, withEnv = strings.TrimRight(cmdline, "\n"), strings.TrimRight(withEnv, "\n")
	envText, ok := strings.CutPrefix(withEnv, cmdline)
	return err == nil && ok && markedEnv(strings.Fields(envText), task)
}

func psOut(argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
	return string(out), err
}
