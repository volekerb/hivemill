// Hivemill dashboard for the Herdr app. Two faces from one mod:
//   props {mode: "bar"}  the window's status bar (the "hivemill" layout puts it in place of workspace-status):
//                        where you are, each factory in one line, and the most urgent alert.
//   otherwise            the dashboard tab: what waits for you, the factories as one table, what is worth a
//                        look, the runs, and a narrow column for usage, spend and machines.
// The native console follows docs/design/obs-ui.md: scoped journeys, warm panels, blue links, honey attention and red trouble.
// A factory is one hivemill runner; its numbers come from its read-only obs API (`hivemill obs`).
// Agents themselves live in the app's agents list; this shows only what that list can't.
// Settings: ~/.config/hivemill/dashboard.json. Docs: docs/herdr-app-dashboard.md.

import { View, div, svg } from "gpui-kit";
import { v_flex, h_flex, Button } from "gpui-base";
import { props, theme, run, exec, spaces, panes, window, keys, notify, nextCommand, checking } from "herdr";
import { data, oneRead, config, tick, ago, money, dur, brief, alerts, usage, webUrl, taskUrl, levelColor, warn, good, demo, hidden, clean, machineRows, factoryViews, barSegments, spendToday, workerTerminal, stuckLimit, locationLabel, resolveSpace, loadBoard, traceView, traceLists, STAGE_WORDS, loadTrace, openRuns, busiest, scopedView, loadScope, spendSummary, readStatus } from "./data.js";

const MOD = "hivemill";
const alpha = (c, a) => (typeof c === "string" && c.length === 7 ? c + a : c);
const pct = (v) => (v == null ? "–" : `${Math.round(Number(v))}%`);

// A link to a page in the browser. Callers only offer it when there is an address; a failed open says so.
async function openUrl(url) {
  if (!url) return;
  const r = await exec(window()?.platform === "macos" ? "open" : "xdg-open", [url]);
  if (r?.code) notify({ title: "Hivemill", body: `The browser did not open ${url}${r.stderr ? `: ${String(r.stderr).trim().slice(0, 120)}` : ""}`, level: "warning" });
}

// The dashboard tab: show it, or make it in the shown space.
export function showDashboard() {
  const pane = panes().find((p) => p.mod === MOD);
  if (pane) {
    const sp = spaces().find((s) => (s.tabs ?? []).some((tb) => tb.id === pane.tab));
    if (sp) run("space.select", { id: sp.id });
    run("tab.select", { id: pane.tab });
    return;
  }
  run("tab.new", { name: "hivemill", mod: MOD, props: { mode: "full" } });
}

// A factory's planner lives in the Herdr space its settings name.
const plannerSpace = (v) => resolveSpace(v.factory.space, spaces());
function showPlanner(v) {
  const sp = plannerSpace(v);
  if (sp) run("space.select", { id: sp.id });
  else openUrl(webUrl("/", v.factory));
}

// Where an alert goes: the agent, the page that shows it, or the dashboard.
function follow(a) {
  if (a?.agent?.agent?.address) return run("agent.focus", { terminal: a.agent.agent.address });
  if (a?.agent?.address) return run("agent.focus", { terminal: a.agent.address });
  if (a?.href) return openUrl(a.href);
  showDashboard();
}

export default class Dashboard extends View {
  init(_props, cx) {
    this.me = Math.random().toString(36).slice(2);
    this.mode = props()?.mode === "bar" ? "bar" : "full";
    this.width = 0;
    this.tab = ["board", "traces", "spend", "settings", "resources", "results"].includes(props()?.view) ? props().view : "overview"; // props {view} opens on that tab
    this.list = "look"; // the Traces tab's list
    this.shown = {}; // prompts opened in the trace
    this.first = props()?.view === "traces" ? props().task ?? null : null; // props {view: "traces", task: KEY} opens that trace
    this.fac = props()?.factory ?? null; // the factory the Board, Traces and Spend tabs show (its key); null = the first
    this.project = props()?.project ?? null; // persistent reading scope, never a setting ownership override
    this.scopeOpen = false;
    this.attentionExpanded = false;
    try {
      this.told = JSON.parse(localStorage.getItem("told") ?? "{}");
    } catch {
      this.told = {};
    }
    if (checking()) return;
    tick(this.me, cx);
    if (this.mode === "bar")
      // "hivemill.show" (a clicked alert, or a key bound to it) opens the dashboard tab.
      cx.spawn(async (cx) => {
        for (;;) {
          const c = await nextCommand();
          if (c === "show") showDashboard();
        }
      });
    cx.timer.every(15_000, (cx) => {
      this.refreshing = false;
      tick(this.me, cx);
      if (this.mode === "bar") this.tell();
      else this.askBoard(cx);
    });
  }

  // The bar copy raises a notification once per new alert.
  tell() {
    const now = Date.now();
    let changed = false;
    for (const a of alerts()) {
      if (this.told[a.key]) continue;
      this.told[a.key] = now;
      changed = true;
      if (a.level === "info") continue; // shown on the dashboard, not worth a notification
      notify({ title: a.level === "danger" ? "Hivemill needs attention" : "Hivemill", body: a.text, level: a.level === "danger" ? "error" : "warning", action: { name: `${MOD}.show`, args: {} } });
    }
    for (const [k, v] of Object.entries(this.told))
      if (now - v > 24 * 3600_000) {
        delete this.told[k];
        changed = true;
      }
    if (changed)
      try {
        localStorage.setItem("told", JSON.stringify(this.told));
      } catch {}
  }

  render() {
    return oneRead(() => (this.mode === "bar" ? this.renderBar() : this.renderFull()));
  }

  // ---- the status bar --------------------------------------------------------

  paletteHint() {
    const mac = window()?.platform === "macos";
    const mod = { cmd: mac ? "⌘" : "Ctrl+", ctrl: mac ? "⌃" : "Ctrl+", shift: mac ? "⇧" : "Shift+", alt: mac ? "⌥" : "Alt+", option: mac ? "⌥" : "Alt+" };
    const b = keys().find((k) => k.section === "global" && k.action === "app.palette");
    const parts = b && b.keys.endsWith("--") ? [...b.keys.slice(0, -2).split("-"), "-"] : b?.keys.split("-");
    return parts ? parts.map((p) => mod[p.toLowerCase()] ?? p.toUpperCase()).join("") : "";
  }

  renderBar() {
    const t = theme();
    const d = data();
    const cfg = config();
    const space = spaces().find((s) => s.active);
    const list = alerts(d);
    const top = list[0];
    const u = usage(d);
    const cost = spendSummary(factoryViews(d));
    const today = cost.value;
    const seg = (id, onClick, ...kids) =>
      h_flex().id(id).gap(6).items_center().px(6).h_full().hover((s) => s.bg(t.hover).text_color(t.foreground)).on_click(onClick).children(kids);
    const dot = (c) => div().size(6).rounded(3).flex_none().bg(c);
    const sep = () => div().w(1).h(12).bg(t.border);
    const label = (icon, text) => h_flex().gap(6).items_center().child(svg(`mods/workspace-chrome/${icon}.svg`).size(13)).child(text);

    const bar = h_flex().id("root").size_full().px(8).gap(6).items_center().bg(t.chrome).border_t(1).border_color(t.border).text_size(11.8).text_color(t.muted)
      .child(h_flex().px(6).gap(14).items_center().child(label(space?.machine && !demo() ? "server" : "monitor", locationLabel(space, d)))
        .when(Boolean(space?.branch) && !demo(), (el) => el.child(label("branch", space.branch))));

    // One segment per factory: "<label> 11 working · 14 waiting", "<label> unreachable" or "<label>…".
    for (const s of barSegments(d))
      bar.child(sep()).child(
        seg(`b-${s.key}`, () => showDashboard(),
          dot(s.state === "down" ? t.blocked : s.state === "live" ? good(t) : s.state === "stale" ? warn(t) : t.dim),
          div().child(s.text),
          div().text_color(s.needs ? warn(t) : t.dim).child(s.needs ? `${s.needs} need you` : "")),
      );
    if (u.seven != null || today != null)
      bar.child(sep()).child(
        seg("b-cost", () => showDashboard(),
          div().text_color(!u.stale && u.seven >= (cfg.alerts?.usage_danger_pct ?? 90) ? t.blocked : t.dim).child(u.seven != null ? `wk ${pct(u.seven)}${u.stale ? " (old)" : ""}` : ""),
          div().text_color(t.dim).child(today != null ? `${money(today)} est.${cost.partial ? " · partial" : ""}` : "")),
      );
    bar.child(div().flex_1());
    if (top)
      bar.child(
        seg("b-alert", () => follow(top),
          div().text_color(levelColor(t, top.level)).child("●"),
          div().max_w(420).truncate().text_color(levelColor(t, top.level)).child(top.text),
          div().text_color(t.dim).child(list.length > 1 ? `+${list.length - 1}` : "")),
      );
    const hint = this.paletteHint();
    return bar.child(div().id("palette").px(6).text_color(t.dim).hover((s) => s.text_color(t.foreground)).on_click(() => run("app.palette")).child(hint ? `${hint}  commands` : "commands"));
  }

