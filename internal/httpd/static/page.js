// Small comforts. Every page also works without them.
document.addEventListener("click", (e) => {
  for (const menu of document.querySelectorAll("details.menu[open]")) {
    if (!menu.contains(e.target)) menu.open = false;
  }
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  for (const menu of document.querySelectorAll("details.menu[open]")) {
    menu.open = false;
    menu.querySelector("summary").focus();
  }
});

if (navigator.clipboard) {
  for (const button of document.querySelectorAll("[data-copy]")) {
    button.hidden = false;
    button.addEventListener("click", async () => {
      await navigator.clipboard.writeText(button.parentElement.querySelector("input").value);
      button.classList.add("is-done");
      setTimeout(() => button.classList.remove("is-done"), 1200);
    });
  }
}

// Each file is its own page, so keep the file list where it was.
const files = document.querySelector("[data-files]");
if (files) {
  const key = "files " + files.dataset.files;
  files.scrollTop = Number(sessionStorage.getItem(key));
  const current = files.querySelector("[aria-current]");
  if (current) {
    const at = current.getBoundingClientRect();
    const box = files.getBoundingClientRect();
    if (at.top < box.top || at.bottom > box.bottom) current.scrollIntoView({ block: "center" });
  }
  addEventListener("pagehide", () => sessionStorage.setItem(key, files.scrollTop));
}
