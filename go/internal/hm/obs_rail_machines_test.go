package hm

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// railReadings sets what this machine reads (mem and swap in MB, -1 = unreadable; the load; the disk's used percent,
// -1 = unreadable) and what the probe of box-b prints, on the machines fixture's handler.
func railReadings(t *testing.T, h http.Handler, mem, swap int, load Load, diskPct int, probe string) {
	t.Helper()
	oldSwap, oldLoad := LocalSwapMB, LocalLoad
	t.Cleanup(func() { LocalSwapMB, LocalLoad = oldSwap, oldLoad })
	MemAvailableMB = func() int { return mem } // the fixture restores it
	LocalSwapMB = func() int { return swap }
	LocalLoad = func() Load { return load }
	r := h.(*obsServer).r
	r.DiskFree = func(string) (uint64, uint64, error) {
		if diskPct < 0 {
			return 0, 0, errors.New("no disk")
		}
		return 100, uint64(100 - diskPct), nil
	}
	hc := r.Tools.HC
	r.Tools.HC = func(args ...string) (int, string, string) {
		if len(args) > 1 && args[0] == "exec" && probe != "" {
			return 0, probe, ""
		}
		return hc(args...)
	}
}

// summaryMachines is the machines list of /api/obs/v1/summary as raw JSON objects, and the rail's Machines block.
func summaryMachines(t *testing.T, h http.Handler) ([]map[string]any, string) {
	t.Helper()
	code, body := obsGet(t, h, "/api/obs/v1/summary")
	if code != 200 {
		t.Fatalf("summary: %d %s", code, body)
	}
	var sum struct {
		Machines []map[string]any `json:"machines"`
	}
	if err := json.Unmarshal([]byte(body), &sum); err != nil {
		t.Fatal(err)
	}
	_, page := obsGet(t, h, "/board")
	return sum.Machines, shellSection(t, page, `<section class="mach"`, "</section>")
}

func TestObsRailMachineReadingsWhenMeasured(t *testing.T) {
	h, _ := machinesFixture(t)
	probe := "os=Linux\nload=0.50 0.40 0.30 1/200 7\ncpus=4\ndisk=/dev/x 1000 410 590 41% /home\n---mem\n" +
		"MemAvailable: 4096000 kB\nSwapTotal: 2097152 kB\nSwapFree: 1048576 kB\n"
	railReadings(t, h, 512, 1536, Load{Avg: 9, CPUs: 4}, 90, probe)
	machines, mach := summaryMachines(t, h)
	if len(machines) != 3 {
		t.Fatalf("machines: %v", machines)
	}
	for i, want := range []map[string]any{
		{"name": "box-a", "running": 2.0, "free_slots": 1.0, "mem_available_mb": 512.0, "swap_used_mb": 1536.0, "disk_used_pct": 90.0, "load_1m": 9.0, "cpus": 4.0},
		{"name": "box-b", "running": 2.0, "free_slots": 1.0, "mem_available_mb": 4000.0, "swap_used_mb": 1024.0, "disk_used_pct": 41.0, "load_1m": 0.5, "cpus": 4.0},
	} {
		for k, v := range want {
			if machines[i][k] != v {
				t.Errorf("machine %d %s = %v, want %v", i, k, machines[i][k], v)
			}
		}
	}
	for _, want := range []string{
		`Machines<span class="n">4 of 3 sessions</span></p>`,
		`<progress max="3" value="4" aria-label="Sessions running on all machines"></progress>`,
		`<p><b>box-a</b><span>2 running</span></p>`,
		// the coordinator is under mem_floor_mb, over disk_trim_pct and over 1.5 of load per CPU: words, not only colour
		`<div class="warn"><dt title="Memory free">mem low</dt><dd>0.5 GB</dd></div>`,
		`<div><dt>swap</dt><dd>1.5 GB</dd></div>`,
		`<div class="warn"><dt>disk high</dt><dd>90%<progress max="100" value="90" aria-label="Disk used on box-a"></progress></dd></div>`,
		`<div class="warn"><dt>load high</dt><dd>9.00</dd></div>`,
		`<div><dt title="Memory free">mem</dt><dd>3.9 GB</dd></div>`,
		`<div><dt>swap</dt><dd>1.0 GB</dd></div>`,
		`<div><dt>disk</dt><dd>41%<progress max="100" value="41" aria-label="Disk used on box-b"></progress></dd></div>`,
		`<div><dt>load</dt><dd>0.50</dd></div>`,
		`<p><b>box-c</b><span class="bad">down</span></p>`,
	} {
		if !strings.Contains(mach, want) {
			t.Errorf("the rail lacks %s\n%s", want, mach)
		}
	}
	if strings.Count(mach, "<dl>") != 2 || strings.Count(mach, "session") != 1 {
		t.Errorf("a down machine has no readings, and the cap is said once:\n%s", mach)
	}
}

