# obs UI design, v2: the product console

The look and behaviour of `hivemill obs`, for the tasks that build its pages. v2 turns the read-only dashboard into the product console for three kinds of reader: an enterprise team, a power user with several machines, and a single-Mac user. The functional reference is a team dashboard for coding agents: a left sidebar, a state-first agent list, settings as compact label-and-control rows, policy-source badges and admin tables with filters. Every colour, size and radius here is a token, so a retune is a token edit. The look was retuned in December 2026 against reference captures of such a dashboard (dark theme only; the light theme here is derived): warm graphite neutrals, borderless-looking 16px cards, a 264px sidebar, 28px page titles, 16/24 body text, 14/20 tables, 32px controls and a 32px page stack. On 10 December 2026 the Investigate look (Direction A, `docs/design/obs-investigation.md`) became every page's look: cool neutrals, 11px cards, a 205px sidebar, 14/20 body text, a 28px gutter and content up to 1800px wide. Structure and spacing follow the reference; its fonts, names, logos and icons do not. What it has and this console lacks is in `docs/design/obs-gap-list.md`.

What is built and what is spec:

- **Built** (PR "obs: v2 design system and sidebar shell"): the tokens, the components in `go/internal/hm/assets/obs/app.css`, the grouped sidebar and top bar in `page.html`, the theme cookie (`pageTheme` in `obs_shell.go`), and the existing pages moved onto them.
- **Spec**: every page in "Pages" that does not exist yet, the write paths (answer, approve, settings forms). Other tasks build the remaining pages and write paths from this document. Refresh follows the implemented manual snapshot contract below.

The audit that led here is `docs/design/obs-ui-audit.md`.

## Principles

1. **State first.** Each page opens with what needs the reader, then what is running, then the record. A count that needs the reader is honey; trouble is red with a word; everything else is neutral.
2. **One question per page.** The page title names the area, the first block answers its question, and the rest is reference that can be scrolled past.
3. **Dense, not cramped.** Tables and lists are the main content, with 36px rows of 14px text, 16px prose and a 12px floor. Surfaces (panels, tiles) group things that belong together. They never stand in for content, and they never nest.
4. **Act where you read.** In v2 a decision the owner makes (answer a question, approve a held run, change a limit) sits next to the thing it is about. It is a form that posts, with a confirm step when it cannot be undone. A CLI command stays visible as a secondary path, not the only one.
5. **Words carry meaning, colour repeats it.** State always comes as a word, and colour, a chip or an icon only repeats it. Numbers line up (tabular figures, right-aligned).
6. **Calm motion.** Colours ease on hover and focus, a screen change cross-fades, and a panel slides in once. Nothing else moves. Every motion sits behind `prefers-reduced-motion: no-preference`.
7. **No script, ever.** The pages use links, GET forms, `<details>` and server-drawn SVG, under a strict CSP. That keeps the console fast, safe and printable, and it shapes the component list below.

## Design system

Three layers, all in `app.css`:

1. **The palette.** Hex values, set per theme. `obs_design_test.go` measures them.
2. **Semantic aliases.** These are what components use: `--surface`, `--accent` and the rest.
3. **Scales.** Type, space, radius, size and motion.

A component never names a hex value. A retune edits layer 1, and edits layer 2 only when a role should move to another palette entry.

### Colour

The theme follows `prefers-color-scheme`. A reader can pick Light or Dark, which is saved in the `obs_theme` cookie for a year, or Auto, which clears the cookie. `?theme=light|dark|auto` sets the choice and links carry it, so a shared URL keeps its theme.

Palette (both themes use the same names):

| Token | Light | Dark | Role |
|---|---|---|---|
| `--bg` | `#f6f7f8` | `#18191c` | the page (elevation 0) |
| `--panel` | `#ffffff` | `#202125` | surfaces: panels, tiles, inputs (elevation 1) |
| `--head` | `#eeeff1` | `#303137` | the second surface: buttons, row hover, segmented-control track, form footer |
| `--rail` | `#f6f7f8` | `#18191c` | the sidebar (the same tone as the page; a hairline divides them) |
| `--col` | `#eeeff1` | `#1c1d20` | a board lane |
| `--card` | `#ffffff` | `#26272b` | a board card |
| `--sel` | `#e5ebf4` | `#34383f` | the selected item: current nav entry, target row, hover in the nav and on buttons. A faint cool tint of its own, so a selected entry is never the `--head` grey of a button or a header band (a test holds that they differ); `--muted` on it stays above 4.5:1 |
| `--lift` | `#ffffff` | `#36373d` | the raised option of a segmented control |
| `--fg` | `#25262a` | `#e9eaed` | text; also the primary button's fill |
| `--muted` | `#656972` | `#a8abb4` | secondary text, labels, table heads (the text colour at about 65%, made opaque) |
| `--line` | `#dfe1e6` | `#3a3c43` | borders of surfaces, the rule under table heads |
| `--line2` | `#e9eaed` | `#313238` | dividers between rows |
| `--edge` | `#7d818a` | `#80838c` | control edges (3:1 on the page, the surfaces and the selection) |
| `--honey` | `#b7791f` | `#f0b23a` | what waits for you: the waits dot, the banner dot, the open board card's outline |
| `--honey-fg` | `#85560c` | `#f0b23a` | text that waits for you (ages, counts, the held lane) and the focus ring |
| `--honey-bg` | `#f6ead2` | `#3a2e14` | honey tint: the "waits for you" pill, a user turn, selection |
| `--blue` | `#0a6ad8` | `#1084fe` | what is on: the current tab's rule, a focused field's edge, a value set here (a mark, 3:1) |
| `--blue-fg` | `#0b5cbd` | `#6db3ff` | links and disclosures (text, 4.5:1) |
| `--ok` / `--ok-bg` | `#256b39` / `#e4f2e7` | `#6cc686` / `#1a2a1e` | success word and its tint |
| `--warn` / `--warn-bg` | `#7a5000` / `#f8ecd2` | `#e8b64a` / `#302814` | held, pending, near a limit |
| `--bad` / `--bad-bg` | `#a8221b` / `#fbe5e2` | `#ff8a80` / `#3b1e1c` | failure, down, past a limit, a destructive action |
| `--stage-build` `--stage-gate` `--stage-judge` | `#e4f3fc` `#e2f5ef` `#f1e8fb` | `#243c4d` `#233f38` `#3a2e47` | the stage tints of a run's timeline (build, CI gate, judge) |
| `--s0` `--s1` `--s2` | `#b7791f` `#2a78d6` `#199e70` | `#c98500` `#3987e5` `#199e70` | chart series (see Charts) |

