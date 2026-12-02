# obs UI design direction

The target look and behaviour of `hivemill obs`, for the tasks that build the pages. The shell and the tokens below are built (`go/internal/hm/assets/obs/page.html` and `app.css`); the page sections describe each screen's own step.

## Direction

Design read: a read-only product UI for engineers who scan it to find what is running, stuck or costly. It should feel modern, calm and dense.

The owner approved one design: a compact rail, a slim top bar, honey on graphite. What it keeps to:

- **Dense information.** Tables and the board are the main content. No cards around numbers and no big-number hero blocks.
- **Calm type.** Inter for text, JetBrains Mono for what is read character by character (ids, times, code). Few sizes, tabular figures where numbers line up.
- **Strong hierarchy.** Each page answers one question first. Size, weight, space and hairlines carry the order, not boxes or colour.
- **Honey is spent on four things.** Links and PR numbers, what waits for the owner, the current screen, and the focus ring. Ids, counts and metadata stay neutral. Red is trouble only.
- **Motion only where it explains state.** Colours ease on hover and focus, and a screen change cross-fades the content. Nothing else moves.

Dials: low layout variance, very low motion, high density. The brand stays: the name `hivemill`, honey as the one accent, hairlines, no shadows. URLs stay. The first screen is called Overview.

## Tokens

Both themes use the same names, so components never hold a raw colour. The theme follows `prefers-color-scheme` unless `?theme=light` or `?theme=dark` is set.

### Colour

| Token | Light | Dark | Use |
|---|---|---|---|
| `--bg` | `#f7f7f5` | `#161618` | page |
| `--panel` | `#ffffff` | `#1d1d20` | top bar, inputs, buttons |
| `--head` | `#eeeeeb` | `#26262a` | row hover |
| `--rail` | `#eeeeeb` | `#161618` | the rail |
| `--col` | `#eeeeeb` | `#1d1d20` | a board column |
| `--card` | `#ffffff` | `#26262a` | a board card |
| `--sel` | `#e3e3df` | `#2e2e33` | the current item, hover in the rail and on buttons |
| `--fg` | `#1c1c1a` | `#ececea` | text |
| `--muted` | `#5f5f58` | `#a5a59e` | secondary text |
| `--line` | `#dcdcd7` | `#343439` | hairlines under headings and table heads |
| `--line2` | `#e9e9e5` | `#2a2a2e` | hairlines between rows |
| `--edge` | `#85857d` | `#6e6e76` | input and button edges |
| `--honey` | `#b7791f` | `#f0b23a` | accent marks: the waits dot, the current screen's outline |
| `--honey-fg` | `#85560c` | `#f0b23a` | accent text and the focus ring |
| `--honey-bg` | `#f6ead2` | `#3a2e14` | text selection |
| `--ok` | `#256b39` | `#6cc686` | success |
| `--warn` | `#7a5000` | `#e8b64a` | held, pending |
| `--bad` | `#a8221b` | `#ff8a80` | failure |
| `--s0` | `#b7791f` | `#c98500` | first chart series (task, merged): honey |
| `--s1` | `#2a78d6` | `#3987e5` | second chart series (judge): blue |
| `--s2` | `#199e70` | `#199e70` | third chart series (planner): green |

The series colours are chosen per theme and validated as a set (see Charts). In light `--s0` is `--honey`; in dark the accent is too light for a filled bar, so the series takes a deeper step of the same hue. Status colours mean state only and always come with a word. Measured contrast: every text colour (`--fg`, `--muted`, `--honey-fg`, `--ok`, `--warn`, `--bad`) is at least 4.9:1 on every background above in both themes, and `--edge` is at least 3.2:1 on the page, the bar and the rail. `obs_design_test.go` holds the 4.5:1 and 3:1 floors.

### Type scale

Families: `--sans` is `"Inter"` and `--mono` is `"JetBrains Mono"`, each followed by the system faces. Both ship in the binary as Latin subsets (`assets/obs/fonts/`, about 44 KB together): Inter as one variable file for weights 400 to 600, JetBrains Mono at 400 and 500. The `@font-face` rules open `app.css` with `font-display: swap`, and the content security policy has `font-src 'self'`. The system faces show while a file loads and for characters outside Latin. A font's address carries the start of its hash, so it is cached for a year; everything else stays `no-store`.

| Token | Size | Use |
|---|---|---|
| `--t-xs` | 0.6875rem | rail labels, table heads, card metadata |
| `--t-s` | 0.75rem | section headings (600), controls, footnotes, counts |
| `--t-m` | 0.8125rem | body text and tables, line height 1.5 |
| `--t-l` | 0.875rem | the brand, the breadcrumb and its `h1`, names |
| `--mono-s` | 0.6875rem | mono text |

