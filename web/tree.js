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
  const status = () => [...files].map(([path, f]) => ({ path, status: f.dataset.status }));
  const tree = new FileTree({
    paths: [...files.keys()],
    initialExpansion: "open",
    flattenEmptyDirectories: true,
    stickyFolders: true,
    search: files.size > 10,
    gitStatus: status(),
    // A tick for files that were read, or a dot for those with comments.
    renderRowDecoration: ({ item }) => {
      const file = files.get(item.path);
      if (file?.querySelector('.viewed-tick[aria-checked="true"]')) return { text: "✓", title: "Viewed" };
      if (file?.querySelector("[data-thread]")) return { text: "", title: "Has comments", parts: [{ text: "●", color: "var(--blue)" }] };
      return null;
    },
    onSelectionChange: (paths) => {
      chosen = paths.at(-1) ?? null;
      if (chosen !== null) jump(chosen);
    },
  });
  lists.hidden = false;
  tree.render({ containerWrapper: lists });
  document.addEventListener("viewed", () => {
    tree.setGitStatus([]); // the same status again would not draw the ticks
    tree.setGitStatus(status());
  });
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