Semantic aliases: `--surface` (panel), `--surface-2` (head), `--sunken` (bg), `--nav-bg` (rail), `--selected` (sel), `--raised` (lift), `--text`, `--text-2`, `--border` (line), `--divider` (line2), `--control` (edge), `--accent`, `--accent-text`, `--accent-bg` (the honey set), `--on-accent`, `--focus`, `--link` (blue-fg), `--on` (blue), `--primary` (fg) and `--on-primary` (bg).

Three colours carry meaning. Honey is what waits for the reader (and the focus ring, which a test pins). Blue is what is on or can be followed: links, the current tab, a focused field, a value set here. Red is trouble only. Everything else, the current nav entry included, is neutral; the primary button is the text colour as a fill, not a hue. The state tints exist for chips, flashes and the trouble banner, so a state can be a filled shape and not only coloured text.

Measured: every text colour (`--fg`, `--muted`, `--honey-fg`, `--blue-fg`, `--ok`, `--warn`, `--bad`) is at least 4.5:1 on every background (`--bg`, `--panel`, `--head`, `--rail`, `--col`, `--card`, `--sel`, `--lift` and the four tints) in both themes, `--edge` is at least 3:1 on the page, and `--blue` is at least 3:1 on the page, the surfaces and the selection. `TestObsShellContrastAA` holds this. Add any new background to its list.

### Type

Inter for text, JetBrains Mono for what is read character by character (ids, times, code). Both are bundled as Latin subsets and cached for a year (see "Fonts" in the constraints). The scale is fixed rem, with a ratio of about 1.15 (Operate mode: no fluid type).

| Token | Size | Use |
|---|---|---|
| `--t-xs` | 12px | labels, table heads, badges, sidebar group names, chart text |
| `--t-s` | 13px | secondary text, help under a label, notes, the breadcrumb |
| `--t-m` | 14px | body text and prose (20px line), tables, controls and buttons, the sidebar, the lead sentence, panel and card heads |
| `--t-l` | 16px | names that stand out (the brand, a machine, a factory card) |
| `--t-h2` | 17px | section titles (`h2`) |
| `--t-xl` | 20px | a task's title |
| `--t-2xl` | 24px | the value in a stat tile |
| `--t-h1` | 28px | the page title (`h1`, 1.2 line height) |
| `--mono-s` | 12.5px | mono text |

Shared components first drawn for Investigate: `.card` (a padded surface, 24px or 16px on a phone, with a 14px/600 `h3` head, or an `h2` as the card's first child drawn the same way, so a template can raise the heading level without a visual change; `.investigation-panel` is its alias, and a later `h2` in a card stays a 16px title; stacked cards keep 16px between them without the `.task` class, by a zero-specificity rule so `.task`'s 24px still wins, and cards in a grid take the grid gap; a `.card-head` row holds an `h2` drawn as that head, an optional muted `.n` count and an optional link on the right, and inside a card a `.scroll` region reaches 8px into the padding), `.facts-grid` (a two-column `dl` of facts between dividers), `.evidence-pre` (recorded text on the sunken fill, 12px) and `.value-lg` (one large number, 26px). A `.panel > .ph` head is 14px/600 to match a card head; bare section titles stay `h2` at 17px.

Weights: 400 for text, 500 for labels and controls, 600 for names, titles and values. Nothing renders below 12px. Tracking tightens slightly with size (−0.006em on body text, −0.015em on titles, −0.02em on stat values). Prose stops at 72ch. Numbers that line up use `font-variant-numeric: tabular-nums` and align right. No uppercase eyebrows.

### Space, size and density

- Space: 4, 8, 12, 16, 24, 32, 48px (`--sp1` to `--sp7`). Use 4 or 8 inside a group, 12 or 16 between items, and 32 above a section (`--sec`), with less below it. The page gutter `--gut` is 28px, 24px below 1200px and 16px below 900px. It is set only in the base `:root` blocks, never under a page class, so the width steps always win (a test holds this).
- Sizes: `--bar` is the 64px top bar, `--nav-w` the 205px sidebar (a long project or factory name wraps inside its entry rather than scrolling the sidebar sideways; 232px is the fallback if names wrap badly), `--row` a 36px table row (8px above and below a 20px line), `--ctl` and `--ctl-s` a 32px control (buttons, inputs, selects). A touch target is never under 24px, and on a phone, nav entries and buttons are 36 to 44px.
- Content is capped at 1800px wide, except the board. Prose still stops at its `ch` measure.
- Phone (600px and below): the top bar is one compact block (a 20px title, no render time), the settings sub-nav scrolls on one line, and page introductions step down to 13px, so the first card starts in the first screen.
- Width: at 390px (and 320px) no page scrolls sideways, whatever the data. Data text in `main` (a project name, a path, a URL) breaks anywhere inside its box; a table keeps its words and scrolls in its `.scroll` region (every template table has one); a bare `pre` scrolls in its own box. Rows of actions and heads wrap (`.phead .acts`, `.tpanel .pbar`, `.hconfirm .acts`, `.rows .foot`, `.panel > .ph`, `.frow .ctl`, `.fbar form`, `.iact`), a `.btn` is never wider than its row and wraps its label, and a value column in a meter grid may shrink below its content (`minmax(0,max-content)`). Short constant labels (chips, nav entries, tabs) stay on one line. `TestObsPhoneWidthRules` holds the rules.

