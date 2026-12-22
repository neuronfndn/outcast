// Small comforts. Every page also works without them.
document.addEventListener("click", (e) => {
  for (const menu of document.querySelectorAll("details.menu[open]")) {
    if (!menu.contains(e.target)) menu.open = false;
  }
});
// A choice in a menu closes it, but not while someone moves with the arrow keys.
for (const label of document.querySelectorAll(".menu-body label")) {
  label.addEventListener("click", (e) => {
    if (e.detail > 0) label.closest("details").open = false;
  });
}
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
      f.type === "radio" || f.type === "checkbox" ? f.checked !== f.defaultChecked : f.name && f.value !== f.defaultValue,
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

// Remembers whether the sidebar is open: on the front page, and on all others.
const keep = (name, value) => { document.cookie = `${name}=${value}; path=/; max-age=31536000; samesite=lax`; };
const side = document.querySelector("[data-side]");
side?.addEventListener("change", () => keep(side.dataset.side, side.checked ? 1 : 0));
// The greeting fits the time of day where the visitor is.
keep("tz", -new Date().getTimezoneOffset());

// Phone photos are large, so scale a chosen picture down before sending it.
for (const input of document.querySelectorAll("[data-shrink]")) {
  input.addEventListener("change", async () => {
    const file = input.files[0];
    if (!file || file.size < 500_000) return;
    try {
      const image = await createImageBitmap(file, { imageOrientation: "from-image" });
      const scale = Math.min(1, 1024 / Math.min(image.width, image.height));
      const canvas = document.createElement("canvas");
      canvas.width = Math.round(image.width * scale);
      canvas.height = Math.round(image.height * scale);
      canvas.getContext("2d").drawImage(image, 0, 0, canvas.width, canvas.height);
      const type = file.type === "image/jpeg" ? "image/jpeg" : "image/png";
      const blob = await new Promise((done) => canvas.toBlob(done, type, 0.9));
      if (!blob || blob.size >= file.size || input.files[0] !== file) return;
      const list = new DataTransfer();
      list.items.add(new File([blob], "picture", { type }));
      input.files = list.files;
    } catch {
      // Send the file as it is; the server says what is wrong with it.
    }
  });
}

// Shows the CVSS score while someone answers. The server does the math.
for (const box of document.querySelectorAll("[data-rate]")) {
  const out = box.querySelector("output");
  let last = 0;
  const update = async () => {
    const q = new URLSearchParams();
    for (const f of box.querySelectorAll("input, select")) if (f.type !== "radio" || f.checked) q.set(f.name, f.value);
    const mine = ++last;
    const picks = [...box.querySelectorAll('[data-by="cvss"] select')];
    const open = picks.filter((f) => !f.value).length;
    let text = "";
    if (q.get("rate") === "cvss" && open > 0) {
      if (open < picks.length) text = open === 1 ? "1 question left" : open + " questions left";
    } else if (q.get("rate") !== "hand") {
      const res = await fetch("/-/cvss?" + q).catch(() => null);
      if (res?.ok) text = await res.text();
    }
    if (mine === last) out.textContent = text;
  };
  box.addEventListener("change", update);
  addEventListener("pageshow", update);
}
