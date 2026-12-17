// The site's words in the page's language (i18n.go). zh-TW.json is the one
// table, keyed by the English text; a text that is not in it stays English.
// The page's <html lang> says which language the server chose.

export const lang = document.documentElement.lang === "zh-TW" ? "zh-TW" : "en";
const table = lang === "zh-TW"
  ? await fetch(`/web/zh-TW.json${new URL(import.meta.url).search}`).then((r) => r.json()).catch(() => ({}))
  : {};

// locale formats dates: Chinese, or the browser's own for English.
export const locale = lang === "zh-TW" ? "zh-TW" : undefined;

// siteText is whether a text a page draws is the site's own: a sentence or a word
// with a capital. One lower-case word is a name a person chose, such as a
// machine called project, and is never translated.
export const siteText = (text) => /[A-Z ]/.test(text);

// t is text in the page's language; {name} in it takes vars.name.
export function t(text, vars) {
  const s = Object.hasOwn(table, text) ? table[text] : text;
  return vars ? s.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m)) : s;
}

// The link to the other language keeps the address, so a project stays chosen.
for (const a of document.querySelectorAll("a[data-lang]")) {
  const u = new URL(location.href);
  u.searchParams.set("lang", a.dataset.lang);
  a.href = u.pathname + u.search;
}