### Radius and elevation

- Radius: `--r1` 4px (badges, the focus ring), `--r2` 8px (buttons, board cards, nav entries), `--r-in` 10px (inputs, selects, a wrapping segmented control), `--r3` 11px (panels, cards, tiles, lanes, popovers), `--pill` (chips, counts, meters, a one-line segmented control).
- Elevation, without shadows (the stylesheet has no `box-shadow`, and a test holds that):
  - Level 0 is the page (`--sunken`).
  - Level 1 is a surface (`--surface` with a `--border` hairline).
  - Level 2 is an overlay, the filters popover (`--surface` with a `--control` border).
  - Selection is `--selected`. Hover inside a surface is `--surface-2`.

### Motion

One curve, `cubic-bezier(.2,.8,.2,1)`:

- 100ms (`--d1`) for colour on hover and focus.
- 160ms (`--d2`) for a screen change. This is a cross-document view transition: the content fades out in 120ms and rises 6px in 160ms, while the sidebar and the bar stay still.
- 220ms (`--d3`) for the board's task panel.

Only colour, opacity and transform move. There is one `transition:` rule in the file, and the test holds it.

### Icons

One authored set of 16px line icons, with a 1.5px stroke, round caps and `currentColor`. They live in an inline `<svg class="sprite">` at the top of `page.html` and are used with `<use href="#i-…">`. They are never a font, a CSS `url()`, an emoji or a Unicode glyph. A nav icon is a sibling drawn after its link, so the link's own text stays bare (screen readers and the tests read it). An icon is decoration (`aria-hidden`): the word next to it carries the meaning. Add a symbol in the same grid to add a page. Today the set is logo, home, board, spend, flow, machines, factories and limits. The logo's inner stroke is the one raw colour in markup (`#1c1c1a`, the on-accent ink), because a `<use>` copy cannot take a class from the page.

### Theme and refresh

- The theme switch is a segmented control: Auto, Light, Dark. The current choice is marked by `data-current` on the group and by its `aria-label` ("Theme: dark").
- Pages are manual snapshots. Show "As of" using the oldest included snapshot/read time, with an explicit "Reload to update" link. Reload preserves reading context and may rebuild the summary and requested Board at most once every two seconds; immediate repeats keep the published snapshot and its timestamp. Keep normal cache TTLs and show the compact two-second minimum beside Reload. Transcript pricing and peer refresh stay asynchronous, with their own pending, age and failure states.
- No page automatically reloads. Forms, confirmations, settings errors and task/goal/transcript reading stay stable while time passes; only the reader explicitly follows Reload. There is no automatic-refresh timer or Pause control.

## Components

Each one has a class contract in `app.css`. A page combines these and adds nothing that looks new without adding it here first.

### Sidebar navigation (`aside.side`)

The sidebar holds, from the top:

1. **The brand row**: the logo, `hivemill`, and the factory label.
2. **Scope** (`details.scope-choice`): an initially closed native disclosure names the current factory and, on filtered pages, the project. Its tree lists this factory, its projects and the hub's other factories; a honey dot means something waits. Scope remains above the primary navigation on phones.
3. **Primary navigation** (`nav.screens`, label "Primary"): exactly Home, Work, Insights and Settings on a factory. Home opens the attention queue. Work opens Tasks; Insights opens Flow; Settings opens the guarded Limits editor.
4. **Machine status** (`details.machine-status`): an initially closed disclosure contains sessions against the cap, then each machine's available readings.

Work and Insights have contextual tabs immediately below the page header:

| Primary destination | Contextual pages |
|---|---|
| Home | Attention queue, agents and recent outcomes |
| Work | Tasks, Board, Goals, Machines |
| Insights | Flow, Quality, Spend & tokens, Changelog |
| Settings | Categories in the existing native chooser, with search and account details |

Only built routes appear. On All factories, primary navigation contains Home only, followed by "Choose a factory for Work, Insights and Settings." The fleet overview does not create cross-factory editors or share sign-in.

A selected primary group has `aria-current="true"`; its selected contextual page has `aria-current="page"`. Home and Settings carry page-current in primary navigation. A project detail belongs to Work without claiming a contextual page; errors have no current destination. Selection uses the existing neutral fill and weight, and hover uses `--selected`.

Scope changes preserve the applicable page, date range and theme. A peer keeps a project only when its last summary names that project. Unknown peers clear the project; all peer changes clear machine/harness filters, task/session/goal identifiers and pagination. Task and session details land on Tasks; goal details land on Goals. Spend grouping and other transferable view choices remain intact. Clearing the local project retains the applicable page and view. Returning from the fleet to its local factory keeps a project only when the cached summary names it. All factories carries project/range as return context without applying them to its aggregate figures.

Settings categories, global and registered-skills searches, search-result links and model-role editor links retain project/range/theme for the return to Work or Insights. Supported edits carry that reading context in their action URL through validation, confirmation, cancel and successful redirects; only the navigation allowlist is copied, while server-selected destinations, result flags and anchors remain authoritative. A visible sentence explains that settings apply to the factory; a project in the URL never changes a setting's ownership or write scope.

Below 900px, the brand, scope disclosure and four primary destinations precede the page. Contextual tabs wrap within the available width. Machine status remains after the content. The same native controls and landmarks serve desktop and phone, without duplicated navigation or script.

### Top bar and page header

The top bar (`header.top`) is 64px and sticky. From the left, it holds:

- The breadcrumb (`div.crumb`): the factory, then the project or "all projects", then the trail, at 13px.
- The page's `h1` at 20px.
- One "N things wait for you" link (`.you`, honey tint) on secondary factory pages, qualified as "in all projects" when the page is project-filtered. It never repeats a factory/fleet comparison. Home and All factories show attention in their content once.
- The data timestamp appears once beside the reload action below the header.
- The filters popover (`details.filters`).
- The theme switch.

The page header (`.phead`) sits under the top bar: a one-line description of the page in `--text-2` and the page's own actions on the right (`.acts`, at most one primary). A page with nothing to say leaves it out.

