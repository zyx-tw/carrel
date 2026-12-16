// The documentation pages: copy buttons, results while typing, and the old
// addresses of headings that moved. Every page reads the same without it.

const copy = async (button, text) => {
  const label = button.querySelector(".label");
  const was = label.textContent;
  try {
    await navigator.clipboard.writeText(await text());
    label.textContent = "Copied";
  } catch {
    label.textContent = "Copy failed";
  }
  setTimeout(() => (label.textContent = was), 2000);
};

for (const pre of document.querySelectorAll(".page-text pre")) {
  const box = document.createElement("div");
  box.className = "code";
  const button = document.createElement("button");
  button.type = "button";
  button.className = "cornerlink";
  button.innerHTML = '<span class="label">Copy</span>';
  button.addEventListener("click", () => copy(button, () => pre.textContent.replace(/\n$/, "")));
  pre.replaceWith(box);
  box.append(pre, button);
}

for (const button of document.querySelectorAll("[data-copy-page]")) {
  button.hidden = false;
  button.addEventListener("click", () => copy(button, async () => {
    const r = await fetch(button.dataset.copyPage);
    if (!r.ok) throw new Error(r.status);
    return r.text();
  }));
}

// A browser keeps the fragment to itself, so the page that had the heading
// sends the reader on.
const moved = location.hash && document.getElementById(decodeURIComponent(location.hash.slice(1)))?.querySelector("a[data-moved]");
if (moved) location.replace(moved.href);

// Older browsers cannot show a closed details on a wide screen.
const side = document.querySelector(".docs-side");
if (matchMedia("(width >= 56rem)").matches && !CSS.supports("selector(::details-content)")) side.open = true;
const here = side.querySelector('[aria-current="page"]');
if (here && here.offsetTop > side.clientHeight) side.scrollTop = here.offsetTop - side.clientHeight / 2;

const form = document.querySelector(".docs-search");
const field = form.querySelector("input");
const list = form.querySelector(".window");
let asked = 0;
let timer;
const close = () => (list.hidden = true);
const show = (results) => {
  list.replaceChildren(...results.slice(0, 8).map((hit) => {
    const item = document.createElement("a");
    item.className = "item";
    item.href = hit.url;
    const name = document.createElement("span");
    name.className = "name";
    name.textContent = hit.heading ? `${hit.title}: ${hit.heading}` : hit.title;
    const text = document.createElement("span");
    text.className = "sub";
    text.textContent = hit.excerpt;
    item.append(name, text);
    return item;
  }));
  if (!results.length) {
    const none = document.createElement("p");
    none.className = "label";
    none.textContent = "No page has every word";
    list.append(none);
  }
  list.hidden = false;
};
field.addEventListener("input", () => {
  clearTimeout(timer);
  const q = field.value.trim();
  const turn = ++asked;
  if (!q) return close();
  timer = setTimeout(async () => {
    const r = await fetch(`/docs/search?q=${encodeURIComponent(q)}`, { headers: { Accept: "application/json" } }).catch(() => null);
    if (r?.ok && turn === asked) show((await r.json()).results);
  }, 150);
});
form.addEventListener("keydown", (e) => {
  if (e.isComposing || e.keyCode === 229) return;
  if (e.key === "Escape") return close();
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  const items = [field, ...list.querySelectorAll(".item")];
  if (list.hidden || items.length < 2) return;
  e.preventDefault();
  const at = items.indexOf(document.activeElement);
  items[(at + (e.key === "ArrowDown" ? 1 : -1) + items.length) % items.length].focus();
});
document.addEventListener("click", (e) => {
  if (!form.contains(e.target)) close();
});
document.addEventListener("keydown", (e) => {
  if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey || e.target.closest?.("input, textarea, [contenteditable]")) return;
  e.preventDefault();
  side.open = true;
  field.focus();
});