  // ---- the dashboard tab ----------------------------------------------------------

  // One accent (honey, the brand's), chosen for the theme's lightness; everything else is the theme's own.
  ink(t) {
    const hex = String(t.background ?? "#1e1d1d").replace("#", "");
    const dark = (parseInt(hex.slice(0, 2), 16) * 299 + parseInt(hex.slice(2, 4), 16) * 587 + parseInt(hex.slice(4, 6), 16) * 114) / 1000 < 140;
    // Same semantic palette as the web console; Herdr's theme selects the variant.
    return dark
      ? { bg: "#1e1d1d", panel: "#282726", hover: "#302f2e", selected: "#353433", fg: "#e6e5e3", muted: "#a8a7a4", dim: "#a8a7a4", faint: "#a8a7a4", line: "#383836", edge: "#82817d", accent: "#f0b23a", link: "#6db3ff", on: "#1084fe", bad: "#ff8a80", ci: "#a8a7a4", merge: "#82817d" }
      : { bg: "#f5f5f3", panel: "#ffffff", hover: "#efefec", selected: "#e7e6e2", fg: "#1e1d1d", muted: "#686763", dim: "#686763", faint: "#686763", line: "#dedcd8", edge: "#81807b", accent: "#85560c", link: "#0b5cbd", on: "#0a6ad8", bad: "#a8221b", ci: "#686763", merge: "#81807b" };
  }

  button(k, id, text, onClick) {
    return Button.new(id).tab_index(0).cursor_pointer().min_h(32).px(12).py(6).rounded(8)
      .border(1).border_color(k.edge).text_size(14).text_color(k.fg).accessibility_label(text)
      .hover((el) => el.bg(k.hover)).focus((el) => el.border_color(k.accent))
      .on_click((_e, cx) => onClick(cx)).child(text);
  }

  link(k, id, text, onClick) {
    return this.button(k, id, text, onClick).border_color(alpha(k.bg, "00")).text_color(k.link).px(4);
  }

  heading(k, text, more) {
    return h_flex().flex_wrap().pt(32).pb(12).gap(8).items_center()
      .child(div().text_size(17).font_semibold().text_color(k.fg).child(text))
      .when(Boolean(more), (el) => el.child(div().text_size(13).text_color(k.muted).child(more)));
  }

  panel(k, title, body, more) {
    return v_flex().mt(24).rounded(16).border(1).border_color(k.line).bg(k.panel)
      .child(h_flex().flex_wrap().px(16).py(12).gap(8).items_center().border_b(1).border_color(k.line)
        .child(div().flex_1().text_size(16).font_semibold().child(title)).when(Boolean(more), (el) => el.child(more)))
      .child(v_flex().px(16).py(12).child(body));
  }

  selectedViews(views) {
    const selected = this.fac ? views.filter((v) => v.key === this.fac) : views;
    return selected.map((v) => scopedView(v, this.project));
  }

  selectScope(cx, views, key, project = null) {
    this.fac = key;
    const v = views.find((v) => v.key === key);
    this.project = v?.projects?.includes(project) ? project : null;
    this.shown = {};
    this.scopeOpen = false;
    if (v && this.project) loadScope(cx, v.factory, this.project);
    this.askBoard(cx, true);
    cx.notify();
  }

  scopeBar(k, views) {
    const v = views.find((v) => v.key === this.fac);
    const label = v ? `${v.label} · ${demo() || !this.project ? "All projects" : this.project}` : this.fac ? "Connecting to factory…" : "All factories";
    const out = v_flex().gap(8)
      .child(h_flex().flex_wrap().gap(8).items_center()
        .child(this.button(k, "scope-toggle", label, (cx) => { this.scopeOpen = !this.scopeOpen; cx.notify(); }).selected(this.scopeOpen))
        .when(this.tab === "settings", (el) => el.child(div().text_size(13).text_color(k.muted).child("Settings belong to each factory."))));
    if (this.scopeOpen) {
      const opts = [[null, "All factories"], ...views.map((v) => [v.key, v.label])];
      out.child(this.chips(k, "scope-factory", opts, this.fac, (key, cx) => this.selectScope(cx, views, key, this.project)));
      if (v && !demo()) out.child(this.chips(k, "scope-project", [[null, "All projects"], ...(v.projects ?? []).map((p) => [p, p])], this.project,
        (project, cx) => this.selectScope(cx, views, v.key, project)));
    }
    return out;
  }

  // What waits for a person and nothing else: held runs, open questions, an agent waiting at its terminal.
  waiting(d, views) {
    const out = [];
    for (const v of views.filter((x) => x.state === "live"))
      for (const n of v.needs) {
        if (n.kind === "held") {
          const pr = String(n.pr ?? "").match(/\/pull\/(\d+)/)?.[1];
          out.push({
            id: `held-${v.key}-${n.key}`, title: demo() ? clean(n.title || "A held run") : n.title || n.task, why: clean(n.text),
            meta: [v.label, demo() ? null : n.task, pr && !demo() ? `PR ${pr}` : null].filter(Boolean).join(", "),
            action: n.pr ? "Open PR" : "Open trace", go: n.pr ? () => openUrl(n.pr) : (cx) => this.openTrace(cx, v, n.key), age: `held ${dur(n.age_s)}`, run: true,
          });
        } else {
          const planner = Boolean(plannerSpace(v)), page = webUrl("/", v.factory, { project: n.project });
          out.push({ id: `ask-${v.key}-${n.project}`, title: n.text, why: "Answer the open questions to continue.", meta: v.label, action: "Open",
            go: () => (planner ? showPlanner(v) : openUrl(page)), off: planner || page ? null : "Open: set space or web_url", age: "" });
        }
      }
    for (const a of alerts(d).filter((x) => !this.fac && /^(wait|login):/.test(x.key)))
      out.push({ id: `al-${a.key}`, title: a.text, why: "", meta: "", action: "Show", go: () => follow(a), age: "" });
    return out;
  }