Nothing renders below 11px. Chart text stays 12px. Weights are 400, 500 for labels and 600 for names and headings. Numbers that line up use `font-variant-numeric: tabular-nums` and align right. Prose notes stop at 70ch.

### Spacing, shape and motion

- Scale: 4, 8, 12, 16, 24, 32px (`--sp1` to `--sp6`). Inside a group 4 or 8. `--gut` is the page gutter and `--sec` the space above a section: 24px, and 16px below 1200px wide.
- Table rows are 27px high with a 12px gap between columns.
- Radius: 4px on inputs, buttons and cards, 5px on a board column, 0 elsewhere. No shadows.
- Motion: one curve, `cubic-bezier(.2,.8,.2,1)`. Hover and focus ease colours in 100ms. A screen change is a cross-document view transition (`@view-transition { navigation: auto; }`): the old content fades out in 120ms and the new one fades in with 6px of rise in 160ms, while the rail and the bar stay still. Only colours, opacity and transform move, never a property that causes layout. All of it sits inside `@media (prefers-reduced-motion: no-preference)`.

## Pages

### Shared shell

- A 200px rail, fixed while the content scrolls, with three blocks. "Factories and projects": this factory (its `obs_label`, else "This factory") with its open runs, then its projects, each a link that narrows the current screen to it (or opens the board from a screen with no project filter) with its count of open runs. The hub's other factories follow as links to their own dashboards. A honey dot marks what has a held run or an open question. "Screens": Overview, Board, Spend, Flow, Machines, Limits, and All factories when there is a hub; the current one has a honey outline and `aria-current="page"`. "Machines", at the bottom: each machine's running sessions of `max_concurrent` as a meter, and its available memory.
- A 40px top bar: the breadcrumb (factory, then the project or "all projects", then the page's `h1`; a drill-down page lists its project and goal), "N things wait for you" in honey linking to Overview when the summary counts any, the render time, the filters and the light and dark links. The filters (project, range, machine, harness) are a `<details>` named "Filters" that shows the range and opens the same GET form as before.
- The rail's numbers come from the cached summary (`/api/obs/v1/summary`) and the hub's last answers, so a page probes no machine and waits for no peer.
- Below 900px the rail is a block above the content and the bar is not sticky. Wide tables and the board scroll inside their own box, never the whole page.
- Tables: hairline row separators, small muted heads, row hover, no zebra, no vertical rules.
- `<details>` has a drawn chevron that turns when it opens.
- Charts follow the Charts section below.
- A banner is a recommendation, so it is one calm line of text behind a honey dot. Only real trouble (on Spend: polling above half of the money) gets a full hairline border and the `--warn` colour. Never a bar down one side.
- A choice between views of one table (Spend's "Group by") is a segmented row of links, built like the theme links; the current one has `aria-current` and the `--sel` background.

### Now

Question: what needs me, and what is running?

- Built as Overview: one sentence and six figures (working, in CI, held, needs you, spent today, planner), then four tabs as links with counts: Needs you (`/`), Worth a look (`?tab=look`), Activity (`?tab=activity`: Running, Planner, Machines) and Results (`?tab=results`: today's merges, Projects). The open tab has `aria-current="true"`.
- With one row or none, Needs you also shows the first three Worth a look rows and a link to that tab.
- An empty tab or table is one sentence: what is empty and what would show there.
- Projects keeps its total row. Its explanatory footnote moves into a `<details>` block, and "(N pending)" gets a visible note, not only a `title` tooltip.

### Spend

Question: where did the money go?

- The page opens with the total for the range as one bold line of text, not a tile, and under it the cost per merged PR, today's cost and the sessions with no cost yet.
- Then "Cost per day, by role": the takeaway sentence, the legend with each role's cost, the chart, and its values behind "Values per day".
- Then "Cost by goal" (or task, model, machine): the "Group by" choice and the table. A goal or task row shows its title next to its id, for the goals and tasks of this factory's own DB. The total row is set apart by a stronger rule and weight.
- The cost of sessions that belong to no task is a quiet note under the table.

### Flow

Question: what is stuck, and which stage is slow?

- Order stays: Stuck now, Time per stage, Merged per day.
- Stuck rows lead with the task link and the time in stage.
- Time per stage separates the held and total columns with a rule. The stage meanings move directly under its heading.

### Machines

Question: is the data fresh from every machine?

- It stays a section of Now at `/#machines`; no new route.
- Columns stay: machine, source, newest event, pulled. Add an age beside each timestamp and the word "stale" (in `--warn`, next to the age) past a limit of 30 minutes (`obsStaleAfter`). A row with no time shows neither.

### The /task/T-x trace page

The real route is `/task?k=<key>`, and it does not change.

Question: what happened to this task, and what did it cost?

The page is a flow of four answers, built (`obs_trace_page.go`, the `task` template in `drill.html`):

1. **What is it, what state is it in, does it need me.** The id in mono and the title; one state sentence whose first part carries the colour and a word (held is `--warn`, failed or past a limit is `--bad`, merged is `--ok`), then the reason, clamped to three lines; "Open PR N" as the one button; project, goal with its title, machine and harness on one quiet line. Under it at most five facts as label and sentence (cost, attempts, gate, judge and CI, criteria), and one line of links down the page.
2. **Where did the time and money go.** Phases: one row each for build, gate, CI, judge and merge (and held when it happened), with the time, a 3px `<progress>` bar relative to the longest phase, the cost and a sentence. A phase the task never reached says "not reached". The bar of the phase the task is in is honey. Time between attempts is not counted.
3. **What happened.** Steps under their attempt. A new attempt starts at each dispatch or resume; attempts are `<details>`, newest first, only the latest open, and a closed one says when, how long, how many steps and how it ended. A step is one line: time, phase (shown where it changes), sentence. Equal steps in a row are one line with a count. Trouble is red. A step longer than two lines is clamped and opens in place. A prompt opens its text in an 80ch mono block that scrolls after 420px.
4. **Reference.** Sessions as one table (role, model, machine, started, took, cost, tokens as one number), then the trace id, a link to the JSON and the raw events closed under "All events (N)".

Patterns this page adds:

- **State sentence.** A page about one thing starts with its state as a sentence, not a list of fields. Colour sits on the first part only and always with the word.
- **Attempt disclosure.** A long history is cut where the work restarted; the summary line of a closed part must say how it ended.
- **Clamp with the full text in reach.** Text is clamped only when the whole text opens in place (`details.long`). A text cut on the server ends in "…".
- **What the skills changed here.** ui-ux-pro-max: clamp only with an expand path, long tokens wrap with `overflow-wrap`, a wide table scrolls in its own named box, colour never without a word. impeccable (Operate mode): the flow was written down before the code, state and step wording went through its clarify pass, and its critique rubric scored the first render 25 of 36 and the final one 31 of 36. The 44px touch target and the 16px body size were not adopted, to keep the density.
- **Jumps.** A link in the head goes to a row's anchor when the row is in the open attempt, and to the attempt when it is closed, so it works in every browser. The target row is tinted with `--sel`. Jumps scroll smoothly for those who have not asked for less motion.
- Breadcrumbs keep project, goal, task. The project, goal and session drill pages follow the same table and list rules.

## Charts

The per-day charts of Spend and Flow are one builder, `barChart` in `go/internal/hm/obs_chart.go`. Its rules, in the order they were decided (form first, colour last):

- **Form.** Days on one shared axis, so thin bars: stacked by role on Spend, one series on Flow. One y axis, never two.
- **Words first.** One sentence above the chart says what it shows: the role with the largest share and the highest day.
- **Marks.** A bar is at most 24px wide, grows from the baseline, and has 4px rounded corners at the data end only. Stacked segments are separated by a 2px gap of the page's colour, never by a stroke. No frame, no panel, no shadow.
- **Axes.** Hairline gridlines in `--line2`, a baseline in `--line`, no vertical axis line and no tick marks. The y axis has at most five labels on round numbers in one style: whole dollars in full below $10,000 (`$500`, `$1,000`), `k` on an axis that reaches it (`$20k`), cents only when the steps need them, whole numbers for counts. The left margin is sized to the widest label, so none is clipped. Dates read `26 Nov`, about one every 56px, and the newest day is always labelled.
- **Labels.** One direct label, on the highest day. The axis, the hover text and the table carry every other value. Text is `--fg` or `--muted`, never a series colour, 12px with tabular figures.
- **Legend.** Two or more series get a legend above the chart: a 10px mark beside the role's name and its cost in the range. The order is fixed (task, judge, planner), so a role keeps its colour when another has no cost. One series gets no legend: the heading names it.
- **Empty days.** The days before the first value are not drawn, though never fewer than 14 days, and a note under the chart says so. A short run keeps 44px per day instead of spreading over the full width. The table keeps every day. With no value at all there is no chart, only a sentence and a link to a wider range.
- **Hover.** There is no script, so each day is a group with an SVG `<title>` ("27 Nov 2026: $728.69 (task $623.40, judge $66.21, planner $39.08)") and a transparent hit area as wide as the day's slot and taller than the plot, which tints on hover. Hover only repeats what the table says.
- **Table.** Each chart has its values in a table behind a `<details>` block right under it.
- **Size.** The SVG is drawn at its own pixel size, at most 760px wide, so its text never scales. It does not scroll at 1100px; in a narrower window it scrolls inside its own named, focusable box.
- **Colour.** The series are a categorical set in a fixed order, chosen per theme and checked with the dataviz skill's `validate_palette.js` against the page background, all pairs: light `#b7791f`, `#2a78d6`, `#199e70` on `#f7f7f5` and dark `#c98500`, `#3987e5`, `#199e70` on `#161618`. Both pass the lightness band, the chroma floor, colour-blind separation (worst pair 9.4 light, 8.4 dark, target 8), the normal-vision floor (18.3 and 19.8, floor 15) and 3:1 against the page. Run it again before changing a series colour. Red, `--ok` and `--warn` are never series colours.

## States

### Empty

Say what is empty and why, in one muted line where the content would be. Keep today's wording and add the next step where one exists:

- Tables: "no task in this range" plus a link to a wider range.
- Charts: a message in place of an empty frame.
- Machines (the Now section and the page) and Timeline: one muted line that says what is empty and why, with the next step (built).

### Loading

Pages are rendered whole on the server, so the browser's own loading indicator is the loading state. No skeletons and no spinners. No auto-refresh is added.

### Error

- Unknown page, task or session: keep the 404, show the message in `--bad` inside the shell, and link back to Overview.
- Load failure: built. An HTML page answers 500 in the same shell with what failed (the same `obs: <err>` text as before, in `--bad`), "reload to retry" and a link to Overview. A JSON route keeps its plain-text error, and a shell that cannot render falls back to the plain-text 500.
- A render failure mid-page stays visible and is never styled to look like empty data.

## Accessibility

- Targets are WCAG AA: 4.5:1 for body text, 3:1 for large text and for control edges.
- The token colours are measured (see Colour). Chart series are at least 3:1 against the page in both themes, measured by the palette validator (see Charts).
- Colour is never the only signal: outcomes, warnings and series also carry a word or a legend label.
- A 2px `--honey-fg` `:focus-visible` outline on every link, input and button.
- A "skip to content" link, one `main`, the rail's blocks as named `nav` landmarks, headings in order, `th` with `scope`, labelled filters, and SVG charts with `role="img"` and a label.
- Scrolling table wrappers are focusable and named. Click targets are at least 24px high.
- Zoom to 200% keeps content usable.
- Reduced motion: every transition and the view transition are declared inside `@media (prefers-reduced-motion: no-preference)`.

## Constraints

- Read-only: only GET and HEAD, loopback only, no action that writes. The filter form stays a GET.
- Works without script where it does today, which is everywhere. Use links, forms and `<details>`.
- The content security policy stays: no script, no inline style, nothing from another origin. The bundled fonts load under `font-src 'self'`.
- Go `html/template` and the one embedded stylesheet. No framework, no build step, no icon library.
- No new data collection. An addition that needs a value the page does not already load is a separate decision.

## UI skills

The three skills registered in `kit/skills.json`. Only taste-skill was installed in the session that wrote this. For the other two, the guidance files were read at the registered commits; nothing was installed or run.

- **ui-ux-pro-max** (read, not run): the 12px floor, the data table behind each chart, colour never alone, focus outlines, the skip link, empty states with a next step, and 24px targets. Its 16px body size was not adopted, to keep table density.
- **taste-skill** (loaded; it says dashboards are outside its scope, so only general rules were used): the design read and dials, one accent, one radius rule, no cards at high density, the neutral light page instead of cream, and keeping navigation, URLs and brand.
- **impeccable** (read, not run): the fixed rem type scale with a small step ratio, no uppercase eyebrow headings, no side-bar banners, no hero-metric tiles, more space above headings than below, and 150ms state-only motion.

The charts and the Spend page were then redone with the dataviz skill (its procedure, mark specs and palette validator, see Charts), ui-ux-pro-max (its chart and number rules: a table behind each chart, a legend near the chart, quiet gridlines, grouped digits) and impeccable in its Operate mode (familiar controls, one vocabulary for the same control, no tile for the total).
