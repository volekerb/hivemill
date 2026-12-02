"""Temporary linter for remaining Python plugin-contract tests."""
import re

VENDORED_PREFIXES = ("roles/plugins/staff-engineer/",)
NAME_RE = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")
TRIGGER_RE = re.compile(r"(?i)\buse (when|whenever)\b")
MAX_NAME = 64
MAX_DESC = 1024


def _unquote(v):
    v = v.strip()
    if len(v) >= 2 and v[0] == v[-1] and v[0] in "'\"":
        return v[1:-1]
    return v


def parse_front_matter(text):
    """Return dict of top-level scalar keys, or None if no front matter."""
    lines = text.split("\n")
    if not lines or lines[0].rstrip() != "---":
        return None
    end = None
    for i in range(1, len(lines)):
        if lines[i].rstrip() == "---":
            end = i
            break
    if end is None:
        return None
    out = {}
    i = 1
    while i < end:
        m = re.match(r"^([A-Za-z0-9_-]+):\s*(.*)$", lines[i])
        i += 1
        if not m:
            continue
        key, val = m.group(1), m.group(2).strip()
        if val and val[0] in ">|":
            parts = []
            while i < end and (not lines[i].strip() or lines[i][0] in " \t"):
                if lines[i].strip():
                    parts.append(lines[i].strip())
                i += 1
            val = " ".join(parts)
        else:
            val = _unquote(val)
        out[key] = val
    return out


def lint_skill(relpath, text):
    fm = parse_front_matter(text)
    if fm is None:
        return [f"{relpath}: no front matter"]
    found = []
    name = fm.get("name", "")
    desc = fm.get("description", "")
    if not name:
        found.append(f"{relpath}: missing name")
    else:
        if not NAME_RE.match(name):
            found.append(f"{relpath}: name {name!r} must be lowercase letters, digits and single hyphens")
        if len(name) > MAX_NAME:
            found.append(f"{relpath}: name is {len(name)} chars, max {MAX_NAME}")
        parent = relpath.rsplit("/", 2)[-2] if relpath.count("/") >= 1 else ""
        if name != parent:
            found.append(f"{relpath}: name {name!r} != directory {parent!r}")
    if not desc:
        found.append(f"{relpath}: missing description")
    else:
        if len(desc) > MAX_DESC:
            found.append(f"{relpath}: description is {len(desc)} chars, max {MAX_DESC}")
        if not relpath.startswith(VENDORED_PREFIXES) and not TRIGGER_RE.search(desc):
            found.append(f"{relpath}: description has no 'Use when' trigger")
    return found
