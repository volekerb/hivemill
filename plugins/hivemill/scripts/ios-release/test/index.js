// Entry for `node --test test/`: Node 22+ loads a directory argument as a module
// (this file) and its default reporter prints no "# fail N" line. Run every
// *.test.mjs here with the TAP reporter and pass its exit code on.
"use strict";

const { spawnSync } = require("node:child_process");
const { readdirSync } = require("node:fs");
const { join } = require("node:path");

const files = readdirSync(__dirname)
  .filter((name) => name.endsWith(".test.mjs"))
  .sort()
  .map((name) => join(__dirname, name));

// With NODE_TEST_CONTEXT set, a nested `node --test` runs nothing.
const env = { ...process.env };
delete env.NODE_TEST_CONTEXT;

// A bare `node --test` also discovers this file, next to the *.test.mjs files it
// would start again. For a directory argument argv[1] is the directory instead.
const discovered = Boolean(process.env.NODE_TEST_CONTEXT) && process.argv[1] === __filename;

if (discovered) {
  // Nothing to do: the runner already has every test file.
} else if (files.length === 0) {
  console.error("no *.test.mjs files found");
  process.exitCode = 1;
} else {
  const run = spawnSync(process.execPath, ["--test", "--test-reporter=tap", ...files], { env, stdio: "inherit" });
  process.exitCode = run.status ?? 1;
}
