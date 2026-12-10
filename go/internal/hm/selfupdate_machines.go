package hm

// G-094 step 5: after `hivemill update` installs a build, push it to every clone-mode session machine that has no
// active run. It reuses the binary and guard install of `machine add`, never its coordinator, settings or config writes.
// A failed push leaves the machine on its old build and is retried on the next pass, at most machineUpdateTries times
// per commit, then one owner alert names the machine.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"time"
)

const machineUpdateTries = 3

// MachineFail is the failed pushes of one commit to one machine.
type MachineFail struct {
	Commit  string `json:"commit"`
	Count   int    `json:"count"`
	Alerted bool   `json:"alerted,omitempty"`
}

func readBuildRecord(state string) (BuildRecord, bool) {
	var rec BuildRecord
	b, err := os.ReadFile(filepath.Join(state, "build.json"))
	if err != nil || json.Unmarshal(b, &rec) != nil {
		return rec, false
	}
	return rec, true
}

// updateMachines is one pass over the clone-mode machines of session_machines, for the build at commit.
func (r *Runner) updateMachines(state, bin, commit string, out io.Writer) {
	if commit == "" {
		return
	}
	rec, ok := readBuildRecord(state)
	if !ok || r.Store == nil {
		return
	}
	busy := map[string]bool{}
	if runs, err := r.Store.Runs(); err == nil {
		for _, x := range runs {
			if x.cloned() && Active(x.State) {
				busy[x.Machine] = true
			}
		}
	}
	if rec.Machines == nil {
		rec.Machines = map[string]string{}
	}
	if rec.MachineFails == nil {
		rec.MachineFails = map[string]MachineFail{}
	}
	names := csv(r.Store.Cfg("session_machines"))
	sort.Strings(names)
	changed := false
	for _, m := range names {
		if m == localMachine || !validMachine(m) || !r.cloneMode(m) || rec.Machines[m] == commit {
			continue
		}
		if busy[m] {
			fmt.Fprintf(out, "machine %s: a run is active, it keeps its build until the run ends\n", m)
			continue
		}
		f := rec.MachineFails[m]
		if f.Commit == commit && f.Count >= machineUpdateTries {
			continue
		}
		from := rec.Machines[m]
		err := r.pushBuild(m, filepath.Join(bin, "hivemill"))
		result := "ok"
		changed = true
		if err != nil {
			result = "failed: " + firstLine(err.Error())
			if f.Commit != commit {
				f = MachineFail{Commit: commit}
			}
			f.Count++
			if f.Count >= machineUpdateTries && !f.Alerted {
				f.Alerted = true
				r.ownerAlert("hivemill-machine-update", fmt.Sprintf("machine %s stays on its old build: %d pushes of %s failed (%s)",
					m, f.Count, short(commit), firstLine(err.Error())))
			}
			rec.MachineFails[m] = f
		} else {
			rec.Machines[m] = commit
			delete(rec.MachineFails, m)
		}
		fmt.Fprintf(out, "machine %s: %s\n", m, result)
		_ = r.Log.Emit("machine.update", nil, Event{Data: map[string]any{"machine": m, "from": from, "to": commit, "result": result}})
	}
	if !changed {
		return
	}
	if len(rec.Machines) == 0 {
		rec.Machines = nil
	}
	if len(rec.MachineFails) == 0 {
		rec.MachineFails = nil
	}
	b, _ := json.MarshalIndent(rec, "", "  ")
	if err := writeFile(filepath.Join(state, "build.json"), string(b)+"\n", 0o644); err != nil {
		fmt.Fprintf(out, "machine update: build.json: %v\n", err)
	}
}

// pushBuild installs the binary at self on clone-mode machine m and checks the guard it runs, with the machine's
// existing settings and coordinator file untouched.
func (r *Runner) pushBuild(m, self string) error {
	rhome, err := r.remoteHomeOf(m)
	if err != nil {
		return err
	}
	data, err := r.binaryForSelf(m, "", func() (string, error) { return self, nil })
	if err != nil {
		return err
	}
	if err := r.installBinary(m, remoteBin(rhome), data); err != nil {
		return err
	}
	if err := r.pushGuardExport(m, rhome, time.Now()); err != nil {
		return fmt.Errorf("cannot write the guard export: %v", err)
	}
	for _, role := range []string{"task", "task-judge"} {
		settings := path.Join(remoteBase(rhome), "state", "hivemill", "settings", role+".json")
		if err := r.checkRemoteGuard(m, rhome, settings); err != nil {
			return fmt.Errorf("the guard check (%s settings): %v", role, err)
		}
	}
	return nil
}
