import { test, beforeEach, afterEach, mock } from "node:test";
import assert from "node:assert/strict";
import { register } from "node:module";
import { readFileSync } from "node:fs";
register("./hooks.mjs", import.meta.url);
const stub = await import("./herdr-stub.mjs");
const D = await import("../mods/hivemill/data.js");
const S = stub.S;
const fx = (name) => JSON.parse(readFileSync(new URL(`./fixtures/${name}`, import.meta.url), "utf8"));
const BASE = "https://factory.example.test";
const NOW = Date.parse("2026-11-14T10:00:00Z");
const PROJECT = "app & tools/α";

beforeEach(() => { stub.reset(); mock.timers.enable({ apis: ["Date"], now: NOW }); });
afterEach(() => mock.timers.reset());

async function run(fn) {
  const pending = [];
  const cx = { spawn: (f) => pending.push(Promise.resolve().then(() => f(cx))), notify() {} };
  fn(cx);
  while (pending.length) await pending.shift();
}
async function collect() {
  const cfg = { factories: [{ url: BASE, label: "Workshop", machine: null }] };
  S.files["/fixture/.config/hivemill/dashboard.json"] = JSON.stringify(cfg);
  S.http[`local ${BASE}/api/obs/now`] = fx("now-busy.json");
  S.http[`local ${BASE}/api/obs/spend?days=7&by=task`] = fx("spend-busy.json");
  S.http[`local ${BASE}/api/obs/flow?days=14`] = fx("flow-busy.json");
  S.http[`local ${BASE}/api/obs/flow?days=1`] = fx("flow-day.json");
  await run((cx) => D.tick("scope-test", cx, true));
  return D.factoriesOf()[0];
}
const view = () => D.factoryViews()[0];
const set = (patch) => stub.setShared("hivemill.data", { ...D.data(), ...patch });

function scopeResponses(project, usd = 0) {
  const q = `project=${encodeURIComponent(project)}`;
  S.http[`local ${BASE}/api/obs/spend?days=7&by=task&${q}`] = {
    project, now: new Date(NOW).toISOString(), usage_read: { at: new Date(NOW - 90_000).toISOString(), incomplete: false },
    spend: { days: 7, usd, today_usd: 0, cost_pending: 0, merged_prs: 0, per_merged_pr_usd: 0, daily: [{ day: "2026-11-14", task: 0, judge: 0, planner: 0 }], roles: [{ role: "task", usd: 0, polling_pct: 0 }] },
  };
  S.http[`local ${BASE}/api/obs/flow?days=14&${q}`] = { project, flow: { days: 14, merged: 2, merged_per_day: [{ day: "2026-11-14", n: 1 }] } };
}

test("a selected project filters live work and clears factory-only metrics before its own metrics arrive", async () => {
  await collect();
  const v = view();
  v.running.push({ key: "other/T-2", project: "site", stage: "judge" });
  v.needs.push({ kind: "question", project: "site", count: 8 });
  v.stuck.push({ key: "other/T-2", project: "site" });
  v.trace = { key: "other/T-2", project: "site" };
  v.board = { project: null, columns: [] };
  const selected = D.scopedView(v, "app");
  assert.ok(selected.running.every((r) => r.project === "app"));
  assert.ok(selected.needs.every((r) => r.project === "app"));
  assert.ok(selected.stuck.every((r) => r.project === "app"));
  assert.equal(selected.trace, null);
  assert.equal(selected.board, null);
  assert.equal(selected.merged.today, null);
  assert.deepEqual(selected.spend.daily, []);
  assert.equal(selected.spend.perPR, null);
  assert.deepEqual(selected.projects, v.projects, "the selector keeps all available projects");
  assert.equal(D.scopedView(v), v, "all projects retains the existing factory view");
  v.board = { project: "app", columns: [] };
  assert.equal(D.scopedView(v).board, null, "returning to all projects cannot show the previous project's board");
});

test("an absent project is empty work with unknown spend, never another project's totals", async () => {
  await collect();
  const v = D.scopedView(view(), "missing");
  assert.deepEqual(v.counts, { working: 0, ci: 0, merge: 0, held: 0 });
  assert.equal(v.needsCount, 0);
  assert.equal(v.spend.today, null);
  assert.equal(v.spend.week, null);
  assert.equal(v.merged.total, null);
});

