// Copy buttons: data-copy names the element whose text is copied.
document.addEventListener("click", e => {
  const b = e.target.closest("[data-copy]");
  if (!b) return;
  const el = document.getElementById(b.dataset.copy);
  if (el && navigator.clipboard) navigator.clipboard.writeText(el.textContent).then(() => { b.textContent = "Copied"; });
});
