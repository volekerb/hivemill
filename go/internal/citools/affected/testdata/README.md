# Source-reader contracts

`pysrc.json` records `top_units` and `call_sites` from the Python affected selector at
commit a59f9b58f681a29dfb62c88c831befbad8516a0d, using Python's AST. Inputs are
small, synthetic syntax cases, not copies of retired application sources.
The 36 cases cover decorators, async definitions and loops, classes, assignments,
imports, compound clauses, nested functions, comprehensions, bare versus method
calls, semicolons, continuations, bracket spans, string prefixes, f-string calls
and formatting, Unicode, CRLF, missing final newline, duplicate definitions,
annotations, match, assignment expressions, docstrings and yield.

The native test compares exact unit names, source text, first/last lines and call
counts. It fails on missing fixtures and never skips because Python is absent.
Malformed lexical input and fuzz invariants remain in the existing tests.

This replaces the dynamic Python-oracle sweep over whatever legacy source files
happened to remain in the checkout. It is not a claim of exhaustive Python grammar
compatibility: the production reader is a lexer, and the previous sweep also
ignored inputs rejected by Python's parser. The corpus now stays stable as old
sources are deleted. The Python selector itself was deleted in T-2269; this data stays.