func TestObsRailMachineReadingsAbsentWhenNotMeasured(t *testing.T) {
	h, _ := machinesFixture(t) // its probe of box-b prints the memory only
	railReadings(t, h, 0, -1, Load{}, -1, "")
	machines, mach := summaryMachines(t, h)
	if len(machines) != 3 {
		t.Fatalf("machines: %v", machines)
	}
	for i, m := range machines {
		// the fields the API had before stay, null memory included
		for _, k := range []string{"name", "label", "coordinator", "down", "running", "free_slots", "mem_available_mb", "last_seen"} {
			if _, ok := m[k]; !ok {
				t.Errorf("machine %d lost %s: %v", i, k, m)
			}
		}
		for _, k := range []string{"swap_used_mb", "disk_used_pct", "load_1m", "cpus"} {
			if _, ok := m[k]; ok {
				t.Errorf("machine %d has %s with no reading: %v", i, k, m)
			}
		}
	}
	if machines[2]["mem_available_mb"] != nil {
		t.Errorf("the down machine's memory: %v", machines[2])
	}
	for _, want := range []string{
		`<div class="warn wide"><dt>mem</dt><dd>under pressure</dd></div>`, // 0 MB is the macOS pressure rule, not an amount
		`<div><dt title="Memory free">mem</dt><dd>3.9 GB</dd></div>`,
	} {
		if !strings.Contains(mach, want) {
			t.Errorf("the rail lacks %s\n%s", want, mach)
		}
	}
	for _, not := range []string{"swap", "disk", "load", `<dd>0.0 GB</dd>`, "unknown", "<progress max=\"100\""} {
		if strings.Contains(mach, not) {
			t.Errorf("the rail shows %q with no reading:\n%s", not, mach)
		}
	}
}

func TestParseProbeSwap(t *testing.T) {
	if !strings.Contains(probeScript, "sysctl -n vm.swapusage") {
		t.Error("the probe asks macOS for its swap; Linux has it in /proc/meminfo")
	}
	for _, c := range []struct {
		out  string
		want int
	}{
		{"os=Linux\n---mem\nSwapTotal: 4194304 kB\nSwapFree: 1048576 kB\n", 3072},
		{"os=Linux\n---mem\nSwapTotal: 0 kB\nSwapFree: 0 kB\n", 0}, // no swap configured: none in use
		{"os=Linux\n---mem\nSwapTotal: 4194304 kB\n", -1},
		{"os=Darwin\nswap=total = 2048.00M  used = 1024.50M  free = 1023.50M  (encrypted)\n---mem\n", 1024},
		{"os=Darwin\nswap=\n---mem\n", -1},
		{"os=Darwin\n---mem\n", -1}, // a machine that answers an older probe
	} {
		if got := ParseProbe(c.out).SwapMB; got != c.want {
			t.Errorf("swap of %q = %d, want %d", c.out, got, c.want)
		}
	}
}