  needsList(k, items) {
    const list = v_flex();
    for (const it of items)
      list.child((this.width && this.width < 600 ? v_flex() : h_flex()).id(it.id).py(12).gap(12).items_start().border_b(1).border_color(k.line)
        .child(v_flex().flex_1().min_w(0).gap(2)
          .child(div().whitespace_normal().text_size(16).font_semibold().text_color(k.fg).child(it.title))
          .when(Boolean(it.why), (el) => el.child(div().whitespace_normal().text_size(13).text_color(k.muted).child(it.why)))
          .when(Boolean(it.meta), (el) => el.child(div().truncate().text_size(12).text_color(k.dim).child(it.meta))))
        .child(v_flex().flex_none().items_end().gap(4)
          .child(Button.new(`${it.id}-go`).tab_index(0).disabled(Boolean(it.off)).when(!it.off, (el) => el.cursor_pointer()).px(12).py(6).min_h(32).rounded(8).border(1).border_color(k.edge).focus((el) => el.border_color(k.accent)).text_size(14).text_color(k.fg)
            .when(!it.off, (el) => el.hover((s) => s.border_color(k.accent).text_color(k.accent)).on_click((_e, cx) => it.go(cx)))
            .when(Boolean(it.off), (el) => el.text_color(k.dim))
            .child(it.off ?? it.action))
          .when(Boolean(it.age), (el) => el.child(div().text_size(12).text_color(it.run ? k.accent : k.dim).child(it.age)))));
    return list;
  }

  // Where a factory's open runs sit, as one thin segmented bar: working, in CI, to merge, held.
  flowBar(k, c, live) {
    const parts = [[c.working, k.accent], [c.ci, k.ci], [c.merge, k.merge], [c.held, k.accent]].filter((x) => x[0] > 0);
    const total = parts.reduce((s, x) => s + x[0], 0);
    const avail = 96 - 2 * Math.max(0, parts.length - 1);
    return h_flex().flex_none().w(96).h(6).gap(2).children(
      parts.map(([n, color]) => div().h_full().rounded(2).w(Math.max(3, Math.round((n / total) * avail))).bg(live ? color : k.dim)));
  }

  factoriesTable(t, k, views) {
    if (this.width < 900) {
      return v_flex().gap(8).children(views.map((v) =>
        v_flex().py(12).gap(8).border_b(1).border_color(k.line)
          .child(this.link(k, `fac-${v.key}-name`, v.label, (cx) => this.selectScope(cx, factoryViews(), v.key)))
          .child(div().whitespace_normal().text_size(14).text_color(k.muted).child(v.loaded
            ? `${v.counts.working} task runs · ${v.counts.ci} in CI · ${v.counts.merge} to merge · ${v.counts.held} held${v.state === "live" ? "" : " · Last known"}`
            : v.state === "down" ? "Unreachable" : "Connecting…"))));
    }
    const COLS = [["Task runs", 64], ["In CI", 52], ["To merge", 68], ["Held", 48], ["Merged", 60], ["Spent", 64]];
    const cell = (w, value, live, bad = false) => h_flex().flex_none().w(w).justify_end()
      .child(value === 0 || value == null
        ? div().text_size(15).text_color(k.faint).child(value == null ? "–" : "0")
        : div().text_size(15).font_semibold().text_color(!live ? k.muted : bad ? k.accent : k.fg).child(String(value)));
    const box = v_flex().rounded(16).border(1).border_color(k.line).bg(k.panel).overflow_hidden();
    box.child(h_flex().px(14).pt(10).pb(8).gap(12).items_center().border_b(1).border_color(k.line).text_size(12).text_color(k.dim)
      .child(div().flex_1().min_w(0).child("Name"))
      .child(div().flex_none().w(96).child("Runs"))
      .children(COLS.map(([label, w]) => h_flex().flex_none().w(w).justify_end().child(label))));
    views.forEach((v, i) => {
      const live = v.state === "live";
      const p = v.planner;
      const sub = !v.loaded ? (v.state === "down" ? `has not answered${demo() || !v.error ? "" : `: ${v.error}`}` : "reaching it…")
        : v.state === "stale" ? `no answer, these numbers are ${ago(v.at)} old`
        : !p ? "no planner session" : p.on ? `planner session available${p.at ? `, session started ${ago(p.at)} ago` : ""}` : `planner session ended${p.at ? `, ended ${ago(p.at)} ago` : ""}`;
      const row = h_flex().id(`fac-${v.key}`).px(14).py(12).gap(12).items_center()
        .child(v_flex().flex_1().min_w(0).gap(1)
          .child(h_flex().gap(10).items_center()
            .child(div().id(`fac-${v.key}-name`).cursor_pointer().truncate().text_size(15).font_semibold().text_color(k.link).hover((s) => s.text_color(k.fg))
              .on_click((_e, cx) => this.selectScope(cx, factoryViews(), v.key)).child(v.label))
            .when(Boolean(plannerSpace(v)), (el) => el.child(this.link(k, `fac-${v.key}-planner`, "planner tab", () => showPlanner(v)).text_size(12))))
          .child(div().truncate().text_size(12).text_color(live && (!p || p.on) ? k.dim : k.bad).child(sub)));
      if (v.loaded) {
        const c = v.counts;
        row.child(this.flowBar(k, c, live))
          .child(cell(64, c.working, live)).child(cell(52, c.ci, live)).child(cell(68, c.merge, live)).child(cell(48, c.held, live, true))
          .child(cell(60, v.merged.today, live)).child(cell(64, v.spend.today != null ? money(v.spend.today).replace(/\.\d\d$/, "") : null, live));
      } else row.child(div().flex_none().w(96 + COLS.reduce((s, x) => s + x[1] + 12, 0)));
      box.child(i < views.length - 1 ? row.border_b(1).border_color(k.line) : row);
    });
    const key = (color, text) => h_flex().gap(6).items_center().child(div().size(8).rounded(2).bg(color)).child(text);
    return v_flex().gap(10).child(box)
      .child(h_flex().gap(16).text_size(12).text_color(k.dim).children([key(k.accent, "working"), key(k.ci, "in CI"), key(k.merge, "to merge"), key(k.accent, "held")]));
  }

  // Stuck and failed runs as sentences, with one link to the page that lists them.
  lookSection(k, v) {
    const lines = [];
    if (v.stuck.length) {
      const s = v.stuck[0];
      const stages = [...new Set(v.stuck.map((r) => STAGE[r.stage] ?? r.stage))];
      lines.push({ id: "stuck", strong: `${v.stuck.length} run${v.stuck.length === 1 ? " is" : "s are"} past a stage limit`,
        rest: `, ${stages.length === 1 ? `all ${stages[0]}` : stages.join(", ")}. The oldest${demo() ? "" : ` is ${s.task}`} at ${dur(s.age_s)}.`, list: "look" });
    }
    if (v.failed?.n) {
      const top = v.failed.groups.slice(0, 3).map((g) => `${g.n} ${clean(g.reason)}`).join(", ");
      lines.push({ id: "failed", strong: `${v.failed.n} run${v.failed.n === 1 ? "" : "s"} failed today.`, rest: ` ${top}${v.failed.groups.length > 3 ? ", and others" : ""}.`, list: "failed" });
    }
    for (const m of v.machines.filter((x) => x.down)) lines.push({ id: `m-${m.name}`, strong: `Machine ${m.label} is down.`, rest: " It is listed under Resources." });
    if (!lines.length) return null;
    return v_flex().child(this.heading(k, `Worth a look on ${v.label}`)).children(lines.map((l) =>
      h_flex().id(`look-${v.key}-${l.id}`).pb(6).gap(6).items_start().text_size(13)
        .child(div().flex_1().min_w(0).text_color(k.muted)
          .child(h_flex().flex_wrap().gap(0).child(div().font_semibold().text_color(k.fg).child(l.strong)).child(div().child(l.rest))))
        .when(Boolean(l.list), (el) => el.child(this.link(k, `look-${v.key}-${l.id}-go`, "Show them", (cx) => this.goTo(cx, "traces", v, l.list))))));
  }

