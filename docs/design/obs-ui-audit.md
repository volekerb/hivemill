# obs UI audit, December 2026

⚠️ DEGRADED: single-context (delegated read-only run). The design review (Assessment A) and the detector pass (Assessment B) ran in one context, not as two isolated agents. No PRODUCT.md exists, so product context came from the brief and `docs/design/obs-ui.md` v1. Questions skipped: delegated run.

**Method.**

- **Pages reviewed:** every page of `hivemill obs` at `origin/main` 2d6a7ccc0: Overview (four tabs), Board, Spend, Flow, Machines, Limits, a task trace, a project drill-down, the 404 page and All factories.
- **Rendered from:**
  - The synthetic fixture (`go/internal/hm/testdata/obs_fixture`), with chrome-headless-shell at 1440×1100 and 390×1600, light and dark.
  - The HTML of a live factory under real load (not committed; no names from it appear here).
- **Detector:** the impeccable detector on the templates and on the rendered pages.
- **Reference:** the old Python UI in `docs/images/after/`.

## Scores

Technical audit (impeccable audit, each 0 to 4):

| # | Dimension | Before | After this PR | Key finding |
|---|---|---|---|---|
| 1 | Accessibility | 3 | 3 | Contrast is measured and held by a test, and there are a skip link, landmarks and focus rings. But labels, table heads and sidebar readings were 11px, and touch targets were 24px on a phone |
| 2 | Performance | 4 | 4 | Server-rendered with no script, about 44 KB of fonts cached for a year. The live Flow page is 116 KB of HTML because it has one unpaged table |
| 3 | Theming | 3 | 4 | The tokens were complete, but there was no semantic layer, and the theme lived only in the URL and was lost on any typed address |
| 4 | Responsive | 1 | 3 | On a phone the rail filled the first screen with an empty stretched block before any content |
| 5 | Implementation integrity | 2 | 3 | Coherent and specific to the product, but it reads unfinished: prose in place of controls, a CLI as the only way to act, and a flat nav that cannot hold the planned IA |
| | **Total** | **13/20** (acceptable) | **17/20** (good) | |

Design review (Nielsen heuristics, Operate mode, each 0 to 4):

| Heuristic | Score | Note |
|---|---|---|
| Visibility of system status | 3 | The render time, the waits pill and the planner state are good. Nothing refreshes, so a tab left open goes stale silently |
| Match with the real world | 3 | Plain words ("Held for you", "Worth a look") |
| User control and freedom | 2 | The theme was lost on navigation, there was no Auto choice, and filters sit in a popover that closes |
| Consistency and standards | 3 | One table style. The current nav entry had a honey outline identical to the focus ring |
| Error prevention | n/a | Read-only |
| Recognition rather than recall | 1 | To act, the reader must remember and type `hivemill ask answer N "…"` or `hivemill config …` |
| Flexibility and efficiency | 2 | No sort, no filter chips and no paging on the long tables. Filters only by range, machine and harness |
| Aesthetic and minimalist design | 2 | Explanatory prose under almost every block ("A card is one task. Cards sit under…"). Six empty lanes repeat six "Nothing…" sentences |
| Help users with errors | 3 | The 404 and 500 pages sit inside the shell with a way back |
| Help and documentation | 2 | The footer points to a doc path as plain text |

## Findings, by priority

### P1: fix before the console grows

1. **The phone layout opens on an empty screen.**
   - Where: `app.css`, `.app` at 900px and below.
   - The grid's `min-height:100vh` stretched the rail's row, so a 390px phone saw the brand, six links and about 400px of blank sidebar before the first number.
   - Fixed: the sidebar opens up into a strip with a sideways-scrolling screens row, and the factory tree and machines move under the content (`adapt`).
2. **The navigation cannot hold the planned IA.**
   - Where: `page.html`, "Screens".
   - Six links in one flat list, with no groups, icons or counts. The IA has more than twenty destinations.
   - Fixed: Work, Insights, System and Settings groups with authored line icons. Only built routes are linked (`layout`).
3. **The type was below the floor.**
   - Labels, table heads, sidebar readings, board metadata and mono were 11px, and the body was 13px.
   - The detector flagged tiny text on 7 of 9 rendered pages (14 findings).
   - Fixed: a 12px floor and a 14px body, with a 20px page title (`typeset`).
