// Colors the code of a single file. The page already contains it as text.
import { File, getFiletypeFromFileName } from "@pierre/diffs";
import { bundledLanguages } from "./langs.js";
import { pageBackground } from "./look.js";

const box = document.querySelector("[data-source]");
const plain = [...box.children];
const name = box.dataset.source;
const lang = getFiletypeFromFileName(name);

if (Object.hasOwn(bundledLanguages, lang)) {
  try {
    const view = new File({
      disableFileHeader: true,
      overflow: "scroll",
      unsafeCSS: pageBackground,
      preferredHighlighter: "shiki-js",
      // The first drawing waits for the highlighter. Until then the text stays.
      onPostRender: (node) => {
        if (node.shadowRoot?.querySelector("[data-code]")) for (const p of plain) p.hidden = true;
      },
    });
    view.render({ file: { name, contents: box.querySelector(".text").textContent.replace(/\n$/, ""), lang }, containerWrapper: box });
  } catch (err) {
    console.error(err);
    for (const p of plain) p.hidden = false;
  }
}
