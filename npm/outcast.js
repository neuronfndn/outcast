#!/usr/bin/env node
// Starts the program for this system, which npm installed next to this file.
"use strict";
const { spawnSync } = require("node:child_process");

const name = `@outcasts/cli-${process.platform}-${process.arch}`;
const file = process.platform === "win32" ? "outcast.exe" : "outcast";

let program;
try {
  program = require.resolve(`${name}/${file}`);
} catch {
  console.error(`outcast: ${name} is missing. Either there is no outcast for this system,`);
  console.error("or npm left out optional packages. Try: npm install -g --include=optional @outcasts/cli");
  process.exit(1);
}

// Ctrl-C reaches the program too, and it is the one to clean up.
for (const s of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(s, () => {});
const r = spawnSync(program, process.argv.slice(2), { stdio: "inherit" });
if (r.error) {
  console.error("outcast:", r.error.message);
  process.exit(1);
}
process.exit(r.status ?? 1);