4. **Acting needs the CLI.**
   - Where: Overview, Needs you ("To answer a question, run `hivemill ask answer N …`"), and Limits ("run the command in its row").
   - This is a console that cannot act.
   - Spec'd: an inline Answer, Approve and Dismiss in the inbox, settings form rows with Save, the confirm step and the flash. Not built: this needs the write paths (`shape`, then `harden`).
5. **The long tables have no sort, filter or paging.**
   - Where: Flow, "Time per stage".
   - Under real load it is one table of every task in 30 days, about a hundred rows and 116 KB, where red failure sentences dominate.
   - Spec'd: the table component with sort links, filter chips and pages of 50, plus a stage summary on top (`distill`).

### P2: the "unfinished" read

6. **Empty states without a next step.**
   - Board: six grey lanes, each "Nothing waits…".
   - Machines: one card and a paragraph.
   - Overview: "the planner is off", red, with nothing to do about it.
   - Spec'd: the empty state component (one sentence with what and why, a next step, empty lanes folded). Pages follow as they are rebuilt (`onboard`).
7. **Flat hierarchy.**
   - The `h1` was 14px in the breadcrumb bar, section `h2` 12px over a rule, and the lead line 16px. So the page title was smaller than the first sentence.
   - The detector flagged flat type hierarchy on 8 pages.
   - Fixed: `h1` 20px, `h2` 16px, the breadcrumb 13px muted (`typeset`).
8. **The theme is not saved.**
   - `?theme=` only, so a bookmark or a typed address lost it. There was no way back to "follow the system".
   - Fixed: the `obs_theme` cookie and an Auto, Light, Dark segmented switch.
9. **No live refresh.**
   - The old UI refreshed every 60 s. Today a tab left open shows a stale page with only the render time to tell.
   - Spec'd: a 60 s meta refresh on the live pages with a Pause link, never on forms or settings. Not built here: it needs the pause plumbing, and a refresh without one fails WCAG 2.2.1.
10. **Prose as UI.** The notes under the Board, Machines, Spend and Projects explain the page instead of the page explaining itself. Keep definitions behind a "How these numbers are counted" disclosure, as Projects does, and cut the rest as pages are rebuilt (`clarify`).
11. **Spend shows no limits.**
    - The 5-hour and weekly usage readings live only on Limits, as "no reading" text.
    - Spec'd: two meters at the top of Spend & tokens, with the stop thresholds, reset times and the reading's age.

### P3: polish

12. **The current nav entry looks like a focus ring.**
    - The honey 1px outline matched the 2px honey focus ring.
    - Fixed: a `--selected` fill, weight 600 and a honey icon.
13. **Heavy segmented controls.** The theme and Group-by switches were boxes edged in `--edge` with a divider between options. Fixed: a quiet track with the current option raised.
14. **The sidebar machine readings were dense and ambiguous.** 11px in two columns, where "disk" carried an underline that read as a link. Raised to 12px. The meter component replaces the underline when Machines is rebuilt.

## AI-slop check

None of the usual tells: no gradient text, glass, purple, eyebrows, side-stripe cards, emoji or hero metrics. The risk here is the opposite one: pages that read as unfinished, with sentences where controls belong, repeated empty states, and a flat link list. v2 answers that with components, not decoration.

## Detector

- **Before:** 43 findings over 9 rendered pages and the stylesheet:
  - tiny-text: 14 findings on 7 pages;
  - flat-type-hierarchy: on 8 pages;
  - cramped-padding: 11 findings on 9 pages, mostly the segmented controls;
  - overused-font (Inter): on every page.
- **After this PR:** 20 findings.
  - tiny-text: 0.
  - flat-type-hierarchy: 0. The page title is now 20px against a 16px `h2` and a 14px body.
  - cramped-padding: 10, all on the segmented-control track (theme, Group by). These are false positives: the 2px inset is the track itself.
  - Inter: accepted. It is bundled and pinned by the fonts test, and Operate mode favours a familiar sans.

## Positive findings to keep

- The measured palette and its contrast test.
- The CSP, the no-script stance and the read-only test.
- The chart rules and the validated series palette.
- The task trace page's state sentence and attempt disclosure.
- Words beside every colour.
- The render time in the bar.

## Recommended next commands

1. [P1] `shape`, then `harden`: the write paths (answer, approve, settings Save) with CSRF, PRG and the flash.
2. [P1] `distill`: Flow's per-task table into the Tasks page, with sort, filter and paging.
3. [P2] `onboard`: empty states across Board, Machines and Overview.
4. [P2] `clarify`: cut the explanatory prose to disclosures.
5. `polish`: after the reference screenshots arrive, retune the palette and alias tokens only.