test("project metrics come from encoded scoped endpoints, preserve measured zero and have their own age", async () => {
  const f = await collect();
  scopeResponses(PROJECT);
  await run((cx) => D.loadScope(cx, f, PROJECT));
  const v = D.scopedView(view(), PROJECT);
  assert.equal(v.spend.today, 0);
  assert.equal(v.spend.week, 0);
  assert.equal(v.spend.daily[0].usd, 0);
  assert.equal(v.spend.roles[0].pollingPct, 0);
  assert.equal(v.spend.perPR, null, "zero merged PRs gives no per-PR denominator");
  assert.equal(v.spend.pollingEstimated, true);
  assert.equal(v.merged.today, 1);
  assert.equal(v.merged.total, 2);
  assert.equal(D.readStatus([v], ["now", "spend"]).at, NOW - 90_000);
  assert.equal(v.scopeLoading, false);
});

test("a peer that ignores project filtering cannot publish factory totals as project totals", async () => {
  const f = await collect();
  scopeResponses(PROJECT, 1200);
  const url = `local ${BASE}/api/obs/spend?days=7&by=task&project=${encodeURIComponent(PROJECT)}`;
  S.http[url].project = "";
  await run((cx) => D.loadScope(cx, f, PROJECT));
  const v = D.scopedView(view(), PROJECT);
  assert.equal(v.spend.week, null);
  assert.match(v.scopeError, /did not return this project's spend/);
  assert.equal(v.reads.spend.failed, true);
});

test("a scope switch cannot be overwritten by an older pending request", async () => {
  const f = await collect();
  scopeResponses("first", 10);
  scopeResponses("second", 20);
  const pending = [];
  const cx = { spawn: (fn) => pending.push(() => fn(cx)), notify() {} };
  D.loadScope(cx, f, "first");
  D.loadScope(cx, f, "second");
  await pending[1]();
  await pending[0]();
  assert.equal(view().scoped.project, "second");
  assert.equal(D.scopedView(view(), "second").spend.week, 20);
  assert.equal(D.scopedView(view(), "first").spend.week, null);
});

test("board replies keep the most recently requested project when requests finish out of order", async () => {
  const f = await collect();
  for (const project of ["first", "second"]) S.http[`local ${BASE}/api/obs/v1/board?project=${project}`] = { ...fx("board-busy.json"), project };
  const pending = [];
  const cx = { spawn: (fn) => pending.push(() => fn(cx)), notify() {} };
  D.loadBoard(cx, f, "first");
  D.loadBoard(cx, f, "second");
  await pending[1]();
  await pending[0]();
  assert.equal(view().board.project, "second");
});

test("partial totals distinguish known zero, unavailable factories and incomplete pricing", () => {
  const zero = { loaded: true, state: "live", spend: { today: 0, pending: 0 } };
  assert.deepEqual(D.spendSummary([zero]), { value: 0, known: 1, total: 1, partial: false });
  assert.deepEqual(D.spendSummary([zero, { loaded: false }]), { value: 0, known: 1, total: 2, partial: true });
  assert.deepEqual(D.spendSummary([{ loaded: false }]), { value: null, known: 0, total: 1, partial: true });
  assert.equal(D.spendSummary([{ ...zero, spend: { today: 0, pending: 2 } }]).partial, true);
  assert.equal(D.spendSummary([{ ...zero, reads: { now: { incomplete: true } } }]).partial, true);
});

test("failed or old spend reads do not inherit a fresh Now timestamp", async () => {
  await collect();
  const current = D.data().fac[BASE];
  set({ fac: { [BASE]: { ...current, nowRead: { at: NOW }, spendRead: { at: NOW - 300_000, failed: true } } } });
  const read = D.readStatus([view()], ["now", "spend"]);
  assert.equal(read.at, NOW - 300_000);
  assert.equal(read.failed, true);
  assert.equal(read.missing, false);
  assert.equal(D.spendSummary([view()]).partial, true);
});

test("scope links preserve task and fragment, replace project safely, and do not invent a remote web URL", () => {
  const f = { url: BASE };
  assert.equal(D.webUrl("/spend?by=role&project=old#estimates", f, { project: PROJECT }), `${BASE}/spend?by=role&project=${encodeURIComponent(PROJECT)}#estimates`);
  assert.equal(D.taskUrl(f, "box/T-2", { project: PROJECT }), `${BASE}/task?k=box%2FT-2&project=${encodeURIComponent(PROJECT)}`);
  assert.equal(D.webUrl("/settings?project=old#models", f, { project: null }), `${BASE}/settings#models`);
  assert.equal(D.webUrl("/settings", { url: "http://127.0.0.1:7461", machine: "private-box" }, { project: PROJECT }), null);
});

test("opening a terminal respects factory ownership when two factories reuse a task id", () => {
  const terms = [
    { address: "box-a/t1", name: "claude-task-t-0022", state: "live" },
    { address: "box-b/t2", name: "claude-task-t-0022", state: "live" },
  ];
  assert.equal(D.workerTerminal("T-22", terms), null, "legacy unscoped resolution remains conservative");
  assert.equal(D.workerTerminal("T-22", terms, { factory: { machine: "box-a" }, machines: [] }, "box-a"), "box-a/t1");
  assert.equal(D.workerTerminal("T-22", [terms[1]], { factory: { machine: "box-a" }, machines: [] }), null, "a sole foreign terminal is never a fallback");
});

test("a project task retains its loading and error state only in the project that requested it", async () => {
  const f = await collect();
  const pending = [];
  const cx = { spawn: (fn) => pending.push(() => fn(cx)), notify() {} };
  D.loadTrace(cx, f, "box/T-404", "app");
  assert.equal(D.scopedView(view(), "app").trace.loading, true);
  assert.equal(D.scopedView(view(), "site").trace, null);
  await pending[0](); // no response registered: network failure
  const failed = D.scopedView(view(), "app").trace;
  assert.equal(failed.key, "box/T-404");
  assert.match(failed.error, /Failed to connect/);
  assert.equal(failed.loading, undefined);
  assert.equal(D.scopedView(view(), "site").trace, null);
});

test("a task response for another project fails visibly without publishing its contents", async () => {
  const f = await collect();
  const key = "box/T-22";
  S.http[`local ${BASE}/api/obs/v1/task?k=${encodeURIComponent(key)}`] = { ...fx("task-v1.json"), project: "site", title: "Foreign task title" };
  await run((cx) => D.loadTrace(cx, f, key, "app"));
  const failed = D.scopedView(view(), "app").trace;
  assert.match(failed.error, /did not return this project's task/);
  assert.equal(failed.title, undefined);
  assert.equal(failed.steps, undefined);
  assert.equal(D.scopedView(view(), "site").trace, null);
});

test("a newer project task request keeps its result when the earlier request finishes last", async () => {
  const f = await collect();
  for (const [key, project] of [["box/T-1", "app"], ["box/T-2", "site"]])
    S.http[`local ${BASE}/api/obs/v1/task?k=${encodeURIComponent(key)}`] = { ...fx("task-v1.json"), key, task: key.split("/")[1], project };
  const pending = [];
  const cx = { spawn: (fn) => pending.push(() => fn(cx)), notify() {} };
  D.loadTrace(cx, f, "box/T-1", "app");
  D.loadTrace(cx, f, "box/T-2", "site");
  assert.equal(D.scopedView(view(), "app").trace, null);
  assert.equal(D.scopedView(view(), "site").trace.loading, true);
  await pending[1]();
  await pending[0]();
  assert.equal(D.scopedView(view(), "site").trace.key, "box/T-2");
  assert.equal(D.scopedView(view(), "site").trace.task, "T-2");
  assert.equal(D.scopedView(view(), "app").trace, null);
});

test("board failures stay associated with their project and cannot reuse a foreign cached board", async () => {
  const f = await collect();
  S.http[`local ${BASE}/api/obs/v1/board?project=app`] = { ...fx("board-busy.json"), project: "app" };
  await run((cx) => D.loadBoard(cx, f, "app"));
  const columns = D.scopedView(view(), "app").board.columns;
  delete S.http[`local ${BASE}/api/obs/v1/board?project=app`];
  await run((cx) => D.loadBoard(cx, f, "app"));
  assert.deepEqual(D.scopedView(view(), "app").board.columns, columns, "same-project last known board survives a failed refresh");
  assert.match(D.scopedView(view(), "app").board.error, /Failed to connect/);
  await run((cx) => D.loadBoard(cx, f, "site"));
  assert.equal(D.scopedView(view(), "site").board.columns, undefined);
  assert.match(D.scopedView(view(), "site").board.error, /Failed to connect/);
  assert.equal(D.scopedView(view(), "app").board, null);
});


test("terminal focus requires the selected run host, even when both machines serve one factory", () => {
  const view = { factory: { machine: "controller" }, machines: [{ name: "box-a" }, { name: "box-b" }] };
  const foreign = { address: "box-b/t22", name: "claude-task-t-0022", state: "live" };
  assert.equal(D.workerTerminal("T-22", [foreign], view, "box-a"), null);
  assert.equal(D.workerTerminal("T-22", [foreign], view), null);
  const own = { ...foreign, address: "box-a/t22" };
  assert.equal(D.workerTerminal("T-22", [foreign, own], view, "box-a"), "box-a/t22");
});
