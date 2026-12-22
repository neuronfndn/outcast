// Shows the changed files as a tree. Choosing one jumps to its diff.
import { FileTree } from "@pierre/trees";

const lists = document.querySelector("[data-tree]");
const files = new Map([...document.querySelectorAll("[data-file]")].map((f) => [f.dataset.name, f]));

function jump(path) {
  const file = files.get(path);
  if (!file) return;
  file.scrollIntoView({ block: "start" });
  file.focus({ preventScroll: true });
}

try {
  let chosen = null;
  const tree = new FileTree({
    paths: [...files.keys()],
    initialExpansion: "open",
    flattenEmptyDirectories: true,
    stickyFolders: true,
    search: files.size > 10,
    gitStatus: [...files].map(([path, f]) => ({ path, status: f.dataset.status })),
    onSelectionChange: (paths) => {
      chosen = paths.at(-1) ?? null;
      if (chosen !== null) jump(chosen);
    },
  });
  lists.hidden = false;
  tree.render({ containerWrapper: lists });
  // Choosing the selected file again changes nothing, but should still jump.
  let before = null;
  lists.addEventListener("pointerdown", () => (before = chosen), true);
  lists.addEventListener("click", () => {
    if (chosen !== null && chosen === before) jump(chosen);
  });
} catch (err) {
  // For example when a file was replaced by a folder of the same name.
  console.error(err);
  lists.remove();
}
