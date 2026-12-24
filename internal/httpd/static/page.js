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
for (const button of document.querySelectorAll(".menu-body [popovertarget]")) {
  button.addEventListener("click", () => (button.closest("details").open = false));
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
      const from = button.parentElement.querySelector("input, pre");
      await navigator.clipboard.writeText(from.value ?? from.textContent.trim());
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

// On a phone the menu scrolls sideways, and the open page may be out of sight.
document.querySelector(".settings-nav [aria-current]")?.scrollIntoView({ block: "nearest", inline: "center" });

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

// The greeting fits the time of day where the visitor is.
document.cookie = `tz=${-new Date().getTimezoneOffset()}; path=/; max-age=31536000; samesite=lax`;

// Says which file was chosen, and shows a picture cut the way the server will.
for (const input of document.querySelectorAll(".drop input")) {
  const drop = input.closest(".drop");
  const name = drop.querySelector("[data-drop-name]");
  const canvas = drop.querySelector("canvas");
  const ask = name.textContent;
  for (const type of ["dragenter", "dragleave", "drop"]) {
    input.addEventListener(type, () => drop.classList.toggle("is-over", type === "dragenter"));
  }
  input.addEventListener("change", async () => {
    const file = input.files[0];
    name.textContent = file ? [...input.files].map((f) => f.name).join(", ") : ask;
    if (!canvas) return;
    canvas.hidden = true;
    if (!file) return;
    const image = await createImageBitmap(file, { imageOrientation: "from-image" }).catch(() => null);
    if (name.textContent !== file.name) return; // another one was chosen meanwhile
    if (!image) {
      name.textContent = "This file does not look like a picture";
      return;
    }
    const side = Math.min(image.width, image.height);
    const to = canvas.getContext("2d");
    to.clearRect(0, 0, canvas.width, canvas.height);
    to.drawImage(image, (image.width - side) / 2, (image.height - side) / 2, side, side, 0, 0, canvas.width, canvas.height);
    canvas.hidden = false;
  });
}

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

// Rows of affected things: add, remove, and an example for each kind.
for (const box of document.querySelectorAll("[data-products]")) {
  const add = box.querySelector(":scope > button");
  const rows = () => box.querySelectorAll(".product");
  const blank = [...rows()].at(-1);
  const fresh = blank.cloneNode(true);
  const setUp = (row) => {
    const kind = row.querySelector("select");
    const example = () => (row.querySelector("[name=package]").placeholder = kind.selectedOptions[0]?.dataset.example ?? "");
    kind.addEventListener("change", example);
    row.querySelector(".product-remove").addEventListener("click", () => {
      row.remove();
      if (!rows().length) more();
      count();
    });
    example();
  };
  const count = () => {
    const list = rows();
    for (const r of list) r.querySelector(".product-remove").hidden = list.length < 2;
  };
  const more = () => {
    const row = fresh.cloneNode(true);
    add.before(row);
    setUp(row);
    return row;
  };
  if (rows().length > 1) blank.remove();
  rows().forEach(setUp);
  count();
  add.hidden = false;
  add.addEventListener("click", () => {
    more().querySelector("select").focus();
    count();
  });
}

// Linking an account opens in its button, which grows until it fills the window.
for (const link of document.querySelectorAll("[data-grow]")) {
  link.addEventListener("click", (e) => {
    if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
    e.preventDefault();
    if (document.querySelector(".grow")) return;
    const at = link.getBoundingClientRect();
    const grow = document.createElement("div");
    grow.className = "grow";
    for (const [name, value] of [["x", at.left], ["y", at.top], ["w", at.width], ["h", at.height]]) grow.style.setProperty("--" + name, value + "px");
    const dark = matchMedia("(prefers-color-scheme: dark)").matches;
    grow.style.setProperty("--from", dark ? "#1c1c1c" : "#d8d8d8"); // about the colour of the button
    document.documentElement.classList.add("is-growing");
    document.body.append(grow);
    setTimeout(() => (location.href = link.href), 650);
  });
}

// The servers of an account can take a few seconds.
const looking = document.querySelector("[data-looking]");
if (looking) {
  const button = looking.querySelector("button");
  const label = button.textContent;
  looking.addEventListener("submit", () => {
    button.disabled = true;
    button.textContent = looking.dataset.looking;
  });
  addEventListener("pageshow", () => {
    button.disabled = false;
    button.textContent = label;
  });
}
// Someone who goes back finds the button small again.
addEventListener("pageshow", () => {
  document.documentElement.classList.remove("is-growing");
  document.querySelector(".grow")?.remove();
});

// The last step of linking an account happens while its page is open.
const finish = document.querySelector("[data-finish]");
if (finish) {
  const box = finish.closest(".link-body");
  const wait = (ms) => new Promise((done) => setTimeout(done, ms));
  const sent = new URLSearchParams(new FormData(finish));
  history.replaceState(null, "", "/-/connect"); // the answer in the address works only once
  Promise.all([fetch(finish.action, { method: "POST", body: sent }).then((res) => res.text()), wait(1100)])
    .then(async ([text]) => {
      const page = new DOMParser().parseFromString(text, "text/html");
      const next = page.querySelector(".link-body");
      if (!next) throw new Error("not the page that was expected");
      box.classList.add("is-leaving");
      await wait(250);
      // The person stays where they are, only the words around them change.
      next.querySelector(".link-person")?.replaceWith(box.querySelector(".link-person"));
      box.replaceChildren(...next.childNodes);
      box.classList.replace("is-leaving", "is-next");
      document.title = page.title;
    })
    .catch(() => location.reload());
}
