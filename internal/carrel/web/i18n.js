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

// label is how a form names an argument, and how a refusal names the field
// it is about: proto is Protocol, memory_mb is Memory (MiB). Every label a
// tool's argument gets is in zh-TW.json (i18n_test.go reads words here).
const words = { api_url: "API URL", proto: "Protocol", sub: "Subdomain", cidr: "Address range (CIDR)", guest: "VMID on the source", happened: "What happened", disk_serial: "Serial of the disk to erase", groups: "Groups", vip: "Virtual IP", hours: "Hours it works", public_key: "WireGuard public key", from_tenant: "From account or project", from_machine: "From machine", name: "Name", proxied: "Through Cloudflare", address: "Public IP", runcmd: "Commands at first boot" };
const acronyms = /\b(id|ip|ips|ssh|url|cpu|vcpu|dhcp|mtu|iso|gpu|vpn|vip|nic|ca|os|sha256|vmid|ipv6|tpm|bios|uefi)\b/gi;
const cased = { ips: "IPs", vcpu: "vCPU", ipv6: "IPv6" };
export const capital = (s) => (s ? (String(s)[0].toUpperCase() + String(s).slice(1).replaceAll("_", " ")).replace(acronyms, (w) => cased[w.toLowerCase()] || w.toUpperCase()) : "");
export const label = (name) => words[name] || capital(name).replace(/ gb$/, " (GiB)").replace(/ mb$/, " (MiB)");

// The link to the other language keeps the address, so a project stays chosen.
for (const a of document.querySelectorAll("a[data-lang]")) {
  const u = new URL(location.href);
  u.searchParams.set("lang", a.dataset.lang);
  a.href = u.pathname + u.search;
}