  runsSection(k, v) {
    if (!v.running?.length) return null;
    const over = new Set(v.stuck.map((r) => r.key));
    const rows = [...v.running].sort((a, b) => b.age_s - a.age_s);
    const sec = v_flex().pt(8);
    rows.slice(0, 6).forEach((r, i) => {
      const row = Button.new(`run-${v.key}-${r.key}`).tab_index(0).focus((el) => el.bg(k.selected)).py(7).gap(12).items_center().cursor_pointer().hover((s) => s.bg(k.hover)).on_click((_e, cx) => this.openTask(cx, v, r))
        .child(div().flex_none().w(demo() ? 0 : 60).text_size(13).text_color(k.dim).child(demo() ? "" : r.task))
        .child(div().flex_1().min_w(0).truncate().text_size(13).text_color(r.title ? k.fg : k.muted).child(r.title ? clean(r.title) : demo() ? "" : r.project ?? ""))
        .child(div().flex_none().w(96).text_size(13).text_color(k.muted).child(STAGE[r.stage] ?? r.stage ?? ""))
        .child(h_flex().flex_none().w(72).justify_end().child(div().text_size(13).text_color(over.has(r.key) ? k.bad : k.muted).child(dur(r.age_s))));
      sec.child(i < Math.min(rows.length, 6) - 1 ? row.border_b(1).border_color(k.line) : row);
    });
    if (rows.length > 6) sec.child(h_flex().pt(8).text_size(13).child(this.link(k, `run-${v.key}-all`, `All ${rows.length} runs`, (cx) => this.goTo(cx, "traces", v, "running"))));
    return sec;
  }

  // Every machine with its figures: sessions, memory, load, disk, swap, uptime. A figure turns red past its limit.
  resources(t, k, d, views) {
    const own = new Set(views.flatMap((v) => (v.machines ?? []).map((m) => m.name)));
    const rows = machineRows(d).filter((m) => !this.fac || own.has(m.name) || m.name === views[0]?.factory.machine);
    if (!rows.length) return this.empty(k, "No machine readings for this factory yet. Refresh to try again.");
    const gb = (mb) => (mb / 1024).toFixed(mb >= 10240 ? 0 : 1);
    const fac = {};
    for (const v of views.filter((x) => x.loaded)) for (const m of v.machines) fac[m.name] = { ...m, cap: v.cap };
    if (this.width < 900) {
      return v_flex().pt(16).child(this.empty(k, "Hardware covers the whole machine; task sessions come from the factory.")).children(rows.map((m) => {
        const body = v_flex().gap(8);
        if (!m.ok) body.child(div().text_color(k.bad).child("Unreachable"));
        else {
          const facts = [["Sessions", fac[m.name ?? ""] ? String(fac[m.name ?? ""].running) : "Unknown"],
            ["Memory used", m.mem_total_mb && m.mem_available_mb != null ? `${gb(m.mem_total_mb - m.mem_available_mb)} of ${gb(m.mem_total_mb)} GB` : "Unknown"],
            ["Load (1 minute)", m.load?.[0] != null ? `${m.load[0].toFixed(1)}${m.cpus ? ` / ${m.cpus} cores` : ""}` : "Unknown"],
            ["Disk free", m.disk_free_gb != null ? `${m.disk_free_gb} GB` : "Unknown"]];
          for (const [label, value] of facts) body.child(h_flex().gap(12).child(div().flex_1().text_color(k.muted).child(label)).child(div().child(value)));
        }
        return this.panel(k, m.label, body);
      }));
    }
    const COLS = [["Task sessions", 84], ["Memory used", 112], ["Load", 92], ["Disk free", 84], ["Swap used", 100], ["Up", 56]];
    const cell = (w, text, bad) => h_flex().flex_none().w(w).justify_end().child(div().text_size(13).text_color(text === "–" ? k.faint : bad ? k.bad : k.fg).child(text));
    const box = v_flex().rounded(16).border(1).border_color(k.line).bg(k.panel).overflow_hidden();
    box.child(h_flex().px(14).pt(10).pb(8).gap(12).items_center().border_b(1).border_color(k.line).text_size(12).text_color(k.dim)
      .child(div().flex_1().min_w(0).child("Machine"))
      .children(COLS.map(([label, w]) => h_flex().flex_none().w(w).justify_end().child(label))));
    rows.forEach((m, i) => {
      const f = fac[m.name ?? ""] ?? null;
      const memUsed = m.mem_total_mb && m.mem_available_mb != null ? 1 - m.mem_available_mb / m.mem_total_mb : null;
      const load = m.load?.[0];
      const swap = m.swap_total_mb > 0 ? m.swap_used_mb / m.swap_total_mb : null;
      const diskLow = m.disk_free_gb != null && m.disk_total_gb && (m.disk_free_gb < 20 || m.disk_free_gb / m.disk_total_gb < 0.05);
      const sub = !m.ok ? `unreachable${m.at ? `, last seen ${ago(m.at)} ago` : ""}`
        : [m.role ? "runs a factory" : null, [m.os, m.arch].filter(Boolean).join(" ") || null, m.cpus ? `${m.cpus} cores` : null].filter(Boolean).join(", ");
      const sessions = f ? (f.down ? "down" : `${f.running}${f.cap != null ? ` of ${f.cap}` : ""}`) : "–";
      const row = h_flex().id(`res-${m.key}`).px(14).py(10).gap(12).items_center()
        .child(v_flex().flex_1().min_w(0)
          .child(div().truncate().text_size(13).font_semibold().text_color(k.fg).child(m.label))
          .child(div().truncate().text_size(12).text_color(m.ok ? k.dim : k.bad).child(sub)))
        .child(cell(84, m.ok ? sessions : "–", Boolean(f?.down)))
        .child(cell(112, m.ok && m.mem_total_mb && m.mem_available_mb != null ? `${gb(m.mem_total_mb - (m.mem_available_mb ?? 0))} of ${gb(m.mem_total_mb)} GB` : "–", memUsed != null && memUsed >= 0.92))
        .child(cell(92, m.ok && load != null ? `${load.toFixed(1)}${m.cpus ? ` of ${m.cpus}` : ""}` : "–", load != null && m.cpus && load / m.cpus >= 0.95))
        .child(cell(84, m.ok && m.disk_free_gb != null ? `${m.disk_free_gb} GB` : "–", diskLow))
        .child(cell(100, m.ok && swap != null && !hidden("swap") ? `${gb(m.swap_used_mb)} of ${gb(m.swap_total_mb)} GB` : "–", swap != null && swap >= 0.95))
        .child(cell(56, m.ok && m.uptime_s ? dur(m.uptime_s) : "–", false));
      box.child(i < rows.length - 1 ? row.border_b(1).border_color(k.line) : row);
    });
    return v_flex().child(this.heading(k, "Resources", "task sessions from the factory; hardware covers the whole machine")).child(box);
  }

