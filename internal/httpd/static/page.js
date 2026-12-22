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

// A save button is only live when there is something to save.
for (const form of document.querySelectorAll("form[data-dirty]")) {
  const button = form.querySelector("button");
  const update = () => {
    button.disabled = ![...form.elements].some((f) =>
      f.type === "radio" ? f.checked !== f.defaultChecked : f.name && f.value !== f.defaultValue,
    );
  };
  form.addEventListener("input", update);
  addEventListener("pageshow", update);
}

// Marks the section being read in a settings menu.
const spy = document.querySelector("[data-spy]");
if (spy) {
  const links = [...spy.querySelectorAll("a")];
  const sections = links.map((a) => document.getElementById(a.hash.slice(1)));
  const mark = (i) => links.forEach((a, n) => (n === i ? a.setAttribute("aria-current", "true") : a.removeAttribute("aria-current")));
  const update = () => {
    let i = sections.findLastIndex((s) => s.getBoundingClientRect().top < 140);
    if (innerHeight + scrollY >= document.documentElement.scrollHeight - 2 && scrollY > 0) {
      // The last sections cannot reach the top, so follow the address there.
      const asked = links.findIndex((a) => a.hash === location.hash);
      i = asked > i ? asked : links.length - 1;
    }
    mark(Math.max(i, 0));
  };
  addEventListener("scroll", update, { passive: true });
  addEventListener("hashchange", update);
  update();
}

// On a phone the tabs scroll sideways: start with the current one in view.
const tabs = document.querySelector(".tabs");
const tab = tabs?.querySelector("[aria-current]");
if (tab) tabs.scrollLeft = tab.offsetLeft - tabs.offsetLeft - (tabs.clientWidth - tab.offsetWidth) / 2;
