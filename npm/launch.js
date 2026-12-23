#!/usr/bin/env node
// Starts the program for this system, which npm installed next to this package.
"use strict";
const { spawn } = require("node:child_process");
const { constants } = require("node:os");
const pkg = require("./package.json");

const program = Object.keys(pkg.bin)[0];
const name = `${pkg.name}-${process.platform}-${process.arch}`;

let path;
try {
  path = require.resolve(`${name}/${program}${process.platform === "win32" ? ".exe" : ""}`);
} catch {
  if (!pkg.optionalDependencies[name]) {
    console.error(`${program}: there is no version for this system (${process.platform} on ${process.arch}).`);
  } else {
    console.error(`${program}: npm left out ${name}. Try again with: --include=optional`);
  }
  process.exit(1);
}

const child = spawn(path, process.argv.slice(2), { stdio: "inherit" });
// Ctrl-C reaches the program by itself, and it is the one to clean up.
process.on("SIGINT", () => {});
for (const s of ["SIGTERM", "SIGHUP"]) process.on(s, () => child.kill(s));
child.on("error", (err) => {
  console.error(`${program}: ${err.message}`);
  process.exit(1);
});
child.on("exit", (code, signal) => process.exit(code ?? 128 + constants.signals[signal]));