  renderFull() {
    const t = theme(), k = this.ink(t), d = data(), all = factoryViews(d);
    if (d.config && this.fac && !all.some((v) => v.key === this.fac)) { this.fac = null; this.project = null; }
    if (d.config && !this.fac && all.length === 1) this.fac = all[0].key;
    const original = all.find((v) => v.key === this.fac);
    if (this.project && original?.loaded && !original.projects.includes(this.project)) this.project = null;
    const views = this.selectedViews(all);
    const section = ["board", "traces"].includes(this.tab) ? "work" : ["spend", "resources"].includes(this.tab) ? "insights" : this.tab === "settings" ? "settings" : "home";
    const tabs = [["home", "Home", "overview"], ["work", "Work", "board"], ["insights", "Insights", "spend"], ["settings", "Settings", "settings"]];
    const title = { overview: "Home", results: "Results", board: "Board", traces: "Tasks", spend: "Spend", resources: "Machines", settings: "Settings" }[this.tab];
    const header = v_flex().px(this.width < 700 ? 16 : 32).pt(16).pb(12).border_b(1).border_color(k.line).bg(k.bg)
      .child(h_flex().flex_wrap().gap(16).items_center().child(this.scopeBar(k, all))
      .child(h_flex().flex_wrap().gap(4).children(tabs.map(([id, label, tab]) =>
        this.button(k, `nav-${id}`, label, (cx) => this.goTo(cx, tab)).selected(section === id)
          .border_color(alpha(k.bg, "00")).when(section === id, (el) => el.bg(k.selected).font_semibold())))));
    const sub = section === "work" ? [["board", "Board"], ["traces", "Tasks"]]
      : section === "insights" ? [["spend", "Spend"], ["resources", "Machines"]]
      : section === "home" ? [["overview", "Attention & activity"], ["results", "Results"]] : [];
    if (sub.length) header.child(h_flex().flex_wrap().pt(8).gap(12).children(sub.map(([id, label]) =>
      this.link(k, `tab-${id}`, label, (cx) => this.goTo(cx, id)).selected(this.tab === id)
        .when(this.tab === id, (el) => el.text_color(k.fg).border_b(2).border_color(k.on)))));
    const sources = this.tab === "spend" ? ["now", "spend"] : ["overview", "results"].includes(this.tab) ? ["now", "flow"] : ["now"];
    const reading = readStatus(views, sources);
    const fresh = reading.at ? `${reading.missing || reading.failed || reading.incomplete ? "Partial · " : ""}Read ${ago(reading.at) === "now" ? "just now" : `${ago(reading.at)} ago`}` : "Waiting for a factory";
    const page = v_flex().w_full().max_w(this.tab === "board" ? 1440 : 1280).mx_auto().px(this.width < 700 ? 16 : 32).pt(24).pb(32)
      .child(h_flex().flex_wrap().gap(12).items_center()
        .child(div().flex_1().text_size(28).font_semibold().child(title))
        .child(div().id("fresh").text_size(12).text_color(k.muted).child(this.refreshing || reading.refreshing ? `Refreshing · ${fresh}` : fresh))
        .child(this.button(k, "refresh", "Refresh", (cx) => { this.refreshing = true; tick(this.me, cx, true); if (original && this.project) loadScope(cx, original.factory, this.project, true); this.askBoard(cx, true); const trace = views.find((v) => v.key === this.fac)?.trace; if (this.tab === "traces" && trace?.key && original) loadTrace(cx, original.factory, trace.key, this.project); cx.notify(); })));
    const body = this.tab === "overview" ? this.homeTab(t, k, d, views)
      : this.tab === "results" ? this.resultsTab(k, views)
      : this.tab === "board" || this.tab === "traces" ? (!this.fac && all.length > 1
        ? v_flex().child(this.empty(k, "Choose a factory to inspect its tasks.")).child(this.factoryChoices(k, all))
        : this.tab === "board" ? this.boardTab(t, k, views) : this.tracesTab(t, k, views))
      : this.tab === "spend" ? this.spendTab(t, k, views)
      : this.tab === "resources" ? this.resources(t, k, d, views)
      : this.settingsTab(k, views);
    page.child(body);
    return v_flex().id("root").size_full().bg(k.bg).text_color(k.fg).text_size(14)
      .on_size_change((size, cx) => { if (Math.abs(size.width - this.width) > 10) { this.width = size.width; cx.notify(); } })
      .child(header).child(v_flex().id(`scroll-${this.tab}-${this.fac}-${this.project}`).flex_1().min_h(0).overflow_y_scrollbar().child(page));
  }

  factoryChoices(k, views) {
    return v_flex().gap(8).children(views.map((v) => this.button(k, `choose-${v.key}`, `${v.label}${v.loaded ? ` · ${openRuns(v)} open tasks` : ` · ${v.state}`}`, (cx) => this.selectScope(cx, factoryViews(), v.key))));
  }

  homeTab(t, k, d, views) {
    const out = v_flex(), items = this.waiting(d, views);
    const unknown = views.filter((v) => v.state !== "live");
    const n = views.filter((v) => v.state === "live").reduce((sum, v) => sum + (v.needsCount ?? 0), 0);
    const lead = n ? `${n} ${n === 1 ? "item needs" : "items need"} your attention` : unknown.length ? "Some factories have not answered" : "Nothing needs your attention";
    out.child(div().pt(8).text_size(16).text_color(n ? k.accent : k.muted).child(lead));
    if (items.length) {
      const list = this.needsList(k, this.attentionExpanded ? items : items.slice(0, 5));
      if (items.length > 5) list.child(this.link(k, "attention-more", this.attentionExpanded ? "Show less" : `Show all ${items.length} groups`, (cx) => { this.attentionExpanded = !this.attentionExpanded; cx.notify(); }));
      out.child(this.panel(k, "Needs you", list));
    }
    for (const v of unknown) out.child(this.empty(k, `${v.label}: ${v.loaded ? `showing the last answer from ${ago(v.at)} ago` : v.error ? "unreachable" : "connecting…"}. Refresh to try again.`));
    for (const a of alerts(d).filter((a) => /^(usage-|config):?/.test(a.key))) out.child(this.empty(k, a.text));
    if (views.length > 1) out.child(this.heading(k, "Factories")).child(this.factoriesTable(t, k, views));
    for (const v of views.filter((x) => x.loaded)) {
      const c = v.counts;
      const activity = v_flex().gap(8)
        .child(div().text_size(16).child(`${c.working} task runs working or checking${this.project && !demo() ? ` in ${this.project}` : ""}`))
        .child(div().whitespace_normal().text_size(13).text_color(k.muted).child(`${c.ci} in CI · ${c.merge} waiting to merge · ${c.held} held. Herdr’s Agents sidebar includes sessions across all machines.`))
        .child(div().whitespace_normal().text_size(13).text_color(k.muted).child(v.planner?.on ? "Planner session available. An open session does not mean it is working." : "No available planner session reported."));
      const runs = this.runsSection(k, v);
      if (runs) activity.child(runs);
      out.child(this.panel(k, views.length > 1 ? `Activity · ${v.label}` : "Activity", activity,
        this.link(k, `activity-${v.key}`, "All tasks", (cx) => this.goTo(cx, "traces", v, "running"))));
      const look = this.lookSection(k, v);
      if (look) out.child(look);
    }
    return out;
  }

  resultsTab(k, views) {
    const out = v_flex().child(this.empty(k, "Completed tasks and their evidence. Open a task to inspect its prompts, actions and outcome."));
    for (const v of views) {
      if (!v.loaded) { out.child(this.empty(k, `${v.label}: ${v.error ? "unreachable" : "connecting…"}. Refresh to try again.`)); continue; }
      if (v.scopeError) out.child(this.empty(k, `${v.label}: project results could not be refreshed. Showing the available snapshot.`));
      const rows = [...traceLists(v).merged, ...traceLists(v).failed];
      const body = v_flex().gap(4);
      for (const r of rows.slice(0, 8)) body.child(this.link(k, `result-${v.key}-${r.key}`, clean(r.title || (demo() ? "Task" : r.task)), (cx) => this.openTrace(cx, v, r.key)));
      if (!rows.length) body.child(this.empty(k, "No completed tasks in this snapshot."));
      const url = webUrl("/results", v.factory, { project: this.project });
      if (url) body.child(this.link(k, `results-${v.key}`, "All results in web", () => openUrl(url)));
      out.child(this.panel(k, v.label, body));
    }
    return out;
  }