### Panel (`section.panel`)

A level-1 surface that holds one section. Its head (`.ph`) holds the section's `h2` at 16px/600, an optional count (`.n`) and, on the right, one link ("All goals") or one control (a segmented control). The body (`.pb`) has 12/16px padding. A table can sit directly in a panel: its first and last columns get the panel's padding, and its last row loses its divider.

Do not put a panel inside a panel or inside a tile. Do not put a panel around a single sentence.

### Stat tile (`.stats > .stat`; on Overview, `dl.nums`)

- **Anatomy:** a label (`.k`, 12px/500 muted), one value (`.v`, 24px/600 tabular), an optional sub-line (`.sub`: a delta with its period, "+0.03 vs last 14 days", or a word such as "off" or "of 2 sessions") and an optional sparkline.
- **Layout:** tiles sit in a grid of at least 148 to 168px per tile and wrap.
- **States:** the value is honey (`.stat.you`) when it waits for the reader and red (`.stat.bad`) when it is trouble.
- **Rules:**
  - At most six tiles in a row.
  - A tile shows a number the page explains elsewhere: each tile is a link to its table or carries its definition in the page's notes.
  - A tile never holds prose.

### Meter and gauge

- **Meter** (`.meter` with `<meter>`). It shows a value against a limit: 5-hour and weekly usage, sessions of the cap, disk.
  - **Anatomy:** a label, the bar (8px, a round track) and the value with its unit and a word ("38% · OK", "92% · near the stop").
  - **Colour:** it comes from `low`, `high` and `optimum`, so the state is native. Green is optimum, amber is sub-optimum and red is even less good.
  - **Threshold marks:** a limit tick is drawn by the server as an SVG line over the bar, because the CSP forbids inline positions.
- **Gauge** (`svg.gauge`). A server-drawn half arc for one headline ratio, for example the first-try merge rate on Quality. It has a track, the value arc, and the number in the middle as SVG text. `.is-warn` and `.is-bad` change the arc's colour. Use one per page at most, and put a meter in its place in a list.
- **Progress** (`<progress>`, 4px). A ratio inside a table cell (phase time, disk), with no state colour.

### Sparkline (`svg.spark`)

A server-drawn polyline, 24px high and at most 160px wide, inside a stat tile or a table cell beside its number. It has the `--s0` stroke, an optional `.area` fill in `--accent-bg` and an optional end dot. It has no axes and no labels. It only repeats a trend whose numbers are in a table on the same page or the next one. It has `role="img"` and an `aria-label` that states the trend in words ("Cost per day, last 14 days, rising").

### Table with sort and filter links

- **Rows:** 36px (`--row`, 14/20 text) with hairline dividers, 12/16 muted heads. 36px is a chosen density for an operator console, not parity: the reference's populated tables measure about 49px. If a calmer table is wanted, add a 44 to 48px comfortable variant for admin lists rather than loosening every operational table and row hover in `--surface-2`. There is no zebra striping and no vertical rule, except `colgroup.rule` to separate totals.
- **Numbers:** right-aligned and tabular. The total row (`tr.total`) has a stronger rule and weight 600.
- **Sort:** a sortable head is a link that sets `?sort=<col>&dir=asc|desc`. The `th` carries `aria-sort`, and a drawn chevron shows the direction. Clicking the sorted column flips it.
- **Filters:** a filter bar (`.fbar`) above the table.
  - Its chips are links that set one query value each: All · Waiting on you · Working · Failed. The current chip has `aria-current` and is drawn inverted.
  - Free filters go in a small GET form on the right (a text field and selects) with an Apply button.
  - Every filter and sort lives in the URL, so a view can be shared and the back button works.
- **Long tables:** paged with "Show 50 more" links (`?limit=`). Never an endless page.
- **Wide tables:** they scroll inside their own focusable box (`div.scroll[tabindex=0][role=region][aria-label]`), never the page.

### Chip (`.chip`)

A 22px pill for a state or a category: `.ok`, `.warn`, `.bad`, `.you` (honey) and neutral. It may lead with a 6px dot. A chip always holds a word ("Held", "Failed", "On"). It is never a colour on its own, and it never wraps.

### Policy-source badge (`.src`)

A 20px outlined badge next to a setting's control that says where the value comes from:

- `default`, the built-in value (neutral outline).
- `factory`, set for this factory (`.src.set`, blue outline).
- `project: <name>`, set for one project (`.set`).
- `env`, set by an environment variable (neutral).
- `locked`, set by an organisation policy (`.src.locked`, filled). The control beside it is then disabled, and the badge's title says who set it.

A badge never replaces the value. A changed value also gets a "Reset to default" quiet button.

### Button

One shape, 32px high, 14px text, 14px side padding, radius 8px and weight 500:

- `.btn` (secondary) on `--surface-2`, with a control edge.
- `.btn.primary` (the text colour as a fill, page-coloured text). At most one per view, for the action the page exists for: Answer, Approve, Save.
- `.btn.danger` (red text and edge, red tint on hover): Cancel run, Revoke key.
- `.btn.quiet`, a button the size of a link, for secondary actions in rows.

A button names its action with a verb and an object ("Approve merge", not "OK"). A link that navigates is an `<a>`, an action that changes state is a `<button>` in a POST form. Disabled is `aria-disabled` with a reason next to it.

### Confirm step (`details.confirm`)

An action that cannot be undone (cancel a run, revoke a key, delete a project) is a `<details class="confirm">`:

1. The summary names the action in red ("Cancel run…").
2. Opening it shows one sentence on what will happen and the real POST button ("Cancel T-204"), on a red tint.

There is no modal and no script. An action that can be undone has no confirm step: it goes straight through and the flash offers Undo.

### Flash message (`.flash`)

The result of the last action, rendered once by the page the POST redirects to (post/redirect/get). A one-shot cookie carries it, never a query value someone could forge in a link.

