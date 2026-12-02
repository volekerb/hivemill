# Daily plan-usage cap

`hivemill config max_day_pct 10` holds new task runs after weekly plan usage
increases by **more than 10 percentage points** from the daily baseline. Empty
(default) disables it: `hivemill config max_day_pct ''`. Only the owner may change
this setting or `day_start_hour` (0–23, default 8, runner local time).

The Go runner records the first fresh weekly reading after that boundary during
an operational pass or task start. It records before run-capacity, memory and
usage checks can refuse dispatch. Reports and obs pages only read accounting;
opening a dashboard cannot establish or reset the baseline. State persists in
`hm_config` under `meta:daily_usage`, serialized across runner channels. A failed
accounting write refuses a new start; existing runs may continue advancing.

The observed high-water increase is retained when readings become stale, so an
exceeded daily cap cannot reopen through the stale-usage probe. A new day resets
the baseline. A fresh weekly percentage below the baseline also resets it, as
in the original daily-cap task. This is a sampled quota guard, not a strict daily
consumption meter: it cannot recover use before the first sample, distinguish a
weekly reset from a corrected reading, or count usage across that reset. Active
runs can exceed the threshold because this cap only controls new starts.

`hivemill report` includes the observed daily increase and cap in percentage
points. Missing readings still follow the existing usage gate and single-probe
rules. A fresh reading from before today's boundary cannot establish today's
baseline. Invalid configuration or corrupted saved accounting blocks dispatch.

This setting is independent of model-priced dollar budget estimates and actual
billing. It uses the native runner's existing local/remote usage reader. It does
not enable Python delegation, change deployed configuration, or migrate legacy
`factory config` values automatically.

Before enabling the cap, update every dispatching runner, including pinned
stable-channel binaries. Older binaries do not enforce this new setting.
