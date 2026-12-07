# Public text guard

The native Go public-text guard refuses private data in PR titles and bodies,
comments, commit messages, branch names and pushed diffs. It uses the scanner in
`go/internal/guard`, makes no network calls, and returns 0 for clean input, 1 for
findings, or 2 for usage/runtime errors.

## Usage

Build from a trusted checkout, then run from its root:

```sh
go -C go build -o bin/ci-public-text-guard ./cmd/ci-public-text-guard
./go/bin/ci-public-text-guard text [FILE|-]
./go/bin/ci-public-text-guard ref NAME...
./go/bin/ci-public-text-guard push [--repo DIR] BASE HEAD
```

Owner terms come from the inherited `SCRUB_TERMS_FILE` or repeatable
`--terms-file FILE`. `--no-terms` is for tests/CI only. Do not clear the terms
variable exported to a worker. A local instruction requiring a particular
pre-push command still applies; these examples do not override it.

For `push`, `--allowlist FILE` selects an explicit trusted policy. Without it,
the native tool finds `ci/scrub_allowlist.txt` above its executable. A relocated
binary must receive a policy explicitly if none is available there; discovery
never trusts the current directory or an environment override. Missing policy
fails closed. Building into the checkout's ignored `go/bin/` keeps the shipped
policy discoverable.

The legacy Python entry point remains for old CLI callers. Some native help and
error strings retain its name for compatibility; the examples above run Go.

Output is one line per hit, `<pattern-id> <location> <masked>`, then `N hits`. Locations: `line N` (text),
`ref:<name>`, `commit:<sha8>:message|author|committer|path`, `<path>:<line>` (added diff line). Hits are masked with
the native masking routine (at most the first 4 characters). Owner terms are never printed; only their count goes to stderr.

`push` scans every commit in `BASE..HEAD`: message, author and committer name and email, every changed path name and
every added diff line of each commit (a line added in one commit and removed in the next is still published, so it
is a hit). A merge commit is diffed with `--cc`: only lines new against every parent count, so a merge of
`main` does not report content `BASE` already published, while a line added in the merge itself does. Added lines honour `ci/scrub_allowlist.txt` by path and pattern id exactly as `scrub_scan --tree` does;
owner-term, `ipv4` and `private-host` hits are never allowlisted. Messages, identities, paths and ref names have no allowlist.

The native Go scanners also exclude commits reachable from the locally recorded remote default branch
(`origin/HEAD`, otherwise `origin/main`). They resolve that ref to a commit ID before scanning. This avoids
re-reporting published commit identities when a feature branch merges main; new branch commits and merge
resolutions remain scanned. Missing or unusable refs exclude nothing. A symbolic `origin/HEAD` must stay
under `refs/remotes/origin/`. This check does not fetch or establish the freshness of remote-tracking refs.

Image binaries: an added or changed blob that is a verified image (PNG, JPEG, WebP or GIF magic and a well-formed
structure with only known chunks, CRC-checked for PNG, nothing after the end marker) has its compressed pixel data
skipped, because random bytes can match an owner term by chance. Its text-bearing parts are still scanned: PNG
`tEXt`/`iTXt`/`zTXt`/`eXIf`/`iCCP` chunks (also decompressed), JPEG comment and APP1-15 segments, GIF extensions, WebP
metadata chunks. The decision comes from the content, never the extension; anything malformed, unknown or not an image
is scanned as text, as before. Hits name the path and the part, never the term.

Legacy Python importable API (still used by `bin/factory_cli.py`): `check_text(text, terms)` and `check_ref(name, terms)`
return `[(pattern_id, masked)]`; `check_push(repo, base, head, terms, allowlist=None)` returns
`[(pattern_id, location, masked)]`; `load_terms_or_fail(env, config_path)` returns the terms or raises `NoTermsError`.

## Fail-closed rule

Owner terms (owner name, handle, host names, private project names, real email) come only from the terms file
(`--terms-file`, `$SCRUB_TERMS_FILE`). With none loaded the tool exits 2 with
`public-text-guard: no owner terms loaded`, because a guard without terms would pass the owner's own name.
`--no-terms` overrides this for tests and CI only.

## Patterns

| id | matches |
|---|---|
| home-path, rfc1918, email, github-token, github-pat, anthropic-key, aws-access-key-id, private-key | the generic patterns of `ci-scrub-scan` (see [scrub-scan.md](scrub-scan.md)) |
| owner-term | a line from the terms file, case-insensitive |
| ipv4 | any dotted IPv4 except 127/8, 0.0.0.0, 255.255.255.255 and the documentation ranges 192.0.2/24, 198.51.100/24, 203.0.113/24; covers 10/8, 172.16/12, 100.64/10, 169.254/16 and public addresses; not part of a longer dotted number |
| private-host | a host name ending in `.local`, `.lan`, `.internal`, `.home.arpa` or `.ts.net` |

## Allowed by design

Factory ids (`M8698`, `T-0515`, `G-021`, `L-048`), `PR #309`, three-part versions (`1.2.3`), `example.com` addresses and
GitHub noreply addresses, and the placeholder homes of `ci-scrub-scan` (`/home/user/`, `/home/runner/`). Files such as
`settings.local.json` do not match `private-host`.

## Residual risk

The guard matches text shapes. It does not see base64 or %-encoded values, a term split across lines or concatenated at
run time, or private data that has no fixed shape. Review is still the last line of defence.

## Tests

`go/internal/guard/public_text_corpus_test.go` runs `tests/fixtures/public_text_corpus.json`
through the native command entry point and scanner API. The corpus
holds templates (for example `{HOME}`, `{GHP}`) that the test expands, so the repo itself adds no scrub hits.
Image push contracts run natively in `go/internal/guard/image_push_contract_test.go`,
including metadata after JPEG pixel data and fallback scanning of corrupt images.

## Pre-push hook (T-0696)

Every push to a `public_text_repos` remote is checked at push time, not only at judge time. Two layers:

- `hivemill guard` blocks an agent's `git push` (see docs/worker-guard.md).
- `hivemill` installs `<clone>/.git/hooks/pre-push` (a wrapper around `hivemill check public-text`, with the
  factory home baked in) when it prepares a task clone, so plain git is covered too. It is a hook file,
  not `core.hooksPath`, which the git config allow-list refuses.

For each pushed ref it scans the destination ref name and every new commit (messages, identities, paths, added lines): the
range is the remote's old sha, else the merge-base with `origin/main`. A delete pushes nothing and is skipped. A remote that
is not in `public_text_repos` is unaffected; with the list empty the hook does nothing. It fails closed: unreadable factory
DB, missing or empty terms file, scanner failure, or no base all refuse the push.
An unparsable remote URL is scanned when a public repo is configured; it never bypasses the scan. Output is `pre-push: refused (public text: N hits: <pattern ids>)`; the term is never printed. Tests:
`go/cmd/hivemill/standalone_test.go` exercises real pushes and installed-hook input;
`go/internal/hm/cowclone_test.go` checks hook installation and restoration.
The standalone checker contracts also live in `go/cmd/ci-pre-push-public-text/`.
