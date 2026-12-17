# Daily plan-usage cap

`hivemill config max_day_pct 10` holds new task runs after weekly plan usage
increases by **more than 10 percentage points** from the daily baseline. Empty
(default) disables it. Use `hivemill config max_day_pct ''` to turn it off.
Only the owner may change this setting or `day_start_hour` (0–23, default 8,
runner local time).

## How the runner counts usage

The runner keeps the highest observed five-hour and seven-day percentages for
each provider window, even when the daily cap is disabled. It considers the local
reading and all available session machines. A newer reading of 17% cannot remove
a 27% peak for the same reset time. The five-hour and seven-day caps hold at
equality. The report shows the latest reading and identifies a blocking peak.

The first fresh weekly observation after the local day boundary establishes the
daily baseline at the current weekly peak. Readings from before the boundary
cannot establish it. A drop in the percentage alone never starts a new window.
To replace a peak the runner needs a fresh sample taken at or after the recorded
reset and showing a later reset time. A missing or contradictory reset time
cannot release a hold. If the status line stops supplying reset times, check
the usage source and obtain a fresh reading before resuming.

A provider reset within the local day preserves the points already spent. For
example, a rise from 16% to 23% consumes seven points. If the week resets at
06:00 and the next reading is 3%, the day's increase is ten points. At 4% the
daily limit of ten holds. At 08:00 the next local day begins, independently of
the provider limits.

## Persistence and stale readings

An operational pass or task start records usage before run capacity, memory and
usage checks can refuse dispatch. Reports and obs pages only read accounting.
All peaks share the existing `hm_config` row `meta:daily_usage` and lock across
runner channels. The runner retains valid older daily baselines. Corrupted
accounting or a failed write refuses a new start.

A reading from an expired provider window cannot establish a fresh zero. The
existing single idle probe can refresh stale data only when the required
fields are present and no recorded cap would be bypassed. A stale report for
a known current window can raise its peak but cannot prove a rollover.

Use the same updated runner on every dispatching channel, including pinned
stable binaries. An older writer can discard peak data. This sampled guard
cannot recover consumption before observation or stop an active model turn.
Model-priced estimates and billing use separate accounting.
