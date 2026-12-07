# Console simplification

This implements the owner's approved December 2026 UX review. The console remains an Operate surface: an owner supervising one or several independent factories, on a laptop or phone. The existing palette, bundled fonts, semantic states and no-script architecture in [obs-ui.md](obs-ui.md) remain the visual system.

## Direction contract

**THESIS:** Put the next useful action beside its evidence. Remove repeated navigation, competing counts and unused structure.

**OWN-WORLD:** Existing warm neutral surfaces, familiar typography and native controls; honey means attention, and every state has words.

**STORY:** Choose factory and project scope, inspect the item, act at its owner, verify the result and return to the same context. Settings provide one effective value and one editor.

**FIRST VIEWPORT:** A compact scope/header and four primary destinations. Home leads with one attention queue. Settings leads with search and its first relevant controls; category and account details disclose on demand. On phones, decisions and their actions stack without horizontal scrolling.

**FORM:** `seed: none (pinned)` — approved proposal: “Home, Work, Insights and Settings”, “one attention queue”, “one canonical editor per setting”. The signature interaction is native disclosure: reveal complete evidence without losing the task or typed form. Motion stays limited to existing reduced-motion-aware feedback.

**FINISH:** unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

The established visual authority is `obs-ui.md`, not a replacement visual world. Its tokens and constraints remain authoritative; this document records the approved structural changes. Juice exploration is a design reference, never a source of production facts or permissions.

## Settings acceptance

- Search is available on every settings category, including the read-only model catalog. Search performs a GET and shows no secret values.
- Account/session instructions and sign-out remain accessible under a clearly labelled, initially closed disclosure.
- Settings categories appear once in the contextual navigation. The main navigation links to Settings rather than duplicating that category list.
- Selecting Limits reaches the existing guarded editor directly, with configurable groups before owner-restricted references. Legacy URLs keep working, and current usage/default/provenance information remains reachable.
- One setting has one edit destination. Computed values remain read-only; unsupported capabilities and owner restrictions state their actual limitations.
- Desktop and phone checks cover both themes, signed-in/out, keyboard access, errors and successful saves. Existing origin, CSRF, policy, redaction and accounting tests remain intact.

## Navigation and scope acceptance

- Four primary destinations organize a factory: Home, Work, Insights and Settings. Work and Insights reveal their contextual pages only while in that group.
- The native scope chooser names the current factory/project above navigation on desktop and phone. Single factories do not show an invented fleet link.
- Factory changes retain the applicable page, theme, range and a project known to the destination. Foreign task/session/goal identifiers and machine/harness selections clear. The fleet overview retains reading context for a return to a factory, but shows only Home and a clear factory-selection hint.
- Settings keeps reading context through categories, search and supported edit/confirm/save/return journeys while explaining that its controls apply to the factory. Existing sign-in and write boundaries remain intact.
- Home and All factories do not repeat their attention count in the header. Machine telemetry remains available through an initially closed disclosure.
- Handler regressions exercise known/unknown peers, factory-local detail URLs, standalone hubs, Settings round trips, current navigation and errors. Visual review covers keyboard scope disclosure and both themes at 1440px and 390px.

## Delivery boundaries

The first release slices are independent: truthful scope/freshness and fleet loading; task-local decisions; bounded Flow and sparse Boards; canonical Settings; then the simplified navigation, Home and fleet layouts. The remaining review findings retain their own acceptance criteria, including origin evidence, unknown readings, delivery/rework language, stable factory identity and truthful setup guidance.
