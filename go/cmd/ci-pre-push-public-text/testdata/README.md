# Pre-push reference contracts

The expected refusal messages in main_test.go and the 21 `slugs.json` results
were verified against the retired Python pre-push script at commit
0a149ac2fc582b263733e2f7605e0beb6cf13694 before removing the Python runtime calls.
Native tests still build the Go command and execute it against real Git repositories
and SQLite config. All ten push scenarios, four usage errors, two invalid-config
homes, missing-base refusal and 21 URL shapes remain.

The blocked-ref scenario now uses the clean repository that actually contains its
commit. Previously it used a commit from another repository and refused for a
missing base, so it did not prove the remote ref-name was scanned. The corrected
case requires exactly one owner-term hit and no matched text in the message.

No fixture or executable absence skips the tests. Updating expected outputs is a
reviewed compatibility decision, not an automatic regeneration step. Production
usage text retains its historical Python filename in this test-only migration.
