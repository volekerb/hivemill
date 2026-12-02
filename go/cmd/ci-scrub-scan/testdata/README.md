# Native command contracts

The 21 contracts were captured from the unchanged Python reference at commit
24cedf2b37f4c3b0f9b21137f1d6b3c3ac4b5d0a while the original differential tests
passed. Inputs, generated files, Git repositories, commit clocks and assertions
remain unchanged. Tests now build and execute only the native command.

Each record retains exit code and stdout, plus stderr exactly where the original
test compared it. The temporary root is normalized to `<temp>`; known synthetic history commit
IDs are replaced with names resolved independently from Git HEAD and HEAD^.
Attribution to each commit, masked hit labels, line hashes and ordering remain
checked. An input
digest binds command arguments, stdin and the stderr-comparison flag to each
record. Test cleanup verifies every recorded invocation ran. Missing fixtures,
changed inputs or omitted calls fail; there is no Python availability skip or
runtime regeneration. Direct native-only error cases remain outside this corpus.

The absolute-path fixture canonicalizes its temporary root first. This avoids
macOS temporary-directory symlink spelling changing relative allowlist matches.
The corrected case was verified against the live reference: eight reported hits
and two allowlisted hits, matching Linux.
