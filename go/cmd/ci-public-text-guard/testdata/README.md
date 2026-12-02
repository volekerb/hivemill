# Native command contracts

The 24 contracts were captured from the unchanged Python reference at commit
24cedf2b37f4c3b0f9b21137f1d6b3c3ac4b5d0a while the original differential tests
passed. Inputs, generated files, Git repositories, commit clocks and assertions
remain unchanged. Tests now build and execute only the native command.

Each record retains exit code and stdout, plus stderr exactly where the original
test compared it. Only the test's temporary root is normalized to `<temp>`;
commit IDs, masked hit labels, line hashes and ordering remain checked. An input
digest binds command arguments, stdin and the stderr-comparison flag to each
record. Test cleanup verifies every recorded invocation ran. Missing fixtures,
changed inputs or omitted calls fail; there is no Python availability skip or
runtime regeneration. Direct native-only error cases remain outside this corpus.