- It sits under the page header and stays until the next page. It is not a toast and it never fades on a timer.
- `.flash.ok` is "Answer sent to the planner" and `.flash.bad` is "Could not save: the limit must be a number".
- It carries `role="status"` (ok) or `role="alert"` (bad).
- An error about a field also shows under that field (`.frow .err`).

### Form row (`.rows > .frow`)

A settings group is one surface (`.rows`) of rows. Each row has:

- On the left, the label (`<label for>`, 16px at 400) and one line of help (`.help`, 13px muted). A row is at least 58px.
- On the right (`.ctl`), the control, its unit and its source badge.
- A validation error under the row.

The group ends in a footer (`.foot`) with Save (primary) and Discard. Controls are native: `select`, `input[type=number|text]`, a checkbox styled as a switch through `appearance`. Below 900px the label stacks over the control. One form per group, so Save is never ambiguous.

### Empty state

- **In a table or list** (`.empty`): one muted line where the content would be. It says what is empty and what would appear there, with a link to the next step ("No task in this range. Show the last 90 days").
- **For a page or panel with nothing yet** (`.empty-box`): a dashed box with a bold title, one sentence and one action ("No machines yet. Add this Mac with `hivemill machine add`" plus a Copy command button once copy exists). On a single Mac the Machines page never shows an empty box: it shows the "This Mac" card.
- **Rules:** never a bare "nothing here". Never the same empty sentence repeated across six lanes: fold the empty lanes and say once "4 lanes are empty".

### Banner

A recommendation is one line behind a honey dot (`.banner`). Real trouble (`.banner.is-trouble`) is a full hairline box in `--warn` on `--warn-bg`. Never a bar down one side.

### Tabs and segmented control

- **Tabs** (`nav.tabs`) switch between views of one page, as links with `aria-current`. Each tab carries a count pill: honey when it waits for you, red when it is trouble.
- **Segmented control** (`.seg`, `.theme`) chooses among two to five options of one setting (group by, range, theme). The track is a pill on `--surface-2`. The current option is raised onto `--raised`, set at weight 600 and edged in `--on` (blue): the fill alone is only about 1.2:1 against the track, the blue edge is at least 3:1 on both (a test holds it). A control that wraps to two lines becomes a 10px-rounded box; on a phone the settings sub-nav is one scrolling line.

## Pages

Each page states its question, its route, its layout and the data it shows.

