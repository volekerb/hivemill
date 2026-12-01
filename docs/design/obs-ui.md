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
| `--honey` | `#b7791f` | `#f0b23a` | accent marks: the waits dot, the current screen's outline, first series |
| `--honey-fg` | `#85560c` | `#f0b23a` | accent text and the focus ring |
| `--honey-bg` | `#f6ead2` | `#3a2e14` | text selection |
| `--ok` | `#256b39` | `#6cc686` | success |
| `--warn` | `#7a5000` | `#e8b64a` | held, pending |
| `--bad` | `#a8221b` | `#ff8a80` | failure |
| `--s1` | `#4d6a8a` | `#7fa6d1` | second chart series |
| `--s2` | `#7d7a6e` | `#9a9788` | third chart series |

`--s0` stays equal to `--honey`. Status colours mean state only and always come with a word. Measured contrast: every text colour (`--fg`, `--muted`, `--honey-fg`, `--ok`, `--warn`, `--bad`) is at least 4.9:1 on every background above in both themes, and `--edge` is at least 3.2:1 on the page, the bar and the rail. `obs_design_test.go` holds the 4.5:1 and 3:1 floors.

### Type scale

Families: `--sans` is `"Inter"` and `--mono` is `"JetBrains Mono"`, each followed by the system faces. No font file ships yet, so a machine without the two fonts shows its system faces. Bundling them is two font-face rules for the same family names and `font-src 'self'` in the content security policy.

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

- A 200px rail, fixed while the content scrolls, with three blocks. "Factories and projects": this factory (its `obs_label`, else "This factory") with its open runs, then its projects, each a link that narrows the current screen to it (or opens the board from a screen with no project filter) with its count of open runs. The hub's other factories follow as links to their own dashboards. A honey dot marks what has a held run or an open question. "Screens": Overview, Board, Spend, Flow, Machines, and All factories when there is a hub; the current one has a honey outline and `aria-current="page"`. "Machines", at the bottom: each machine's running sessions of `max_concurrent` as a meter, and its available memory.
- A 40px top bar: the breadcrumb (factory, then the project or "all projects", then the page's `h1`; a drill-down page lists its project and goal), "N things wait for you" in honey linking to Overview when the summary counts any, the render time, the filters and the light and dark links. The filters (project, range, machine, harness) are a `<details>` named "Filters" that shows the range and opens the same GET form as before.
- The rail's numbers come from the cached summary (`/api/obs/v1/summary`) and the hub's last answers, so a page probes no machine and waits for no peer.
- Below 900px the rail is a block above the content and the bar is not sticky. Wide tables and the board scroll inside their own box, never the whole page.
- Tables: hairline row separators, small muted heads, row hover, no zebra, no vertical rules.
- `<details>` has a drawn chevron that turns when it opens.
- Charts: server-built SVG with a legend beside it, hairline gridlines and a one-line text summary. A `<details>` block under each chart holds its values as a table.
- Banners use a full hairline border in place of the left bar.

### Now

Question: what needs me, and what is running?

- Order: Held for the owner and Open questions first, then Running, Planner, Projects, Machines.
- Add one plain text line under the title with the counts of held, questions and running, each linking to its table.
- Empty attention tables shrink to their one-line message.
- Projects keeps its total row. Its explanatory footnote moves into a `<details>` block, and "(N pending)" gets a visible note, not only a `title` tooltip.

### Spend

Question: where did the money go?

- The total for the range moves above the chart, at title size, as text rather than a tile.
- Then the "Cost per day, by role" chart, the "group by" links as one row with the active one marked, and the table.
- Unattributed and total rows stay, set apart by a stronger rule and weight.

### Flow

Question: what is stuck, and which stage is slow?

- Order stays: Stuck now, Time per stage, Merged per day.
- Stuck rows lead with the task link and the time in stage.
- Time per stage separates the held and total columns with a rule. The stage meanings move directly under its heading.

### Machines

Question: is the data fresh from every machine?

- It stays a section of Now at `/#machines`; no new route.
- Columns stay: machine, source, newest event, pulled. Add an age beside each timestamp and the word "stale" past a limit the build task sets.

### The /task/T-x trace page

The real route is `/task?k=<key>`, and it does not change.

Question: what happened to this task, and what did it cost?

- Title, then a summary line with outcome, cost, hours to merge and the PR link.
- The other `dl.kv` fields follow in a two-column list, one column below 760px.
- Timeline moves above Sessions, since it is the trace. Events read top to bottom in time order, with time, event, role, session and detail.
- Sessions keeps its columns in a scrolling wrapper with the first column kept visible.
- Breadcrumbs keep project, goal, task. The project, goal and session drill pages follow the same table and list rules.

## States

### Empty

Say what is empty and why, in one muted line where the content would be. Keep today's wording and add the next step where one exists:

- Tables: "no task in this range" plus a link to a wider range.
- Charts: a message in place of an empty frame.
- Machines and Timeline have no empty message today; add one.

### Loading

Pages are rendered whole on the server, so the browser's own loading indicator is the loading state. No skeletons and no spinners. No auto-refresh is added.

### Error

- Unknown page, task or session: keep the 404, show the message in `--bad` inside the shell, and link back to Overview.
- Load failure: today a plain-text 500. Show the same shell with what failed and "reload to retry", without leaking more detail than today.
- A render failure mid-page stays visible and is never styled to look like empty data.

## Accessibility

- Targets are WCAG AA: 4.5:1 for body text, 3:1 for large text and for control edges.
- The token colours are measured (see Colour). Chart series aim for 3:1 against their background, unmeasured.
- Colour is never the only signal: outcomes, warnings and series also carry a word or a legend label.
- A 2px `--honey-fg` `:focus-visible` outline on every link, input and button.
- A "skip to content" link, one `main`, the rail's blocks as named `nav` landmarks, headings in order, `th` with `scope`, labelled filters, and SVG charts with `role="img"` and a label.
- Scrolling table wrappers are focusable and named. Click targets are at least 24px high.
- Zoom to 200% keeps content usable.
- Reduced motion: every transition and the view transition are declared inside `@media (prefers-reduced-motion: no-preference)`.

## Constraints

- Read-only: only GET and HEAD, loopback only, no action that writes. The filter form stays a GET.
- Works without script where it does today, which is everywhere. Use links, forms and `<details>`.
- The content security policy stays: no script, no inline style, nothing from another origin. Bundled fonts will need `font-src 'self'`.
- Go `html/template` and the one embedded stylesheet. No framework, no build step, no icon library.
- No new data collection. An addition that needs a value the page does not already load is a separate decision.

## UI skills

The three skills registered in `kit/skills.json`. Only taste-skill was installed in the session that wrote this. For the other two, the guidance files were read at the registered commits; nothing was installed or run.

- **ui-ux-pro-max** (read, not run): the 12px floor, the data table behind each chart, colour never alone, focus outlines, the skip link, empty states with a next step, and 24px targets. Its 16px body size was not adopted, to keep table density.
- **taste-skill** (loaded; it says dashboards are outside its scope, so only general rules were used): the design read and dials, one accent, one radius rule, no cards at high density, the neutral light page instead of cream, and keeping navigation, URLs and brand.
- **impeccable** (read, not run): the fixed rem type scale with a small step ratio, no uppercase eyebrow headings, no side-bar banners, no hero-metric tiles, more space above headings than below, and 150ms state-only motion.
