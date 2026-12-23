// Drives the passkey forms. Each form names its endpoints in data attributes.
"use strict";

async function post(url, body) {
  const res = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || "Something went wrong.");
  return data;
}

function showCodes(codes) {
  document.querySelector("[data-codes-list]").textContent = codes.join("\n");
  document.querySelector("[data-codes]").hidden = false;
  document.querySelector("h1").textContent = "Save your recovery codes";
  document.querySelector(".bar-end").remove(); // it still offers to sign in
}

for (const form of document.querySelectorAll("form[data-passkey]")) {
  const status = form.querySelector("[role=status]");
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const button = form.querySelector("button");
    const fields = Object.fromEntries(new FormData(form));
    status.textContent = "";
    button.disabled = true;
    try {
      if (!window.PublicKeyCredential) throw new Error("This browser does not support passkeys.");
      const base = form.dataset.passkey;
      const opts = (await post(base + "/begin", fields)).publicKey;
      const credential =
        form.dataset.mode === "create"
          ? await navigator.credentials.create({ publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(opts) })
          : await navigator.credentials.get({ publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(opts) });
      const done = await post(base + "/finish", { ...fields, credential: credential.toJSON() });
      if (done.codes) {
        form.hidden = true;
        showCodes(done.codes);
      } else {
        location.assign(done.next);
      }
    } catch (err) {
      status.textContent = err.name === "NotAllowedError" ? "The passkey prompt was closed or timed out." : err.message;
    } finally {
      button.disabled = false;
    }
  });
}