  settingsTab(k, views) {
    const out = v_flex().child(this.empty(k, "Choose a category to edit this factory in the web console. Sign-in, validation and confirmation stay with the factory."));
    const categories = [["general", "General", "Factory behavior and registered projects"], ["agents", "Agents", "Models, roles and session behavior"], ["limits", "Limits", "Budgets and concurrency"], ["review", "Review & merge", "Review requirements and merge policy"], ["guardrails", "Guardrails", "Safety controls and policy sources"], ["machines", "Machines", "Capacity, labels and task eligibility"], ["skills", "Skills & plugins", "Registered skills and role plugins"], ["mcp", "Connectors", "Effective MCP configuration"]];
    for (const v of views) {
      const body = v_flex();
      for (const [path, title, description] of categories) {
        const url = webUrl(`/settings/${path}`, v.factory, { project: this.project });
        body.child((this.width && this.width < 600 ? v_flex() : h_flex()).py(8).gap(12).items_start().border_b(1).border_color(k.line)
          .child(v_flex().flex_1().min_w(0).gap(4).child(div().text_size(16).child(title)).child(div().whitespace_normal().text_size(13).text_color(k.muted).child(description)))
          .when(Boolean(url), (el) => el.child(this.button(k, `setting-${v.key}-${path}`, `Open ${title}`, () => openUrl(url)))));
      }
      if (!webUrl("/settings/general", v.factory)) body.child(this.empty(k, "A browser address is not configured for this factory. Set its web_url in dashboard.json to open the existing editors."));
      out.child(this.panel(k, v.label, body));
    }
    return out;
  }

  // ---- the other tabs ----------------------------------------------------------------

  // Which factory a tab shows, and the chips that pick it (shown when there is more than one).
  picked(views) {
    const live = views.filter((v) => v.loaded);
    return views.find((v) => v.key === this.fac) ?? busiest(live);
  }

  // The board is asked while the Board or Traces tab is open: at once on a click, else when the last ask is 30 s old.
  askBoard(cx, now = false) {
    const raw = factoryViews().find((v) => v.key === this.fac);
    if (raw && this.project) loadScope(cx, raw.factory, this.project);
    if (this.tab !== "board" && this.tab !== "traces" && this.tab !== "results") return;
    const available = factoryViews();
    if (!this.fac && available.length > 1) return;
    const v = this.picked(available);
    if (!v?.loaded) return;
    if (this.first) {
      const key = this.first;
      this.first = null;
      return this.openTrace(cx, v, key);
    }
    const project = v.projects.includes(this.project) ? this.project : null;
    if (project) loadScope(cx, v.factory, project);
    const b = v.board;
    if (now || !b || (b.project ?? null) !== project || Date.now() - Math.max(b.at ?? 0, b.tried ?? 0) > 30_000) loadBoard(cx, v.factory, project);
  }

  chips(k, id, items, current, pick) {
    return h_flex().flex_wrap().gap(4).children(items.map(([value, label]) =>
      this.button(k, `${id}-${value ?? "all"}`, label, (cx) => { pick(value, cx); this.askBoard(cx, true); cx.notify(); })
        .selected(value === current).border_color(value === current ? k.edge : alpha(k.bg, "00"))
        .when(value === current, (el) => el.bg(k.selected).font_semibold())));
  }

  empty(k, text) {
    return div().py(18).max_w(640).text_size(13).text_color(k.muted).child(text);
  }

  // Why a factory has no board to show, in a sentence; null when it has one.
  noBoard(k, v) {
    const b = v.board;
    if (b?.columns) return null;
    if (!b) return this.empty(k, "Loading the board…");
    if (b.old) return this.empty(k, `${v.label} runs a build from before the board. Update the factory to see its tasks by column. Home and Spend remain available.`);
    return div().py(18).text_size(13).text_color(k.bad).child(`The board did not load: ${demo() ? "not reachable" : b.error}`);
  }

  // A task: its session's terminal when one is open here, else its trace in this tab.
  openTask(cx, v, row) {
    const term = workerTerminal(row.task, undefined, v, row.machine || String(row.key ?? "").split("/")[0] || null);
    if (term) return run("agent.focus", { terminal: term });
    this.openTrace(cx, v, row.key);
  }

  // Show a view of a factory in this tab: no browser, no web address needed.
  goTo(cx, tab, v, list) {
    this.tab = tab;
    this.shown = {};
    if (v) { this.fac = v.key; if (!v.projects.includes(this.project)) this.project = null; }
    if (list) this.list = list;
    this.askBoard(cx, true);
    cx.notify();
  }

  openTrace(cx, v, key) {
    this.tab = "traces";
    this.fac = v.key;
    this.shown = {};
    loadTrace(cx, v.factory, key, this.project);
    this.askBoard(cx);
    cx.notify();
  }

  // Tasks as cards, in the column of where each is now and under the reason it waits there. A click opens the trace.
  boardTab(t, k, views) {
    const v = this.picked(views);
    const out = v_flex();
    if (!v) return out.child(this.empty(k, "No factory has answered yet."));
    if (!v.loaded) return out.child(this.empty(k, `${v.label}: ${v.error ? "unreachable. Refresh to try again." : "connecting…"}`));
    const b = v.board;
    const bar = h_flex().pb(18).gap(28).items_center().text_size(13);
    bar.child(div().flex_1());
    if (b?.columns) bar.child(div().text_color(k.muted).child(`${b.open} open task${b.open === 1 ? "" : "s"}, ${b.done.merged} merged today${b.error ? `, last answer ${ago(b.at)} ago` : ""}`));
    out.child(bar);
    const none = this.noBoard(k, v);
    if (none) return out.child(none);
    if (!b.open && !b.columns.some((c) => c.count)) {
      const other = busiest(views.filter((x) => x.loaded && x.key !== v.key));
      const msg = h_flex().flex_wrap().gap(6).py(18).text_size(13).text_color(k.muted)
        .child(`Nothing is open on ${v.label}${this.project ? ` in ${this.project}` : ""}, and nothing finished today.`);
      if (other && openRuns(other)) msg.child(this.link(k, "bo", `${other.label} has ${openRuns(other)} open`, (cx) => { this.fac = other.key; this.project = null; this.askBoard(cx, true); cx.notify(); }));
      return out.child(msg);
    }
    const drift = Math.max(0, Math.round((Date.now() - b.at) / 1000));
    const card = (col, g, c, i) => {
      const right = col.id === "done" ? (c.note ? brief(c.note, 22) : clock(c.at)) : c.note && c.note.length <= 22 && !demo() && col.id !== "held" ? c.note : dur(c.age_sec + drift);
      const title = c.title ? clean(c.title) : demo() ? "Task" : c.task;
      const el = Button.new(`card-${col.id}-${g.cause}-${i}`).tab_index(0).disabled(!c.key).items_start().text_left().flex_col().focus((el) => el.border_color(k.accent)).mb(6).px(10).py(9).rounded(6).border(1).border_color(k.line).bg(k.panel)
        .child(div().when(Boolean(c.title), (x) => x.h(36)).overflow_hidden().whitespace_normal().line_height(1.38).text_size(13).text_color(k.fg).child(title))
        .child(h_flex().pt(6).gap(8).text_size(12)
          .child(div().flex_1().min_w(0).truncate().text_color(k.muted).child(demo() || !c.title ? "" : c.task))
          .child(div().flex_none().text_color(col.id === "held" ? k.accent : g.bad ? k.bad : k.muted).child(right)));
      return c.key ? el.cursor_pointer().hover((st) => st.border_color(k.accent)).on_click((_e, cx) => this.openTrace(cx, v, c.key)) : el;
    };
    const column = (col) => {
      const el = v_flex().flex_1().min_w(0)
        .child(h_flex().mb(8).pb(8).border_b(1).border_color(k.line).text_size(13)
          .child(div().flex_1().font_semibold().text_color(col.id === "held" ? k.accent : k.fg).child(col.name)).child(div().text_color(col.id === "held" ? k.accent : k.muted).child(String(col.count))));
      if (col.id === "done") {
        const d = b.done;
        const parts = [[d.merged, "merged"], [d.failed_refiled, "failed and re-filed"], [d.cancelled, "cancelled"]].filter(([n]) => n > 0);
        if (parts.length) el.child(div().pb(4).whitespace_normal().text_size(13).text_color(k.muted).child(parts.map(([n, w]) => `${n} ${w}`).join(", ")));
      }
      if (!col.count) el.child(div().py(4).text_size(12).text_color(k.faint).child("none"));
      for (const g of col.groups) {
        const cause = g.cause || (g.bad && col.id !== "held" ? "Over the stage limit" : "");
        if (cause) el.child(div().pt(8).pb(6).text_size(12).text_color(col.id === "held" ? k.accent : g.bad ? k.bad : k.muted).child(col.id === "done" && !g.bad ? cause : `${cause} (${g.count})`));
        g.cards.forEach((c, i) => {
          el.child(card(col, g, c, i));
          if (col.id === "held" && c.pr && !demo()) el.child(h_flex().pb(8).px(2).text_size(12).child(this.link(k, `held-pr-${i}`, `Open PR ${String(c.pr).split("/").pop()}`, () => openUrl(c.pr))));
        });
        if (g.count > g.cards.length && !(col.id === "done" && !g.bad)) el.child(div().px(2).pb(4).text_size(12).text_color(k.muted).child(`${g.count - g.cards.length} more`));
      }
      if (col.id === "done" && col.count && webUrl("/flow", v.factory, { project: this.project })) el.child(h_flex().px(2).pt(2).text_size(12).child(this.link(k, "done-all", "All of today", () => openUrl(webUrl("/flow", v.factory, { project: this.project })))));
      return el;
    };
    const cols = b.columns.filter((c) => c.count > 0);
    const ncols = this.width < 600 ? 1 : this.width < 900 ? 2 : this.width < 1200 ? 3 : 6;
    const rows = [];
    for (let i = 0; i < cols.length; i += ncols) rows.push(cols.slice(i, i + ncols));
    for (const r of rows) out.child(h_flex().pb(22).gap(14).items_start().children(r.map(column)));
    return out;
  }

