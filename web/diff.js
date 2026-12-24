// Draws the diffs of a pull request. The page already contains each patch as
// text and each comment thread as HTML, so it also works without this script.
import { FileDiff, getFiletypeFromFileName, processFile } from "@pierre/diffs";
import { bundledLanguages } from "./langs.js";
import { pageBackground } from "./look.js";

const sideOf = { old: "deletions", new: "additions" };

function pickLanguage(name) {
  const lang = getFiletypeFromFileName(name);
  return Object.hasOwn(bundledLanguages, lang) ? lang : "text";
}

function commentForm(file, range, done) {
  const details = file.querySelector("details[data-comment]").cloneNode(true);
  const form = details.querySelector("form");
  // A selection that crosses sides has no single place in a file.
  const endSide = range.endSide ?? range.side ?? "additions";
  const start = (range.side ?? endSide) === endSide ? range.start : range.end;
  form.elements.side.value = endSide === "deletions" ? "old" : "new";
  form.elements.start.value = Math.min(start, range.end);
  form.elements.end.value = Math.max(start, range.end);
  const cancel = document.createElement("button");
  cancel.type = "button";
  cancel.textContent = "Cancel";
  cancel.addEventListener("click", done);
  form.append(cancel);
  return { form, side: endSide, line: Math.max(start, range.end) };
}

function draw(file) {
  if (file.classList.contains("is-folded") || file.dataset.drawn) return;
  file.dataset.drawn = "1";
  const pre = file.querySelector("pre[data-patch]");
  const fileDiff = pre && processFile(pre.textContent, { isGitDiff: true });
  if (!fileDiff || fileDiff.hunks.length === 0) return;
  fileDiff.lang = pickLanguage(file.dataset.name);

  const threads = [...file.querySelectorAll("[data-thread][data-line]")].map((node) => ({
    side: sideOf[node.dataset.side],
    lineNumber: Number(node.dataset.line),
    metadata: { node },
  }));
  let open = null;
  const annotations = () => (open ? [...threads, open] : [...threads]);

  const canComment = file.querySelector("details[data-comment]") !== null;
  const view = new FileDiff({
    unsafeCSS: pageBackground,
    diffStyle: "unified",
    disableFileHeader: true,
    overflow: "wrap",
    preferredHighlighter: "shiki-js",
    renderAnnotation: (a) => a.metadata.node,
    // The first drawing waits for the highlighter. Until then the text stays.
    onPostRender: (node) => {
      if (node.shadowRoot?.querySelector("[data-code]")) pre.hidden = true;
    },
    enableGutterUtility: canComment,
    lineHoverHighlight: canComment ? "number" : "disabled",
    onGutterUtilityClick: canComment
      ? (range) => {
          const close = () => {
            open = null;
            view.setSelectedLines(null);
            view.setLineAnnotations(annotations());
            view.rerender();
          };
          const { form, side, line } = commentForm(file, range, close);
          open = { side, lineNumber: line, metadata: { node: form } };
          view.setLineAnnotations(annotations());
          view.rerender();
          form.elements.body.focus();
        }
      : undefined,
  });
  const box = document.createElement("div");
  pre.before(box);
  try {
    view.render({ fileDiff, containerWrapper: box, lineAnnotations: annotations() });
  } catch (err) {
    console.error(err);
    box.remove();
    pre.hidden = false;
  }
}

// Large pull requests stay quick: a file is drawn when it comes near the screen.
const seen = new IntersectionObserver(
  (entries) => {
    for (const e of entries) {
      if (!e.isIntersecting) continue;
      seen.unobserve(e.target);
      draw(e.target);
    }
  },
  { rootMargin: "800px" },
);
for (const file of document.querySelectorAll("[data-file]")) seen.observe(file);

// Files that were read are ticked off and fold up.
function showViewed(file, on) {
  file.querySelector(".viewed-tick").setAttribute("aria-checked", on);
  file.querySelector("form[data-viewed]").elements.on.value = on ? "" : "1";
  fold(file, on);
  file.querySelector("[data-fold]").hidden = !on;
  const n = document.querySelectorAll('.viewed-tick[aria-checked="true"]').length;
  document.querySelector("[data-viewed-count]").textContent = n;
  document.querySelector("[data-viewed-bar]").value = n;
  file.dispatchEvent(new CustomEvent("viewed", { bubbles: true }));
}
function fold(file, on) {
  file.classList.toggle("is-folded", on);
  file.querySelector("[data-fold]").setAttribute("aria-expanded", !on);
  if (!on) draw(file);
}
for (const form of document.querySelectorAll("form[data-viewed]")) {
  const file = form.closest("[data-file]");
  const button = file.querySelector("[data-fold]");
  const isViewed = () => form.querySelector(".viewed-tick").getAttribute("aria-checked") === "true";
  button.hidden = !isViewed();
  button.setAttribute("aria-expanded", !isViewed());
  button.addEventListener("click", () => fold(file, !file.classList.contains("is-folded")));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (form.dataset.busy) return;
    form.dataset.busy = "1";
    const on = !isViewed();
    const body = new URLSearchParams(new FormData(form));
    showViewed(file, on);
    // It answers with the way back to this page, which is already here.
    const res = await fetch(form.action, { method: "POST", body, redirect: "manual" }).catch(() => null);
    delete form.dataset.busy;
    if (res?.type !== "opaqueredirect") showViewed(file, !on);
  });
}

for (const form of document.querySelectorAll("form[data-picker]")) {
  form.querySelector("button").hidden = true;
  form.addEventListener("change", () => {
    const { rev, from } = form.elements;
    if (Number(from.value) >= Number(rev.value)) from.value = "0"; // only older ones compare
    form.submit();
  });
}

if (document.querySelector("[data-tree]")) import("./tree.js");
