// Copy buttons: data-copy names the element whose text is copied.
document.addEventListener("click", e => {
  const b = e.target.closest("[data-copy],[data-copy-value]");
  if (!b) return;
  const el = document.getElementById(b.dataset.copy || b.dataset.copyValue);
  const text = el && (b.dataset.copyValue ? el.value : el.textContent);
  if (text && navigator.clipboard) navigator.clipboard.writeText(text).then(() => { b.textContent = "Copied"; });
});

// While a pairing code is shown, check every two seconds whether a phone used it.
const pairing = document.querySelector("[data-pair]");
if (pairing) {
  const status = pairing.querySelector("[data-pair-status]");
  const tick = async () => {
    try {
      const r = await fetch("/settings/pair/" + pairing.dataset.pair, { headers: { Accept: "application/json" } });
      const s = await r.json();
      if (s.status === "paired") { location.href = "/settings?ok=" + encodeURIComponent(s.device + " is paired.") + "#phones"; return; }
      if (s.status === "expired") { status.textContent = "This code expired. Show a new one."; return; }
    } catch (e) { /* try again */ }
    setTimeout(tick, 2000);
  };
  setTimeout(tick, 2000);
}