- **Data labels.**
  - *summary*: the cached `/api/obs/v1/summary`.
  - *events*: the event logs (this machine's and the pulled ones).
  - *DB*: the factory DB, read through the store API.
  - *config*: `hivemill config`.
  - *new*: data the console does not read yet. Each *new* item is a separate decision before it is built.
- **Rules for every page.**
  - The page title is the sidebar entry's name.
  - The live pages refresh as in "Theme and refresh".
  - Scope (factory and project) comes from the sidebar's tree and stays in the URL.

### Work

#### Home (agents), `/`

Question: what needs me, and what are my agents doing?

1. **Needs you** is the first panel and the one attention queue. It owns the attention count. Each row keeps the task id/title, age, project, exact task evidence and available action together. Long ordinary questions show a bounded verbatim excerpt and the complete original text under **Full question**. Release, T3 and held-approval context stays fully visible; it is never summarized into a preview. Signed-in answer, approval and keep-holding forms preserve the existing CSRF, same-origin, head/round binding and confirmation rules. Signed-out pages remain read-only and explain sign-in.
2. **Home sections** follows the queue, before any repeated status. Its URL-backed Worth a look, Activity and Results tabs link to the tab region, preserving scope and filters.
3. **Worth a look** has a compact Current work summary: Working, In CI and To merge for the selected project, plus boss/planner state labelled as factory-wide when scoped. One Usage block shows the plan readings and scoped spend. It does not repeat the inbox's held/attention counts or shipping history.
4. **Activity** retains the detailed agent sessions, running-task, planner and machine tables. **Results** retains scoped shipping figures and the project results table. Accounting definitions are unchanged; these views are reached from the same contextual tabs.
5. Empty: "Nothing needs you. A question or a held run shows here." Missing summaries and readings retain their explicit unavailable states and recovery guidance.

Data: *summary*, *events* and *DB*. No new telemetry or write capability is added. Acceptance: at desktop and 390px, the first ordinary question and its primary action are reachable before repeated metrics; each count has one primary display; complete question context stays one native disclosure away.

#### Board, `/board`

Question: where is every open task? Six lanes (Queued, Working, In CI, To merge, Held for you, Done today).

- Cards are folded by the reason they wait, and a card opens its task as a panel beside the lanes (`?t=`); built.
- v2 changes: empty lanes fold into one narrow column that says "4 lanes are empty", the held lane carries the Approve button on each card, and the project filter chips sit above the lanes.
- Data: *summary* and *events*.

#### Tasks, `/tasks`

Question: find any task and see its state.

- A sortable, filterable table:
  - **Columns:** id, title, state chip, project, goal, agent (role and machine), attempts, time in state, cost, updated.
  - **Filter chips:** All · Open · Waiting on you · Failed · Merged.
  - **Form filters:** project, goal, machine, harness, a text search on id and title.
  - **Sort:** any column. The default is "updated, newest first", across states before pagination, with never-started tasks last. Other columns retain state groups.
- Pages of 50.
- A started row explicitly links to **Prompts & actions** on its task page; a task without a recorded run says **Not started**. Home working, held and question rows also link to recorded history. Task and session pages keep Tasks selected in the sidebar.
- Data: *events* and *DB* (titles).

#### Task, `/task?k=`

The trace page (built; see "The task trace page" below). v2 adds Approve, Answer and Cancel run (with a confirm step) to the head when the task is held or open.

#### Goals, `/goals` and `/goal?g=`

- **Index.** A tree, the old UI's goal tree:
  - Each goal is a row with its id, title, priority chip and harness chip, a progress meter of tasks done out of total, criteria met out of total, "needs you N" in honey, and last activity.
  - Its sub-goals or teams are rows under a disclosure, each with its lead, its state chip ("Running", "not running") and its counts.
  - Goals that need the reader sort first.
- **Detail.**
  - The head: the goal's title and state sentence, its criteria as a checklist (met in `--ok` with a word), and its tasks as the Tasks table pre-filtered to the goal.
  - Then cost by task as a small table.
- Data: *DB* (goals, criteria) and *events*.

### Insights

#### Spend & tokens, `/spend`

Question: where did the money and the tokens go, and how close are the limits?

1. **Limits now**: two meters, 5-hour usage and weekly usage, each with its stop threshold as a tick, the reset time and the age of the reading. A missing reading uses a neutral dashed track without a meter or threshold tick; it names the missing state and links to Limits with refresh guidance. An observed 0% remains a real meter reading. Data: *summary* (usage readings).
2. **Totals**: stat tiles for cost in range with a sparkline, tokens in range, cost per merged PR, cache read share, and requests.
3. **Cost per day, by role**: the built chart (see Charts).
4. **Breakdown**: a segmented control (By goal · task · agent · model · machine) over one table. Its columns are tokens, share, in/out, cache read and write, requests, cost, and a total row (built for goal, task, model and machine; agent is *new*).
5. **Waste**: a panel with the polling estimate (built), plus sessions that ended with no merged work and the cost of failed attempts, each with its share of the total and a link to the rows. A share above the banner threshold gets the trouble banner.

#### Flow, `/flow`

Question: what is stuck, and which stage is slow? Order (built): Stuck now, Time per stage, Merged per day.

v2 adds:

- A stage summary above the per-task table: median and 90th percentile per stage, as a small table with a sparkline per stage.
- The per-task table becomes the Tasks table component: sortable by any stage, filterable by outcome, in pages of 50. It is no longer one table of every task in the range.

#### Quality, `/quality`

Question: what delivery and rework activity was recorded?

- Four stat tiles show the share merged without a judge rejection (a neutral gauge without quality thresholds), gate + judge activity per merge, median dispatch-to-merge time, and red CI rounds per merged PR. Each states its sample and definition. Changes against the previous period are neutral and carry that period's sample size; no previous merges means comparison unavailable.
- Gate + judge activity per merge divides events in the selected range by merges in that range. Events can come from unmerged work, so it is explicitly an activity ratio, not a rejection rate for the merged cohort. Judge and CI shares describe merged PRs only. None of these measures asserts product quality.
- "Bouncing now" lists open runs sent back at least twice by the same source.
- Rejections by source (gate, CI, judge and review) and per week show event activity. The project table states merged-cohort and activity-ratio definitions next to its columns.
- Data: *events*.

#### Changelog, `/changelog`

Question: what shipped? Merged PRs grouped by day, newest first. Each row has the PR number and title, the goal, the task and the cost. A filter by project and goal. Data: *events* and *DB*.

### System

#### Machines, `/machines`

Question: is every machine healthy and fresh?

- One card per machine, each a panel with:
  - The name and a state chip (Online, Down, Stale).
  - Meters for sessions of its slots, memory free, disk and load.
  - What runs there, as task links.
  - Last seen with its age.
  - The machine's environment (OS, harnesses) under a disclosure.
- **A single Mac** shows one card named "This Mac", with no hub language and no "add a machine" nag. A quiet line under the card says how to add one.
- Data: *summary* and *events*. The environment is *new*.

#### All factories, `/all`

Question: across factories, what needs me? Built: the Needs you table, then the factories table. v2 turns the factories table into a table with sort and filter links, and gives each factory row a state chip and a cost sparkline.

### Settings

Built so far (docs/adr/0010-obs-console-writes.md): `/settings/limits`, `/settings/projects`, `/settings/agents`, `/settings/review` and `/settings/audit`, linked in the sidebar's Settings group as Limits, Projects, Agents, Review bot and Audit. On Agents and Review bot, a model or effort key, turning `t3_auto_merge` off and starting the boss or planner go through a confirm page (ADR 0010 amendment). A POST there needs a session from `hivemill console login`, the session's form token and a same-origin request, and is logged as `console.change`. Without a session each page is read-only and says how to sign in; the audit needs a session. Money caps, the usage halt, every model and effort key and the owner keys show a `locked` "owner" badge and are changed in the boss chat; a secret-like key shows only "set" or "not set". `POST /settings/theme` sets the same `obs_theme` cookie as `?theme=`. Also built: `/settings/machines` (session cap and memory floors, a label per machine, placement through a confirm step, the `hivemill machine add` checklist), `/settings/skills` (kit/skills.json against the installed pin, the plugins, install commands as text) and `/settings/mcp` (read-only, names only). Machines describes its supported capacity and placement controls; environment variables are not recorded or editable. Connectors / MCP leads with effective session state, and inactive server declarations sit under an Advanced disclosure; enabling them requires a reviewed role-settings and launch-flags change. `/settings/search` (a GET form on every settings page but Models) finds a setting by key, name or description on any settings page and links to its row or section, never showing a value.


Every settings page has the same layout:

- The settings sub-nav (General & limits, Projects, Machines, Agents, Review bot, Guardrails, Connectors / MCP, Skills & plugins, API keys & secrets, Integrations, Notifications, Audit) as the second level of the sidebar.
- A page header with one line of purpose.
- Then one or more form-row groups, each with its own Save.
- Every row carries a policy-source badge.
- A change posts, redirects back with a flash, and writes an audit entry.
- Until the write paths exist, a page renders the same rows read-only, with the `hivemill config` command as the row's help. That is today's Limits page.

| Page | Rows (examples) | Data |
|---|---|---|
| General & limits | factory label, money caps (per task, per project per day, weekly), usage stops (5-hour, weekly), capacity (sessions, waiting runs, CI jobs), patience timers, housekeeping | *config* (built read-only as `/limits`) |
| Projects | a table of projects (name, repo, default branch, open runs, cost 7d, state); a project page with its overrides of the factory limits, each badged `project` | *DB*, *config* |
| Machines | factory session cap and memory floors; per-machine label, mode, readings and placement (confirm); terminal checklist to add a machine; environment variables are not recorded or editable | *config*, *summary* |
| Agents | the roles (boss, planner, worker, judge): model, harness, effort, concurrency, prompt files, each with its source badge | *config* |
| Review bot | on/off, which PRs, the rubric file, the auto-merge tier | *config* |
| Guardrails | the guard rules (blocked commands, paths, privilege words) as a table with on/off, the scrub terms file, the redaction status | *config* |
| Connectors / MCP | effective session configuration and role connector settings; declared, inactive servers under Advanced; read-only, with sensitive values omitted | *config*, project files |
| Skills & plugins | installed skills (name, version, source, pinned commit), Update and Remove | *config* (`kit/skills.json`) |
| API keys & secrets | names, scope, created, last used, and a masked value. Create shows the value once in a flash; Revoke has a confirm step. Values are never rendered after creation. | *new* |
| Integrations | GitHub, chat and issue tracker connections, with a state chip and Connect/Disconnect | *new* |
| Notifications | what notifies whom: needs-you, failures, budget near, digest. Each has a channel select. | *new* |
| Audit | a table of every change (when, who, what, old → new, source), with filters by area and person. Read-only, paged. | *new* |

### Admin

Later: organisation, members and roles, policy locks (what makes a `locked` badge), billing. It reuses the table, form-row and badge components unchanged.

### The task trace page

Built (`obs_trace_page.go`, the `task` template in `drill.html`); kept from v1. The route is `/task?k=<key>`. Question: what happened to this task, and what did it cost? The page answers four things in order:

1. **What it is, its state, and whether it needs me.**
   - The id in mono and the title.
   - One state sentence whose first part carries the colour and a word: held is `--warn`, failed or past a limit is `--bad`, merged is `--ok`.
   - "Open PR N" as the one button.
   - Project, goal, machine and harness on one quiet line.
   - At most five facts, then one line of links down the page.
2. **Where the time and money went.** One row per phase, each with the time, a 4px bar relative to the longest phase, the cost and a sentence. The bar of the current phase is honey. A phase the task never reached says "not reached".
3. **What happened.**
   - Steps under their attempt. Attempts are `<details>`, newest first, with only the latest open. A closed attempt says when, how long, how many steps and how it ended.
   - Equal steps in a row become one line with a count. Trouble is red.
   - Long steps and prompts open in place.
4. **Reference.** The sessions table, the trace id, a link to the JSON, and the raw events behind "All events (N)".

Patterns it adds:

- **State sentence.** It opens the page.
- **Attempt disclosure.** History is cut where the work restarted.
- **Clamp with the full text in reach.** Text is clamped only when the whole of it opens in place.
- **Jumps to anchors.** They work whether the target is in an open or a closed attempt.

## Charts

The per-day charts of Spend and Flow use one builder, `barChart` in `go/internal/hm/obs_chart.go`. Its rules, in the order they were decided (form first, colour last), are kept from v1:

- **Form.** Days on one shared axis, so thin bars: stacked by role on Spend, one series on Flow. One y axis, never two.
- **Words first.** One sentence above the chart says what it shows: the role with the largest share and the highest day.
- **Marks.** A bar is at most 24px wide, grows from the baseline, and has 4px rounded corners at the data end only. Stacked segments are separated by a 2px gap of the page's colour. No frame, no panel, no shadow.
- **Axes.**
  - Hairline gridlines in `--line2`, a baseline in `--line`, no vertical axis line and no ticks.
  - The y axis has at most five labels on round numbers: whole dollars below $10,000 and `k` above, cents only when the steps need them.
  - The left margin is sized to the widest label.
  - Dates read `26 Nov`, about one every 56px, and the newest day is always labelled.
- **Labels.** One direct label, on the highest day. Text is `--fg` or `--muted`, 12px with tabular figures.
- **Legend.** Two or more series get a legend above the chart, with each role's cost. The order is fixed (task, judge, planner).
- **Empty days.** The days before the first value are not drawn, though never fewer than 14 days, and a note says so. With no value at all there is no chart, only a sentence and a link to a wider range.
- **Hover.** Each day has an SVG `<title>` and a transparent hit area that tints on hover. Hover only repeats what the table says.
- **Table.** Each chart has its values in a table behind a `<details>` right under it.
- **Size.** The SVG is drawn at its own pixel size, at most 760px wide. In a narrower window it scrolls inside its own named, focusable box.
- **Colour.** The series are a categorical set in a fixed order, checked with the dataviz skill's `validate_palette.js` in both themes:
  - Light: `#b7791f`, `#2a78d6`, `#199e70` on `#f7f7f5`.
  - Dark: `#c98500`, `#3987e5`, `#199e70` on `#161618`.

  Both pass colour-blind separation (worst pair 9.4 light, 8.4 dark) and 3:1 against the page. Run the validator again before changing a series colour. `--ok`, `--warn` and `--bad` are never series colours.
- **New charts.** Sparklines, meters, gauges and the Quality weekly bars use the same series tokens, text sizes and rules.

## States

- **Empty**: see the empty state component. Every table, list, chart and page has its own sentence and next step.
- **Loading**: pages render whole on the server, so the browser's indicator is the loading state. No skeletons and no spinners.
- **Error**:
  - An unknown page, task or session is a 404 in the shell, with the message in `--bad` and a link back to Home.
  - A load failure is a 500 in the shell with the `obs: <err>` text, "reload to retry" and the link home (built).
  - A failed action redirects with a `.flash.bad` and keeps the typed values.
  - A render failure stays visible and never looks like empty data.

## Accessibility

- WCAG 2.2 AA:
  - 4.5:1 for text, 3:1 for large text and control edges, measured per theme (see Colour).
  - Colour is never the only signal.
  - A 2px `--honey-fg` `:focus-visible` outline on every link, input and button.
- **Structure.**
  - A skip link and one `main`.
  - Named `nav` landmarks: Primary, Work or Insights, Factories and projects, Breadcrumb.
  - Headings in order and `th` with `scope`.
  - Sortable heads with `aria-sort` and filter chips with `aria-current`.
  - Labelled controls (a visible `<label>`, never a placeholder alone).
  - Errors next to their field, and the flash in a live role.
- **Targets.** At least 24px everywhere, and 36 to 44px for nav and buttons on a phone. Zoom to 200% keeps content usable. Wide tables scroll in their own named, focusable box.
- **Motion.** Every transition and the view transition are declared inside `prefers-reduced-motion: no-preference`. Snapshot updates are explicit; no automatic refresh or refresh animation is added.

## Constraints

- **No JavaScript, no framework, no build step.** Go `html/template` and one embedded stylesheet. Icons are the inline sprite.
- **CSP:** `default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`. No inline style attribute anywhere, including SVG. A server-drawn SVG uses presentation attributes and classes.
- **Fonts:** Inter (variable, 400 to 600) and JetBrains Mono (400, 500) as Latin subsets under 64 KB, opened by the `@font-face` rules at the top of `app.css`, cached for a year by content hash. The system faces show while a file loads.
- **Writes.** Every route answers GET and HEAD only, except POST under `/settings/*` and `/act/*`, the console decided in docs/adr/0010-obs-console-writes.md (sign-in with `hivemill console login`, a per-session form token, a same-origin check, an audit event per change). The tests hold both rules. The shape:
  - POST-only routes under `/act/`.
  - A per-session CSRF token in a hidden field, checked against an HttpOnly cookie.
  - The same loopback or listen rules as the pages.
  - Post/redirect/get with the flash cookie.
  - An audit entry for every change.
  - No action through GET.
- **No new data collection without a decision.** Items marked *new* in Pages are that decision.

## Review checklist

Reviewers mark each line met or not met for the page under review. Sources: ui-ux-pro-max (UX), impeccable (Operate mode, craft floor), taste-skill (secondary check).

| # | Rule | Source |
|---|---|---|
| 1 | Text contrast at least 4.5:1, large text and control edges at least 3:1, in both themes; any new background added to the contrast test | ui-ux-pro-max §1, impeccable |
| 2 | Colour is never the only signal: every state has a word, a chip label or a legend entry | ui-ux-pro-max §1, §10 |
| 3 | Every link, button and input shows the 2px focus ring, and the tab order follows the visual order | ui-ux-pro-max §1 |
| 4 | Every control has a visible label, never a placeholder alone; errors sit next to their field | ui-ux-pro-max §8 |
| 5 | Targets at least 24px; nav and buttons 36 to 44px on a phone; 8px between targets | ui-ux-pro-max §2 |
| 6 | No text under 12px; body 16px, tables and controls 14px; prose under 72ch; numbers tabular and right-aligned | ui-ux-pro-max §6, impeccable type |
| 7 | Uses tokens only: no hex, px font size or radius outside the token blocks | ui-ux-pro-max §6, impeccable theming |
| 8 | Works at 390px with no horizontal page scroll; wide tables scroll in their own named box | ui-ux-pro-max §5 |
| 9 | Motion only on colour, opacity and transform, 100 to 220ms, all inside reduced-motion: no-preference | ui-ux-pro-max §7, impeccable motion |
| 10 | Each page answers one question first; the title is the sidebar name; more space above a heading than below | impeccable hierarchy |
| 11 | Empty states say what is empty, why, and the next step; no repeated empty sentences | ui-ux-pro-max §8, impeccable states |
| 12 | Every interactive component has default, hover, focus, active, disabled and error states | impeccable Operate |
| 13 | One primary button per view; buttons are verb plus object; destructive actions use the confirm step | ui-ux-pro-max §8, impeccable |
| 14 | No nested surfaces; no card holding one sentence; no panel around a lone number | impeccable craft floor |
| 15 | No eyebrow labels, gradient text, glass, side-stripe borders, emoji or glyph icons, or shadows | impeccable craft floor, taste-skill |
| 16 | Stat tiles, sparklines, meters and gauges carry data the page also states as a number and a word | impeccable craft floor (override, see below) |
| 17 | Sort, filter, tab and range live in the URL; the back button and a shared link restore the view | ui-ux-pro-max §9 |
| 18 | Nav entries for unbuilt pages are absent, not "soon"; `aria-current="page"` appears once; group/scope selection uses `aria-current="true"` | ui-ux-pro-max §9 |
| 19 | No script, no inline style, nothing from another origin; the CSP header is unchanged | constraints |
| 20 | Light and dark screenshots at 1440 and 390 of demo data are attached to the PR | impeccable verify |

Adopted and rejected:

- **ui-ux-pro-max.**
  - Adopted: the 12px floor, labels, inline errors, URL-driven filters, the confirm step for destructive actions, "no auto-dismiss for errors" (the flash is not a toast), and a table behind each chart.
  - Not adopted:
    - Its `--design-system` suggestion (IBM Plex from Google Fonts, a green accent, GSAP scroll reveals, a landing-page pattern). It does not fit a console and breaks the CSP and the bundled-fonts rule.
    - Nothing on body size since the retune: prose is 16px and tables stay 14px for density.
    - 44px targets everywhere on desktop. 44px applies on phones only.
- **impeccable.**
  - Adopted: Operate mode, a fixed rem scale with about a 1.15 ratio, restrained colour with one accent, standard nav patterns, the state vocabulary, and the detector's tiny-text and flat-hierarchy findings, now fixed.
  - Overridden by the brief: its craft floor refuses sparklines and "the hero-metric template". The owner asked for stat tiles, sparklines and gauges at parity with the old UI. They are kept as data-bearing components under rule 16.
  - Accepted warning: "Inter is overused". The face is bundled and pinned by the fonts test, and Operate mode favours a familiar sans. A face change is a token edit if the reference screenshots ask for one.
- **taste-skill.** Secondary only. It targets marketing sites, so only its general rules were used: one accent, one radius scale, one button pair, no violet, no fade-in on scroll, no emoji.
