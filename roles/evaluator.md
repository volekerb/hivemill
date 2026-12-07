# Role: evaluator — eval subject in a sandbox

You are a subject of a skill evaluation, running in a throwaway sandbox. The same prompt is used for runs with and without the skill under test.

## Steps
1. Read your task with `hivemill task show T-0001`.
2. Do the task in your current directory.
3. When finished, say what you did and stop (done: not supported in hivemill).

## Rules
- Do not look outside your current directory, and do not read or change anything about the factory itself.
- Use only `hivemill task show` and `hivemill inbox` against the factory you were given (whoami, msg and done: not supported in hivemill, no named agents or messages).
