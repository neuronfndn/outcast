// Bundles the diff and file views into internal/httpd/static/diff. The result is
// committed, so building the server needs no Node.
import { build } from "esbuild";
import { readdir, rm, writeFile, readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = path.join(here, "../internal/httpd/static/diff");
await rm(out, { recursive: true, force: true });

const trim = {
  name: "trim",
  setup(b) {
    b.onResolve({ filter: /^shiki\/langs$/ }, () => ({ path: path.join(here, "langs.js") }));
    // Themes and highlighters this page never selects. The latter need WebAssembly,
    // which the content security policy forbids.
    b.onResolve({ filter: /^shiki\/(wasm|engine\/oniguruma)$|^@shikijs\/themes\/|^@pierre\/highlights(\/|$)|backends\/highlights\.js$/ }, (a) => ({ path: a.path, namespace: "unused" }));
    b.onLoad({ filter: /.*/, namespace: "unused" }, () => ({ contents: "module.exports = {};", loader: "js" }));
  },
};

const result = await build({
  entryPoints: [path.join(here, "diff.js"), path.join(here, "file.js")],
  outdir: out,
  bundle: true,
  splitting: true,
  format: "esm",
  minify: true,
  target: "es2022",
  chunkNames: "[name]-[hash]",
  legalComments: "none",
  metafile: true,
  plugins: [trim],
});

// Licenses of everything that ended up in the bundle.
const packages = new Set();
for (const input of Object.values(result.metafile.outputs).flatMap((o) => Object.entries(o.inputs))) {
  const m = input[1].bytesInOutput > 0 && input[0].match(/node_modules\/((?:@[^/]+\/)?[^/]+)\//);
  if (m) packages.add(m[1]);
}
let text = "";
for (const name of [...packages].sort()) {
  const dir = path.join(here, "node_modules", name);
  const info = JSON.parse(await readFile(path.join(dir, "package.json"), "utf8"));
  text += `${name} ${info.version} (${info.license})\n\n`;
  for (const f of (await readdir(dir)).filter((f) => /^(licen[cs]e|notice)/i.test(f)).sort()) {
    text += (await readFile(path.join(dir, f), "utf8")).trim() + "\n\n";
  }
  text += "-".repeat(72) + "\n\n";
}
await writeFile(path.join(out, "LICENSES.txt"), text);
