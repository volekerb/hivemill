---
name: stuck-and-finish
description: Coder detail for a wrong or impossible spec, resource problems, and what the old done call refused. Use when the spec cannot be built as written, a resource problem blocks you, or before you stop.
---

# Stuck or finishing (coder)

Verbatim from the coder role prompt.

If the spec is wrong or impossible, stop and tell your lead with specifics. Don't silently build something different. If you hit a resource problem (out of memory, gate closed), report it rather than retrying in a loop.

Step 9 sentence: the old done call refused uncommitted tracked changes and commits not pushed to origin, so commit and push first (not supported in hivemill: there is no done call; push, open the PR with `hivemill pr create` and stop, or write `.hivemill/blocked.md` when blocked).

K1 (moved from the coder role prompt, verbatim):
- K1 No machine-level changes: no sudo, apt or brew, no `pip install --user` or global npm/cargo installs, no dotfile edits (~/.zshrc, ~/.gitconfig, ~/.claude/*), no global tool-version switches. Project-local, gitignored environments are fine. For a missing tool, tell your lead the install command.