  // One task from dispatch to merge, as phases: what the runner did, what it sent, what it cost.
  tracesTab(t, k, views) {
    const v = this.picked(views);
    const out = v_flex();
    if (!v) return out.child(this.empty(k, "No factory has answered yet."));
    if (!v.loaded) return out.child(this.empty(k, `${v.label}: ${v.error ? "unreachable. Refresh to try again." : "connecting…"}`));
    const lists = traceLists(v);
    const b = v.board;
    const totals = b?.columns ? {
      look: b.columns.filter((c) => c.id !== "queued" && c.id !== "done").reduce((n, c) => n + (c.id === "held" ? c.count : c.groups.filter((g) => g.bad).reduce((m, g) => m + g.count, 0)), 0),
      running: b.columns.filter((c) => c.id !== "queued" && c.id !== "done").reduce((n, c) => n + c.count, 0),
      merged: b.done.merged, failed: b.done.failed + b.done.failed_refiled,
    } : Object.fromEntries(Object.entries(lists).map(([id, rows]) => [id, rows.length]));
    const LISTS = [["look", "Needs a look"], ["running", "Running"], ["merged", "Merged today"], ["failed", "Failed today"]];
    const bar = h_flex().pb(18).gap(28).items_center().text_size(13);
    bar.child(this.chips(k, "tl", LISTS.map(([id, label]) => [id, `${label} ${totals[id]}`]), this.list, (id) => { this.list = id; }));
    out.child(bar);
    const tr = v.trace;
    const rows = lists[this.list] ?? [];
    if (totals[this.list] > Math.min(rows.length, 40)) out.child(div().pb(12).whitespace_normal().text_size(13).text_color(k.muted).child(`Showing ${Math.min(rows.length, 40)} of ${totals[this.list]} tasks in this snapshot.`));
    const allTasks = webUrl(this.list === "merged" || this.list === "failed" ? "/results" : "/tasks", v.factory, { project: this.project });
    if (allTasks && totals[this.list] > Math.min(rows.length, 40)) out.child(this.link(k, "tasks-all", "Open all tasks in web", () => openUrl(allTasks)));
    const narrow = this.width < 900;
    const list = v_flex().flex_none().when(!narrow, (el) => el.w(280)).when(narrow, (el) => el.w_full());
    for (const r of rows.slice(0, 40))
      list.child(Button.new(`tl-${r.key}`).tab_index(0).w_full().items_start().text_left().flex_col().focus((el) => el.bg(k.selected)).px(10).py(8).rounded(6).border(1).cursor_pointer()
        .when(tr?.key === r.key, (el) => el.bg(k.panel).border_color(k.line))
        .when(tr?.key !== r.key, (el) => el.border_color(alpha(t.background, "00")).hover((st) => st.bg(k.hover)))
        .on_click((_e, cx) => this.openTrace(cx, v, r.key))
        .child(div().truncate().text_size(13).text_color(k.fg).child(r.title ? clean(r.title) : demo() ? "Task" : r.task))
        .child(div().truncate().pt(2).text_size(12).text_color(k.muted).child([demo() || !r.title ? null : r.task, demo() ? r.why.replace(/\bT-\d+\b/g, "a task") : r.why].filter(Boolean).join(", "))));
    if (!rows.length) list.child(div().px(10).py(8).text_size(13).text_color(k.muted).child(this.list === "look" ? "Nothing needs a look." : "None today."));
    if (v.board?.old) list.child(div().px(10).pt(12).whitespace_normal().text_size(12).text_color(k.muted).child("This factory runs an older build: no titles and no prompt text until it is updated."));

    const detail = v_flex().flex_1().min_w(0).when(narrow, (el) => el.w_full());
    if (!tr) detail.child(this.empty(k, "Choose a task to inspect its prompts, actions and outcome."));
    else if (tr.loading) detail.child(this.empty(k, "Loading the trace…"));
    else if (tr.error) detail.child(div().py(18).text_size(13).text_color(k.bad).child(`The trace did not load: ${demo() ? "not reachable" : tr.error}`));
    else {
      const tv = traceView(tr);
      const title = tr.title ?? [...rows, ...lists.running].find((r) => r.key === tr.key)?.title;
      const held = tv.state === "held" ? [...tr.steps].reverse().find((s) => s.kind === "run.held")?.summary.replace(/^held:\s*/, "") : null;
      const lede = [demo() ? null : tr.task, tr.goal && !demo() ? `goal ${tr.goal}` : null, tr.project && !demo() ? `project ${tr.project}` : null].filter(Boolean).join(", ");
      const state = held ? `Held for you: ${clean(held)}.` : `${tv.state[0].toUpperCase()}${tv.state.slice(1)}.`;
      detail.child(div().text_size(22).font_semibold().text_color(k.fg).child(title ? clean(title) : demo() ? "Task" : tr.task))
        .child(h_flex().flex_wrap().pt(4).pb(18).gap(14).text_size(13)
          .child(div().w_full().whitespace_normal().text_color(held ? k.accent : k.muted).child(`${lede ? `${lede}. ` : ""}${state}`))
          .when(Boolean(tr.pr) && !demo(), (el) => el.child(this.link(k, "tr-pr", `Open PR ${String(tr.pr).split("/").pop()}`, () => openUrl(tr.pr))))
          .when(Boolean(taskUrl(v.factory, tr.key, { project: this.project })), (el) => el.child(this.link(k, "tr-open", "Open the full page", () => openUrl(taskUrl(v.factory, tr.key, { project: this.project }))))));
      const fact = (big, small) => v_flex().min_w(112).max_w(180).flex_none().whitespace_normal().child(div().text_size(15).font_semibold().text_color(k.fg).child(big)).child(div().text_size(12).text_color(k.muted).child(small));
      const n = (c, w) => `${c} ${w}${c === 1 ? "" : "s"}`;
      detail.child(h_flex().flex_wrap().py(12).gap(24).border_t(1).border_b(1).border_color(k.line)
        .child(fact(tv.sec != null ? dur(tv.sec) : "–", tv.open ? "since dispatch" : "from dispatch to the end"))
        .child(fact(tr.usd != null ? money(tr.usd) : "–", n(tv.sessions, "session")))
        .child(fact(n(tv.rounds, "gate round"), `${tv.blocks} blocked`))
        .child(fact(n(tv.prompts, "prompt"), "sent by the runner")));
      tv.phases.forEach((ph, pi) => {
        detail.child(h_flex().pt(22).pb(4).gap(10).items_center().text_size(13)
          .child(div().font_semibold().text_color(k.fg).child(ph.name))
          .child(div().text_color(k.muted).child([ph.sec ? dur(ph.sec) : null, ph.usd ? money(ph.usd) : null].filter(Boolean).join(", "))));
        ph.rows.forEach((r, i) => {
          const id = `${pi}-${i}`;
          const open = Boolean(this.shown[id]);
          const body = v_flex().flex_1().min_w(0)
            .child(h_flex().gap(10).items_start()
              .child(div().flex_1().min_w(0).whitespace_normal().text_color(r.bad ? k.bad : k.fg).child(`${clean(r.text)}${r.times > 1 ? `, ${r.times} times` : ""}`))
              .when(Boolean(r.prompt), (el) => el.child(this.link(k, `pr-${id}`, open ? "Hide" : "Show", (cx) => { this.shown[id] = !open; cx.notify(); })))
              .when(Boolean(r.pr) && !demo(), (el) => el.child(this.link(k, `st-${id}-pr`, "PR", () => openUrl(r.pr)))));
          if (r.prompt && open && !demo())
            body.child(v_flex().mt(6).mb(4).px(12).py(10).rounded(6).border(1).border_color(k.line).bg(k.panel).text_size(12).text_color(k.muted)
              .children(r.prompt.text.split("\n").slice(0, 60).map((line) => div().whitespace_normal().min_h(16).child(line)))
              .when(r.prompt.cut || r.prompt.lines > 60, (el) => el.child(div().pt(8).text_color(k.faint).child(`The start of ${r.prompt.lines} lines. The whole prompt is on the factory's page.`))));
          detail.child(h_flex().id(`st-${id}`).py(6).gap(12).items_start().border_b(1).border_color(k.line).text_size(13)
            .child(div().flex_none().w(48).text_color(k.muted).child(clock(r.ts)))
            .child(body)
            .child(h_flex().flex_none().w(60).justify_end().child(div().text_color(k.muted).child(r.usd ? money(r.usd) : ""))));
        });
      });
      if (!tr.v1) detail.child(div().pt(10).text_size(12).text_color(k.muted).child("Prompt text shows here once this factory is updated."));
    }
    return out.child((narrow ? v_flex() : h_flex()).gap(24).items_start().child(list).child(detail));
  }

