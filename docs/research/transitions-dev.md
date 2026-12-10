# transitions.dev: can the factory use it?

Research for the owner (G-087), read on 8 December 2026. Licence scope rechecked against the upstream LICENSE on 9 December 2026. Nothing was installed or added.

**Short answer:** do not install anything from transitions.dev. Build two ideas ourselves on hivemill.dev: hold all motion to one token scale, and add a check that keeps it there. The repo records little evidence of smooth-transition problems, and the largest recorded UI movement problem (layout shift on the site) is not one transitions.dev says it solves.

## What transitions.dev offers

The site lists a Library, Builder, Motion Agent, Motion Skill, MCP, Community, Docs and Pricing ([home](https://transitions.dev/)).

| Offer | What it is | How it is consumed | Source |
|---|---|---|---|
| Library | Card resize, number pop-in, menu dropdown, modal, panel reveal, tabs sliding, skeleton reveal, accordion, toast, error shake and more. Some entries are "Pro only". | Copy CSS, React or TypeScript per entry | [library](https://transitions.dev/library.html), [card resize](https://transitions.dev/detail.html?t=card-resize) |
| Free agent skill | Commands: `transitions reveal` (catalog), `review` (read-only scan), `apply` (installs after confirmation), `refine` (read-only suggestions), `polish` (needs the add-on skill) | `npx skills add Jakubantalik/transitions.dev` | [skill](https://transitions.dev/skill.html) |
| CLI | Writes transitions into `./transitions/`; free ones need no account | `npx transitions-dev add --free` | [card resize](https://transitions.dev/detail.html?t=card-resize) |
| Motion Agent | Local scan with a motion score (the page says no AI, no account, code stays on the machine); `fix`; `init-ci` writes GitHub workflow files | `npx transitions-agent` | [agent](https://transitions.dev/agent.html) |
| Refine (beta) | Injects a script into your running app and starts a local relay | `npx transitions-refine live` | [README](https://github.com/Jakubantalik/transitions.dev) |
| Builder | Hosted AI component builder, billed in credits | Hosted | [builder](https://transitions.dev/builder.html) |
| MCP | Remote server for Claude Code, Codex and Cursor; needs Pro or Business | Hosted | [MCP](https://transitions.dev/mcp.html) |
| Community | Components made by users, MIT under the terms | Hosted | [community](https://transitions.dev/community.html), [terms](https://transitions.dev/terms.html) |

**Guidance and technique.** The recipes are mostly plain CSS, "with a little JavaScript only where a state change needs it" ([home](https://transitions.dev/)). Classes are `.t-*` with CSS variables, over shared tokens: durations 150, 250 and 400 ms, a smooth-out and a bounce curve, small distance, scale and blur steps ([tokens](https://raw.githubusercontent.com/Jakubantalik/transitions.dev/main/skills/transitions-dev/_root.css)). The site says every transition honors `prefers-reduced-motion` and sticks to transform, opacity and filter ([home](https://transitions.dev/)), but the card resize recipe animates `width` and `height` ([recipe](https://raw.githubusercontent.com/Jakubantalik/transitions.dev/main/skills/transitions-dev/01-card-resize.md)). The pages read state no browser support and do not mention the View Transitions API.

**Licence.** Transitions and skills carry a custom permission, not MIT: use them in unlimited personal and commercial projects and modify them freely, but do not redistribute the collection as a competing transitions library, motion pack or animation kit. The licence explicitly permits shipping individual transitions as part of a product or website; a public repository alone does not establish a violation. The tooling folders are MIT. Site design and branding are all rights reserved ([LICENSE](https://github.com/Jakubantalik/transitions.dev/blob/main/LICENSE)). The pricing page calls the free tier "MIT core transitions" ([pricing](https://transitions.dev/pro.html)), which disagrees with the LICENSE file. Pro covers one individual; a company needs Business ([LICENSE](https://github.com/Jakubantalik/transitions.dev/blob/main/LICENSE)).

**Terms and privacy.** Templates may include transitions on paid plans if they are not the main product and the transitions.dev comment stays in the code; subscriptions renew automatically; Czech law applies ([terms](https://transitions.dev/terms.html)). Hosted fixes are sent to Anthropic, and previews load code from esm.sh ([privacy](https://transitions.dev/privacy.html)). The imprint and terms still show unfilled placeholders for company ID and address ([imprint](https://transitions.dev/imprint.html)).

**Cost** ([pricing](https://transitions.dev/pro.html)): Free $0 (core library, free skill, unlimited local scans, 10 hosted fixes and 100 Builder credits a month); Pro $12 a month; Lifetime $149 once; Business $59 a month for 5 seats, $12 per extra seat; Enterprise on request.

**Not read, so not claimed:** the npm pages for `transitions-dev` and `transitions-agent` (HTTP 403); the docs pages (the introduction link returned the card resize page); the studio, account and transition index pages; the skill's `SKILL.md`, the polish skill and the tooling source. The site also gives different library sizes (48+, 43+, 35+, 30, 18) across its pages and README.

## Our transition problems

**What the record shows.** Searches of issues, PRs, commit messages and `docs/lessons.md` found no complaint of jank or flicker in the console. The items below are the closest real evidence. P2, P3 and P6 come from reading code, not from a user report, and nothing was measured in a browser for this report. If you saw a rough transition, naming the screen would change this list.

| # | Problem | Evidence | State |
|---|---|---|---|
| P1 | Console board: a card click is a full page load that jumps to the card. The console ships no script. | [PR #1326](https://github.com/volekerb/hivemill/pull/1326) | Softened by cross-document view transitions that keep the board still ([app.css](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/assets/obs/app.css#L522)); a browser without them shows a plain load |
| P2 | Console `<details>` groups open instantly | [board.html](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/assets/obs/board.html) | By design: "Nothing else moves" ([obs-ui.md](https://github.com/volekerb/hivemill/blob/1e019c2ee/docs/design/obs-ui.md#L19)) |
| P3 | Console table row hover snaps: the transition is on `tr`, the colour changes on `td` | [PR #1031](https://github.com/volekerb/hivemill/pull/1031) (deferred finding); still in [app.css line 88](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/assets/obs/app.css#L88) and [line 296](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/assets/obs/app.css#L296) | Open |
| P4 | Demo film: fade timing left the end card readable only at about 58 s | [PR #668](https://github.com/volekerb/hivemill/pull/668) | Fixed. A review note there says one panel swap still leaves the frame almost empty for a moment |
| P5 | hivemill.dev layout shift: font swap and late-appearing controls (Lighthouse CLS 0.073 on the install guide, 0.090 on the catalog) | Measurements: [site PR #22](https://github.com/volekerb/hivemill-www/pull/22). Latest fix attempts: [#31](https://github.com/volekerb/hivemill-www/pull/31) (install guide), [#32](https://github.com/volekerb/hivemill-www/pull/32) (catalog) | Fix PRs closed unmerged. At site commit `c78c57d` the install copy buttons still start `hidden` and the catalog search row has no reserved space; not re-measured |
| P6 | hivemill.dev defines duration tokens in one stylesheet, but others write their own durations and sometimes the plain `ease` keyword; one early rule transitions `left`, a layout property, before a later rule replaces it | [v2.css tokens](https://github.com/volekerb/hivemill-www/blob/c78c57d4398d47a1a3441fa990655b1f78c30474/assets/css/v2.css#L32), [factory.css](https://github.com/volekerb/hivemill-www/blob/c78c57d4398d47a1a3441fa990655b1f78c30474/assets/css/factory.css#L224) | Open, cosmetic |

**What we already have.** The console has one curve and three duration tokens, plus a literal 120 ms fade-out ([app.css](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/assets/obs/app.css#L61)), and a [test](https://github.com/volekerb/hivemill/blob/1e019c2ee/go/internal/hm/obs_design_test.go) holds exactly one `transition:` rule and no layout property. It checks reduced motion only partly: no motion may come before the first `no-preference` block. The demo scenes drive keyframe animations by seeking them to a frame time ([demo.js](https://github.com/volekerb/hivemill/blob/1e019c2ee/docs/demo/scenes/demo.js)). The kit already registers three UI skills by pinned commit ([kit/skills.json](https://github.com/volekerb/hivemill/blob/1e019c2ee/kit/skills.json), [licences](https://github.com/volekerb/hivemill/blob/1e019c2ee/kit/skills/THIRD_PARTY.md)).

## Mapping

| Problem | Would transitions.dev fix it? | Why |
|---|---|---|
| P1 board reload | No | Its patterns (panel reveal, side-by-side pages) animate state changes inside a page ([library](https://transitions.dev/library.html)). Our change is a navigation, which we already handle with view transitions, which the pages read do not mention. |
| P2 instant `<details>` | Partly | It has an accordion entry ([library](https://transitions.dev/library.html)); that recipe was not read. Using it needs a change to the design rule and to the one-transition test. |
| P3 row hover | No | A one-selector bug in our own CSS. |
| P4 film timing | No | Film timing is scene choreography. State-triggered CSS transitions are also not driven by our frame seeking. |
| P5 layout shift | No | Nothing read addresses font loading or reserving space. Our own closed PRs already hold the fixes. |
| P6 mixed motion scales | The idea, yes | Its shared token file is the right shape ([tokens](https://raw.githubusercontent.com/Jakubantalik/transitions.dev/main/skills/transitions-dev/_root.css)). The console and the site's `v2.css` already have one of our own to extend. |

## Verdicts

- Verdict: reject — the free agent skill and its add-ons: it overlaps the three UI skills we register, the console's one in-page state change, `<details>`, is deliberately left still, and adding a third-party skill is an owner decision with no recorded problem to justify it.
- Verdict: reject — copied snippets and the CLI: they do not fix P1, P3, P4 or P5; pasted `transition:` rules fail the console test; there is no demonstrated need for the dependency. The licence permits product use but restricts republishing the collection as a competing library; public source alone is not the reason for this verdict.
- Verdict: reject — Motion Agent: `fix` and `init-ci` write code and CI workflows, hosted fixes leave the machine, and the card resize page says the first run installs a skill into `~/.claude/skills` ([card resize](https://transitions.dev/detail.html?t=card-resize)).
- Verdict: reject — Refine: it injects a script into the running app; the console allows none.
- Verdict: reject — Pro, Business, MCP and Builder: paid, hosted, and no problem above needs them.
- Verdict: reject — accordion motion for console `<details>`: nobody reported it, and the design says nothing else moves.
- Verdict: adapt — the shared-token idea: make every hivemill.dev stylesheet use one scale (our own values and code).
- Verdict: adapt — the idea behind `transitions review`: a read-only check for off-scale or layout-property motion, written as our own test.

### Adoption plan: one motion scale on hivemill.dev

1. Start from the tokens in `v2.css` (one curve; 160, 420 and 800 ms) and decide whether they are the scale. Page entrance animations run up to 1.4 s today and may need a separate step.
2. Replace the literal durations and `ease` keywords with the variables; drop the overridden `left` rule.
3. Files, in `volekerb/hivemill-www`: `assets/css/v2.css`, `editorial.css`, `factory.css`, `catalog.css`.

Owner decisions: whether the marketing site should feel as quick as the console (100 to 220 ms) or keep slower motion. Licence: none, if values and code are written by us and nothing is copied.

### Adoption plan: our own motion check

1. After the scale lands, add a test in the site repo's existing suite: no transition or animation of layout properties, durations and curves only from the variables (except `linear` on scroll-driven animations, which have no duration), and every motion rule checked for reduced motion, not only those before the first media block.
2. Files: one test file in `volekerb/hivemill-www`.

Owner decisions: whether a failing check blocks site merges. Licence: none, same condition.

### Cheaper fixes that do not involve transitions.dev

These address the recorded problems directly; each would be its own task.

- P5: reopen the site layout-shift work, starting from #31 and #32. This is likely the most visible gain.
- P3: add `td` to the console's one transition rule.

Taking any third-party skill or code from transitions.dev, despite these verdicts, is an owner decision. It would need a licence entry and a pinned version, and the intended use checked against the restriction on competing-library redistribution.
