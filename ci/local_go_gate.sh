#!/usr/bin/env bash
# Install outside the checkout: PRs must not replace their own merge gate.
# Concurrency belongs to the runner's local_ci_jobs scheduler, not another shell queue.
set -uo pipefail
export GOTOOLCHAIN=local GOFLAGS=-mod=readonly
base=${GATE_BASE:-origin/main}
git fetch -q origin main || exit 75
format=$(cd go && gofmt -l .) || exit 75
if [ -n "$format" ]; then printf 'gofmt required:\n%s\n' "$format"; exit 1; fi
(cd go && go vet ./...) || exit 1
packages=$(cd go && go list ./...) || exit 1
packages=$(printf '%s\n' "$packages" | grep -v -E '/internal/(factorytest|cli|web)(/|$)') || exit 75
# Explicit package arguments come from go list, never a PR-authored shell command.
readarray -t package_args <<< "$packages"
cache=${HIVEMILL_GATE_CACHE:-$HOME/.cache/hivemill/go-baseline}
"$HOME/.local/bin/hivemill-go-baseline" --base "$base" --cache "$cache" "${package_args[@]}"
rc=$?
[ "$rc" -eq 0 ] || exit "$rc"
# The keeper still imports legacy Python until its port lands: retain syntax validation,
# but never invoke the old test suite or affected-test selector.
changed=$(mktemp) || exit 75
trap 'rm -f "$changed"' EXIT
git diff --name-only --diff-filter=AM -z "$base"...HEAD -- '*.py' > "$changed" || exit 75
while IFS= read -r -d '' file; do
  python3 -m py_compile "$file" || exit 1
done < "$changed"