  // Where the money went: per day, per role, and the most expensive tasks of the last 7 days.
  spendTab(t, k, views) {
    const out = v_flex();
    const today = spendSummary(views, "today"), week = spendSummary(views, "week");
    out.child(div().pt(8).text_size(16).text_color(k.muted).child("Estimated from recorded usage at API prices. These figures are not a bill."));
    const summary = v_flex().gap(12);
    for (const [label, result] of [["Today", today], ["Last 7 days", week]]) summary.child(h_flex().gap(12)
      .child(div().flex_1().child(label))
      .child(div().font_semibold().child(result.value == null ? "Not available" : `${money(result.value)}${result.partial ? ` · partial${result.known < result.total ? ` (${result.known}/${result.total} factories)` : ""}` : ""}`)));
    out.child(this.panel(k, "Spend estimate", summary));
    const table = (id, heads, rows) => {
      const box = v_flex().gap(0);
      const widths = this.width < 600 ? [0, 76, 64] : [0, 130, 100];
      box.child(h_flex().pb(8).gap(12).text_size(12).text_color(k.muted)
        .children(heads.map((label, i) => div().when(i === 0, (el) => el.flex_1().min_w(0)).when(i > 0, (el) => el.flex_none().w(widths[i]).text_right()).child(label))));
      for (const [i, row] of rows.entries()) box.child((row.go ? Button.new(`${id}-${i}`).tab_index(0).cursor_pointer().on_click((_e, cx) => row.go(cx)).focus((el) => el.bg(k.selected)) : h_flex().id(`${id}-${i}`))
        .w_full().py(8).gap(12).border_t(1).border_color(k.line).text_size(14)
        .when(Boolean(row.go), (el) => el.hover((s) => s.bg(k.hover)))
        .children(row.cells.map((text, j) => div().when(j === 0, (el) => el.flex_1().min_w(0).whitespace_normal()).when(j > 0, (el) => el.flex_none().w(widths[j]).text_right()).child(text))));
      return box;
    };
    for (const v of views) {
      if (!v.loaded) { out.child(this.empty(k, `${v.label}: no readings yet.`)); continue; }
      const s = v.spend, suffix = views.length > 1 ? ` · ${v.label}` : "";
      if (v.state !== "live") out.child(this.empty(k, `${v.label}: last known figures, read ${ago(v.at)} ago.`));
      if (v.scopeLoading) out.child(this.empty(k, "Loading this project’s readings…"));
      if (v.scopeError) out.child(this.empty(k, "Some project readings could not be loaded. Refresh to retry, or open detailed spend below."));
      if (s.read?.failed) out.child(this.empty(k, "The latest spend request failed; any figures below are the last known reading."));
      if (s.pending) out.child(this.empty(k, "Some usage is still being priced. Refresh to check again."));
      if (!s.daily.length && !s.roles.length) out.child(this.empty(k, "The detailed spend reading is not available yet. Refresh to try again."));
      if (s.daily.length) {
        const days = v_flex();
        const max = Math.max(1, ...s.daily.map((x) => x.usd ?? 0));
        const available = Math.max(0, Math.min(640, Math.min(this.width || 700, 1280) - (this.width < 700 ? 32 : 64) - 34 - 136 - 24));
        for (const x of s.daily) days.child(h_flex().py(8).gap(12).items_center().text_size(14)
          .child(div().flex_none().w(60).text_color(k.muted).child(String(x.day).slice(5)))
          .child(h_flex().flex_1().min_w(0).child(div().flex_none().h(8).rounded(4).w(x.usd == null ? 0 : Math.round((x.usd / max) * available)).bg(k.merge)))
          .child(div().flex_none().w(76).text_right().child(x.usd == null ? "Unknown" : money(x.usd))));
        out.child(this.panel(k, `Per day${suffix}`, days));
      }
      if (s.roles.length) out.child(this.panel(k, `By role${suffix}`, v_flex()
        .child(table(`role-${v.key}`, ["Role", "Polling est.", "Spend est."], s.roles.map((r) => ({ cells: [r.role, r.pollingPct == null ? "Unknown" : `${Math.round(r.pollingPct)}%`, r.usd == null ? "Unknown" : money(r.usd)] }))))
        .child(div().pt(8).whitespace_normal().text_size(13).text_color(k.muted).child("Polling is a heuristic estimate from recorded activity; it does not establish avoidable cost."))));
      if (s.top.length && !demo()) out.child(this.panel(k, `Tasks by spend${suffix}`, table(`top-${v.key}`, ["Task", "Sessions", "Spend est."], s.top.map((x) => ({
        go: (cx) => this.openTrace(cx, v, x.key), cells: [x.title || x.task, x.sessions == null ? "Unknown" : String(x.sessions), x.usd == null ? "Unknown" : money(x.usd)],
      })))));
      const url = webUrl("/spend", v.factory, { project: this.project });
      if (url) out.child(h_flex().pt(12).child(this.link(k, `sp-${v.key}`, `Open detailed spend${suffix}`, () => openUrl(url))));
    }
    return out;
  }

}

const clock = (ts) => {
  const dt = new Date(ts);
  return Number.isNaN(dt.getTime()) ? "" : `${String(dt.getHours()).padStart(2, "0")}:${String(dt.getMinutes()).padStart(2, "0")}`;
};

// The stages in plain words.
const STAGE = { dispatched: "working", gate: "in the gate", judge: "with the judge", ci: "in CI", merge: "to merge", held: "held" };
