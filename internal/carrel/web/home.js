// The home page's Install menu: copy a prompt, close on Escape or a click
// outside. The links in the menu work without this script.

for (const button of document.querySelectorAll("[data-copy]")) {
  button.addEventListener("click", async () => {
    const hint = button.querySelector(".hint");
    try {
      await navigator.clipboard.writeText(button.dataset.copy);
      hint.textContent = "Copied";
    } catch {
      hint.textContent = "Copy failed";
    }
    setTimeout(() => (hint.textContent = ""), 2000);
  });
}

const menus = () => document.querySelectorAll("details.menu[open]");
document.addEventListener("click", (e) => {
  for (const d of menus()) if (!d.contains(e.target)) d.open = false;
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "Escape") return;
  for (const d of menus()) {
    d.open = false;
    d.querySelector("summary").focus();
  }
});
