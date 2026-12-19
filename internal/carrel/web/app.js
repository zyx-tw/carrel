// The site's own pages. Every button calls a tool through POST /v1/tools/<name>,
// the same tools a member's agent calls on /mcp. Nothing here talks to any
// other API. Text from the server is always set as text, never as HTML.

const { t, lang, locale, siteText, label } = await import(`/web/i18n.js${new URL(import.meta.url).search}`);

// The console's pages have a sidebar beside the page itself.
const app = document.querySelector("main > .page") || document.getElementById("app");

// tenant is the project the page works in, from the address; none is the
// person's own. to keeps it in a link.
const tenant = /^\/admin(\/|$)/.test(location.pathname) ? null : new URLSearchParams(location.search).get("tenant");
const to = (path, slug = tenant) => (slug ? `${path}?tenant=${encodeURIComponent(slug)}` : path);

// tools is what the account may run (GET /v1/tools), by name. It is kept for
// the tab, so the sidebar is there at once on the next page.
const tools = { all: new Map() };
const keep = `tools ${new URL(import.meta.url).search} ${document.body.dataset.user}`;
try { tools.all = new Map(JSON.parse(sessionStorage.getItem(keep) || "[]").map((t) => [t.name, t])); } catch { /* ask again */ }
tools.ready = noSidebar() ? Promise.resolve() : fetch("/v1/tools", { credentials: "same-origin" }).then(async (r) => {
  if (r.status === 401) signIn();
  if (!r.ok) throw new Error(t("The site's actions did not load (HTTP {status})", { status: r.status }));
  const list = (await r.json()).tools;
  tools.all = new Map(list.map((t) => [t.name, t]));
  try { sessionStorage.setItem(keep, JSON.stringify(list)); } catch { /* full or blocked */ }
});
function noSidebar() { return !document.querySelector("main > .side"); }

// signIn starts a sign-in that comes back to this page (#1934).
function signIn() { location.href = `/signin?next=${encodeURIComponent(location.pathname + location.search)}`; }

// call runs one tool with the session cookie. A missing or ended session
// signs in again and comes back here.
async function call(name, args = {}) {
  if (tenant && !("tenant" in args)) {
    if (!tools.all.size) await tools.ready;
    if (tools.all.get(name)?.inputSchema?.properties?.tenant) args = { ...args, tenant };
  }
  const r = await fetch(`/v1/tools/${name}`, {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(args),
  });
  if (r.status === 401) {
    signIn();
    throw new Error("Logged out");
  }
  const body = await r.json().catch(() => ({ ok: false, error: { message: `HTTP ${r.status}` } }));
  // The id is what a person quotes to an admin (error_get finds it).
  if (!body.ok) throw problem(body.error, r.headers.get("X-Request-Id"));
  return body;
}

// Problem is a failure a page shows: why, in the page's language, and apart
// from it the id a person quotes to an admin (#1923).
class Problem extends Error {
  constructor(message, id, field, error) {
    super(message);
    this.id = id;
    this.field = field;
    this.error = error;
  }
}
function problem(e = {}, id) {
  return new Problem(why(e), e.error_id || id, e.field, e);
}

// why says what was wrong with an argument and what is allowed, from the
// field, rule and limits the site names (arg_errors.go). A refusal with a
// template says it with its params (refusals.go, #1946); any other failure
// is its message.
const rules = {
  min_length: "{field} needs at least {min} characters; it has {got}.",
  max_length: "{field} takes at most {max} characters; it has {got}.",
  minimum: "{field} must be at least {min}.",
  maximum: "{field} must be at most {max}.",
  required: "{field} is required.",
  unknown: "{field} is not an argument here.",
  enum: "{field} must be one of: {allowed}.",
  type: "{field} has the wrong kind of value.",
  pattern: "{field} does not have the allowed form.",
  min_items: "{field} needs at least {min} entries; it has {got}.",
  max_items: "{field} takes at most {max} entries; it has {got}.",
  unique: "{field} lists the same entry twice.",
  format: "{field} is not valid.",
};
const listed = (words) => words.map((w) => t(w)).join(lang === "zh-TW" ? "、" : ", ");
const ended = (s) => (/[.。!?！？]$/.test(s) ? s : `${s}.`);
function why(e) {
  const message = e.message || t("The request failed");
  if (e.template) return ended(t(e.template, parts(e)));
  if (!e.field || !rules[e.rule]) return t(message) !== message ? t(message) : t(message.replace(/\.?$/, "."));
  const field = fieldName(e.field);
  if (e.rule === "pattern" && e.chars) {
    if (!e.first) return t(e.max ? "{field} takes only {chars}, at most {max} characters." : "{field} takes only {chars}.", { field, chars: listed(e.chars), max: e.max });
    return t("{field} takes only {chars}, starting with {first}, at most {max} characters.", { field, chars: listed(e.chars), first: listed(e.first), max: e.max });
  }
  return t(rules[e.rule], { field, min: e.min, max: e.max, got: e.got, allowed: (e.allowed || []).join(", ") });
}

// parts are a template's params as a page says them: the field by its label,
// a quota by its name and unit, a state, a kind or a reason in the page's
// language.
function parts(e) {
  const p = { ...e.params };
  if (e.field || p.field) p.field = fieldName(e.field || p.field);
  if (p.dimension) {
    const [div, unit] = unitOf(p.dimension);
    for (const k of ["used", "limit"]) if (typeof p[k] === "number") p[k] = `${num(p[k] / div)}${unit}`;
    p.dimension = t(quotaNames[p.dimension] || label(p.dimension).replace(/ \([GM]iB\)$/, ""));
  }
  for (const k of ["state", "kind"]) if (p[k] && lang === "zh-TW") p[k] = t(capital(p[k]));
  // A reason carrel words itself, such as why a site lacks a feature, is in
  // the table; a plugin's own stays as it came.
  if (typeof p.reason === "string" && lang === "zh-TW") p.reason = t(p.reason);
  return p;
}

// fieldName is how a form calls an argument, the label of its field:
// connections.0.port is Port.
function fieldName(path) {
  const name = String(path).split(".").filter((p) => !/^\d+$/.test(p)).pop() || path;
  return t(label(name));
}

// tell shows a failure in a form: why next to the field at fault, when the
// form has it, otherwise in status; the error id is a small line under it.
function tell(status, err, form = status.closest("form")) {
  for (const old of form?.querySelectorAll(".why") || []) old.remove();
  // data_disks.0.size_gb is in the field data_disks when the form has no
  // field of its own for it.
  const paths = String(err.field || "").split(".").map((_, i, all) => all.slice(0, all.length - i).join("."));
  const input = err.field && form && paths.map((p) => form.querySelector(`[name="${CSS.escape(p)}"]`)).find(Boolean);
  const note = h("span.sub.why.error", { role: "alert" }, err.message);
  if (input) {
    input.setAttribute("aria-invalid", "true");
    (input.closest(".field, label") || input).after(note);
    input.focus();
    input.addEventListener("input", () => { note.remove(); input.removeAttribute("aria-invalid"); }, { once: true });
  }
  status.replaceChildren(input ? "" : err.message, idLine(err.id));
}

// idLine is the error id, small, for a person to quote to an admin.
const idLine = (id) => (id ? h("span.errid", t("Error ID {id}", { id })) : "");

// The browser's own word for a field that is wrong is in the browser's
// language; every form says it in the page's language, with the limit.
document.addEventListener("invalid", (e) => {
  const el = e.target;
  if (!(el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement)) return;
  el.setCustomValidity("");
  const v = el.validity;
  const named = el.closest("label")?.querySelector("span")?.textContent || el.getAttribute("aria-label") || el.name;
  const field = named ? t(named) : t("This field");
  const say = v.valueMissing ? t(rules.required, { field })
    : v.tooShort ? t(rules.min_length, { field, min: el.minLength, got: [...el.value].length })
    : v.tooLong ? t(rules.max_length, { field, max: el.maxLength, got: [...el.value].length })
    : v.rangeUnderflow ? t(rules.minimum, { field, min: el.min })
    : v.rangeOverflow ? t(rules.maximum, { field, max: el.max })
    : "";
  if (say) el.setCustomValidity(say);
  el.addEventListener("input", () => el.setCustomValidity(""), { once: true });
}, true);

// h builds an element: h("div.row", {onclick}, child, "text", ...).
function h(tag, props, ...children) {
  const [name, ...classes] = tag.split(".");
  const el = document.createElement(name);
  if (classes.length) el.className = classes.join(" ");
  if (props && (typeof props !== "object" || props instanceof Node || Array.isArray(props))) {
    children.unshift(props);
    props = null;
  }
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    // CSP forbids style attributes; properties set through the CSSOM are allowed.
    else if (k === "style") Object.assign(el.style, v);
    // A label a person reads is in the page's language (i18n.js).
    else el.setAttribute(k, v === true ? "" : ["aria-label", "placeholder", "title"].includes(k) && siteText(String(v)) ? t(String(v)) : v);
  }
  for (const c of children.flat()) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(typeof c === "string" && siteText(c) ? t(c) : String(c)));
  }
  return el;
}

const gib = (mb) => Math.round((mb || 0) / 1024);
const size = (m) => `${m.cpu ?? m.vcpu ?? "?"} vCPU, ${gib(m.memory_mb)} GiB, ${m.disk_gb ?? "?"} GiB`;
const capital = (s) => (s ? s[0].toUpperCase() + s.slice(1).replaceAll("_", " ") : "");

// section is a titled group of the page: [TITLE] and an action on its right.
const section = (title, action, ...children) => h("section", h("h2.section-title", h("span.name", title), action || null), ...children);

// modal shows form in a dialog and puts it in slot. Cancel, Escape and a
// click on the backdrop close it; so does anything that replaces slot.
function modal(slot, title, form) {
  const dialog = h("dialog.modal", h("h2.title", title), form);
  // While what it runs is under way (aria-busy), it stays open.
  const held = () => dialog.getAttribute("aria-busy") === "true";
  dialog.addEventListener("close", () => { if (dialog.isConnected) slot.replaceChildren(); });
  dialog.addEventListener("cancel", (e) => { if (held()) e.preventDefault(); });
  dialog.addEventListener("click", (e) => { if (e.target === dialog && !held()) dialog.close(); });
  slot.replaceChildren(dialog);
  dialog.showModal();
  return dialog;
}

// ask asks before an action that cannot be undone (ui.zyx.tw confirm-dialog):
// the question, Cancel and the verb. Both lock while run works, so a second
// click cannot fire it twice; it closes when run ends and stays open with the
// reason when run fails.
function ask(slot, question, verb, pending, run) {
  const status = h("span.sub.status.error", { role: "status" });
  const cancel = h("button.btn.outline", { type: "button", onclick: () => dialog.close() }, "Cancel");
  const go = h("button.btn.destructive", { type: "button" }, verb);
  const dialog = modal(slot, question, h("div.confirm", status, h("div.actions", cancel, go)));
  dialog.dataset.slot = "confirm-dialog";
  go.addEventListener("click", async () => {
    dialog.setAttribute("aria-busy", "true");
    cancel.disabled = go.disabled = true;
    go.textContent = t(pending);
    status.textContent = "";
    try {
      await run();
      dialog.removeAttribute("aria-busy");
      dialog.close();
    } catch (e) {
      tell(status, e);
      dialog.removeAttribute("aria-busy");
      cancel.disabled = go.disabled = false;
      go.textContent = t(verb);
    }
  });
  return dialog;
}

// skeleton stands in for content on its way.
const skeleton = (lines = 3) => h("div.rows", { "aria-hidden": "true" }, Array.from({ length: lines }, () => h("div.skeleton.line")));

// later shows a skeleton, then what render makes of the promise's value, or
// the error with a retry. Each part of a page fills in on its own, so one slow
// call does not hold the rest.
function later(promise, render, lines = 3, title = "") {
  const slot = h("div", title ? section(title, null, skeleton(lines)) : skeleton(lines));
  promise.then(
    (v) => slot.replaceChildren(render(v)),
    (e) => slot.replaceChildren(title ? section(title, null, failed(e)) : failed(e)),
  );
  return slot;
}

// field is an input in its frame.
const field = (props, cls = "") => h(`span.field${cls}`, h("input", props));

// menu is a button that opens a list of actions (ui.zyx.tw dropdown menu).
// items: [label, onclick, danger?] or "-" for a separator.
function menu(label, items, end = true) {
  const d = h(end ? "details.menu.end" : "details.menu", h("summary.btn.ghost", label));
  d.append(h("div.window", { role: "menu", "aria-label": label }, items.filter(Boolean).map((it) => it === "-" ? h("hr") :
    h(it[2] ? "button.item.danger" : "button.item", { role: "menuitem", type: "button", onclick: () => { d.open = false; it[1](); } }, it[0]))));
  return d;
}
document.addEventListener("click", (e) => {
  for (const d of document.querySelectorAll("details.menu[open]")) if (!d.contains(e.target)) d.open = false;
});
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") for (const d of document.querySelectorAll("details.menu[open]")) d.open = false;
});

// empty is a list with no rows (ui.zyx.tw empty-state): the sentence, then
// the action that adds the first one, if any.
const empty = (...children) => h("div.empty", { "data-slot": "empty-state" }, ...children);

// dot is a state as a colored dot (ui.zyx.tw status-dot): kind is "" (running
// or done), "busy", "off" or "bad". The word goes beside it where it matters;
// a screen reader hears it from the dot.
const dot = (kind, word) => h(kind ? `span.dot.${kind}` : "span.dot", { "data-slot": "status-dot", role: "img", "aria-label": word || { busy: "Working", off: "Stopped", bad: "Failed" }[kind] || "Ready" });

// copyButton copies text (ui.zyx.tw copy-button): its label says Copied for
// 2 seconds, or that the browser refused, and a screen reader hears it.
function copyButton(text, cls = "btn.ghost") {
  const shown = h("span", { "aria-live": "polite" }, "Copy");
  let timer;
  const el = h(`button.${cls}`, { type: "button", "data-slot": "copy-button" }, shown);
  el.addEventListener("click", () => {
    const write = navigator.clipboard ? navigator.clipboard.writeText(text) : Promise.reject(new Error("no clipboard"));
    write.then(() => t("Copied"), () => t("Could not copy")).then((word) => {
      shown.textContent = word;
      el.dataset.copied = "";
      clearTimeout(timer);
      timer = setTimeout(() => { shown.textContent = t("Copy"); delete el.dataset.copied; }, 2000);
    });
  });
  return el;
}

// A machine's state as a word and a dot.
function state(m) {
  const s = m.power_state === "running" && m.state === "ready" ? "running" : m.state || m.power_state || "unknown";
  const word = { ready: "Running", running: "Running", stopped: "Stopped", paused: "Paused", frozen: "Frozen", deleted: "Deleted" }[s] || capital(s);
  const kind = ["ready", "running"].includes(s) ? "" : ["stopped", "frozen", "deleted"].includes(s) ? "off" : "busy";
  return { word, kind };
}

// What an unfinished operation is doing, in words.
const verbs = {
  machine_create: "Creating", machine_delete: "Deleting", machine_power: "Changing power of", machine_update: "Resizing",
  machine_freeze: "Freezing", machine_thaw: "Thawing", deployment_apply: "Deploying", domain_create: "Publishing", image_import: "Importing",
  snapshot_create: "Taking a snapshot of", snapshot_rollback: "Restoring a snapshot of", snapshot_delete: "Deleting a snapshot of",
};
function doing(op) {
  const target = op.target || "";
  return `${t(verbs[op.tool] || capital(op.tool))} ${target}`.trim();
}

// failed is a load that did not work (ui.zyx.tw error-state): the reason
// with its error id, which a person quotes to an admin, and the way out:
// Try again when retry is given, else action.
function failed(message, retry, action) {
  if (message instanceof Error) message = [message.message, idLine(message.id)];
  return h("div.rows", { "data-slot": "error-state", role: "alert" }, h("div.row", h("div.grow.error", message), retry ? h("button.btn.outline", { onclick: retry }, "Try again") : action || null));
}

// activity is the address of one operation on the Activity page.
function activity(id) {
  const u = new URL(to("/r/activity"), location.origin);
  u.searchParams.set("q", id);
  return u.pathname + u.search;
}

// progress is one operation while it runs (#1868): what it does, its state,
// how long it has run and a link to it on the Activity page. done follows it
// to its end and gives it back; a row that did not succeed stays, with the
// error.
function progress(op) {
  let mark = dot("busy");
  const said = h("div.sub");
  const el = h("div.banner", { role: "status" }, mark, h("div.grow", h("div.name", doing(op)), said), h("a.btn.ghost", { href: activity(op.id) }, "Activity"));
  // From when the site took it; a site clock ahead of this one reads 0.
  const took = (end = Date.now() / 1000) => {
    const s = Math.max(0, Math.round(end - (op.created_at || end)));
    return s < 60 ? t("{s} s", { s }) : t("{m} min {s} s", { m: Math.floor(s / 60), s: s % 60 });
  };
  const draw = () => (said.textContent = `${t(capital(op.state))}, ${took()}`);
  draw();
  const tick = setInterval(draw, 1000);
  const done = (async () => {
    while (!op.done) {
      const r = await call("operation_get", { operation_id: op.id, wait_seconds: 20 }).catch(() => null);
      op = r?.operations?.[0] || op;
      if (!r) await new Promise((ok) => setTimeout(ok, 5000));
    }
    clearInterval(tick);
    if (op.state === "succeeded") said.textContent = t("Done in {time}", { time: took(op.updated_at) });
    else {
      const was = mark;
      was.replaceWith(mark = dot(op.state === "cancelled" ? "off" : "bad", t(capital(op.state))));
      said.replaceChildren(`${t(capital(op.state))}: ${why(op.error || { message: "It did not finish" })}`, idLine(op.error?.error_id || op.id));
    }
    return op;
  })();
  return { el, done };
}

// ---- Overview: my machines, quota, operations in progress, the site ----

async function overview() {
  const actions = h("div.actions");
  const head = h("div.hero", h("div.head", h("h1.headline", "Machines"), actions));
  tools.ready.then(() => actions.replaceChildren(...pages.headActions(pages.page("/"), {}, overview).filter(Boolean)), () => {});
  const list = h("div", skeleton(4));
  const side = h("div.stack", section("Quota", null, skeleton(3)));
  const banners = h("div");
  const objects = h("div");
  app.replaceChildren(head, banners, h("div.grid", h("div.stack", h("section", list), objects), side));
  app.removeAttribute("aria-busy");
  let who, machines, ops;
  try {
    [who, machines, ops] = await Promise.all([call("whoami", { detail: "full" }), call("machine_list"), call("operation_list", { state: "unfinished" })]);
  } catch (e) {
    list.replaceChildren(failed(e, overview));
    return;
  }
  const own = who.tenants?.find((t) => t.slug === (tenant || who.default_tenant)) || who.tenants?.[0];
  const open = (ops.operations || []).filter((o) => !o.done);
  // A machine being created is a row of the list, which links to its stages;
  // other work is a progress row above it.
  const made = open.filter(creates);
  for (const op of made) progress(op).done.then(overview);
  banners.replaceChildren(...open.filter((op) => !creates(op)).map((op) => {
    const p = progress(op);
    p.done.then((o) => o.state === "succeeded" && overview());
    return p.el;
  }));
  const rows = machines.machines || [];
  const named = new Set(rows.map((m) => m.name));
  const row = (name, kind, details, word, labels = []) => h("a.row", { href: to(`/m/${encodeURIComponent(name)}`), ...pages?.sortable(name, details, word, labels) }, dot(kind, word), h("div.grow", h("div.name", name), h("div.sub", details)), h("span.sub", word));
  list.replaceChildren(rows.length || made.length
    ? (pages?.filterable || ((x) => x))(h("div.rows", made.filter((op) => !named.has(op.target)).map((op) => row(op.target, "busy", "", "Creating")), rows.map((m) => {
        const s = state(m);
        const labels = Object.entries(m.labels || {}).map(([k, v]) => `${k}=${v}`);
        return row(m.name, s.kind, [size(m), ...labels].join(", "), made.some((op) => op.target === m.name) ? "Creating" : s.word, labels);
      })))
    : firstSteps());
  side.replaceChildren(quota(own));
  call("plugin_object_list", own?.slug ? { tenant: own.slug } : {}).then((r) => objects.replaceChildren(pluginObjects(r.objects || [], own)), () => {});
}

// firstSteps is the Machines page with no machine: the next step instead of
// a bare "none". A dry run asks whether a creation would need a key (none
// saved, none on a portal); while it would, adding one is the first step.
function firstSteps() {
  const box = empty(h("p", "No machines yet."));
  tools.ready.then(async () => {
    const button = (path, tool) => {
      const a = tools.all.has(tool) && pages.page(path)?.head?.find((x) => x.tool === tool);
      return a ? pages.headActions({ head: [a] }, {}, overview)[1] : null;
    };
    const create = button("/", "machine_create");
    if (!create) return;
    const key = button("/r/ssh-keys", "ssh_key_create");
    const needs = key && await call("machine_create", { name: "first", dry_run: true })
      .then((r) => (r.requirements || []).includes("ssh_public_key"), () => true);
    if (!needs) return box.append(create);
    create.className = "btn outline";
    box.append(h("div.rows.steps",
      h("div.row", h("span.n", "1"), h("div.grow", "Add your SSH key."), key),
      h("div.row", h("span.n", "2"), h("div.grow", "Create your first machine."), create)));
  }, () => {});
  return box;
}

// num shows an amount with at most 2 decimals: 0.03 hours stays 0.03.
const num = (v) => String(Math.round((v || 0) * 100) / 100);
const day = (iso) => (iso ? new Date(iso).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" }) : "");

// pluginObjects lists what plugins keep for the member's machines, one
// section per kind: state, when it was made, what it used and the facts its
// plugin reports. Nothing here knows a plugin: the kinds and fields come
// from plugin_object_list.
function pluginObjects(objects, tenant) {
  const units = tenant?.quota?.units || {};
  const kinds = [...new Set(objects.map((o) => o.kind))];
  return h("div.stack", kinds.map((kind) => section(capital(kind), null, h("div.rows", objects.filter((o) => o.kind === kind).map((o) => {
    const word = o.outcome ? capital(o.outcome) : capital(o.fields?.status || o.state);
    // Work that has not ended (a reported status, no outcome yet) is busy.
    const kind = o.outcome === "failed" ? "bad" : o.outcome ? "" : o.state === "ready" && !o.fields?.status ? "" : "busy";
    const used = Object.entries(o.usage || {}).map(([d, v]) => `${num(v)} ${units[d] ? t(units[d]) : capital(d)}`).join(", ");
    const facts = Object.entries(o.fields || {}).filter(([k]) => k !== "status").map(([k, v]) => `${capital(k)} ${k.endsWith("_start") || k.endsWith("_at") ? day(v) : v}`);
    return h("div.row", dot(kind, word),
      h("div.grow", h("div.name", o.name), h("div.sub", [o.machine, day(o.created_at)].filter(Boolean).join(", ")), facts.length ? h("div.sub", facts.join(", ")) : null),
      h("div.end", h("span.sub", word), used ? h("span.sub.num", used) : null));
  })))));
}

const dimensions = [["vcpu", "vCPU", 1], ["memory_mb", "Memory", 1024], ["disk_gb", "Disk", 1]];

// bar is a share as a bar (ui.zyx.tw progress), a native <progress>; it
// turns amber past 75% and red past 90%.
const bar = (pct, label) => h(pct > 90 ? "progress.bar.high" : pct > 75 ? "progress.bar.mid" : "progress.bar", { "data-slot": "progress", max: 100, value: Math.min(100, Math.max(0, Math.round(pct))), "aria-label": label });

// meter is a used-of-limit line with its bar.
function meter(label, used, limit, unit = "") {
  const pct = limit ? Math.min(100, Math.round((used / limit) * 100)) : 0;
  return h("div.meter",
    h("div.line", h("span", label), h("span.num.muted", t("{used} of {limit}{unit}", { used: num(used), limit: num(limit), unit }))),
    bar(pct, label));
}

function quota(tenant) {
  const q = tenant?.quota || {};
  const slot = h("div");
  const box = h("div", dimensions.map(([k, label, div]) => meter(label, (q.used?.[k] || 0) / div, (q.limit?.[k] || 0) / div, div > 1 ? " GiB" : k === "disk_gb" ? " GiB" : "")));
  // Plugins declare dimensions of their own: quota_get names them, with the
  // day a monthly one starts again from zero.
  call("quota_get", { ...(tenant?.slug ? { tenant: tenant.slug } : {}), detail: "full" }).then((r) => {
    const units = r.quota?.units || {};
    box.append(...(r.plugin_dimensions || []).map((d) => {
      const period = r.periods?.[d];
      const name = r.titles?.[d] || capital(d);
      // The row keeps one line: the day it starts again shows on hover or a
      // tap, not in the label (#2060).
      const row = meter(t(name), r.quota?.used?.[d] || 0, r.quota?.limit?.[d] || 0, units[d] ? ` ${t(units[d])}` : "");
      if (period) {
        // A tap shows it in place of the name, so a phone sees it too.
        const resets = t("Resets {date}", { date: new Date(period.resets_at).toLocaleDateString(locale, { dateStyle: "medium", timeZone: period.time_zone }) });
        const label = row.querySelector(".line span");
        row.title = resets;
        label.onclick = () => (label.textContent = label.textContent === resets ? t(name) : resets);
      }
      return row;
    }));
  }, () => {});
  return section("Quota", h("button.btn.ghost", { onclick: () => modal(slot, "Request more quota", requestForm(slot, tenant, overview)) }, "Request more"), slot, box);
}

// requestForm asks for more of one quota (#1923): it shows the limit and what
// is used of it, takes how much more, and shows the new total before it is
// sent; a quota request takes the total. after runs once a limit changed;
// close, when given, ends the form instead of saying what came of it.
const unitOf = (d) => (d === "memory_mb" ? [1024, " GiB"] : /_gb$/.test(d) ? [1, " GiB"] : [1, ""]);
const quotaNames = { vcpu: "vCPU", memory_mb: "Memory", disk_gb: "Disk", machines: "Machines", ips: "IP addresses", public_ports: "Public ports", domains: "Domains",
  networks: "Networks", snapshots: "Snapshots", snapshot_gb: "Snapshot storage", backups_gb: "Backup storage", frozen_gb: "Frozen storage", images_gb: "Image storage",
  services: "Services", service_gb: "Service storage" };
function requestForm(slot, tenant, after, close) {
  // No tenant named: call() adds the project of the address, which a
  // tenant key of undefined would stop.
  const scope = tenant?.slug ? { tenant: tenant.slug } : {};
  let schema = {};
  const choose = h("select", { name: "dimension", required: true });
  const now = h("span.sub");
  const more = h("input", { name: "amount", type: "number", min: 1, step: 1, required: true, autocomplete: "off" });
  const unit = h("span.sub");
  const total = h("span.sub.num", { "aria-live": "polite" });
  const reason = h("textarea", { name: "reason", rows: 2, required: true, placeholder: "What you will run with it" });
  const hint = h("span.sub");
  const day = (n) => new Date(Date.now() + n * 864e5).toISOString().slice(0, 10);
  const until = h("input", { name: "until", type: "date", min: day(1), max: day(365) });
  const status = h("span.sub.status.error", { role: "status" });
  const submit = h("button.btn.default", { type: "submit", disabled: true }, "Send");
  let q = { limit: {}, used: {} };
  // A plugin's dimension (GPU hours) has the unit quota_get names (#2082).
  let units = {};
  const unitIn = (d) => (units[d] !== undefined ? [1, units[d] ? ` ${t(units[d])}` : ""] : unitOf(d));
  const show = () => {
    const d = choose.value;
    const [div, u] = unitIn(d);
    const limit = (q.limit[d] || 0) / div;
    const used = (q.used[d] || 0) / div;
    now.textContent = t("Limit {limit}{unit}, {used}{unit} used", { limit: num(limit), used: num(used), unit: u });
    unit.textContent = u.trim();
    total.textContent = more.value && Number(more.value) > 0 ? t("New limit: {from} → {to}{unit}", { from: num(limit), to: num(limit + Number(more.value)), unit: u }) : "";
  };
  Promise.all([call("quota_get", { ...scope, detail: "full" }), tools.ready]).then(([r]) => {
    // The limits of the reason are the tool's own, so the form and the site agree.
    schema = tools.all.get("request_create")?.inputSchema?.properties || {};
    if (schema.reason?.minLength) reason.minLength = schema.reason.minLength;
    if (schema.reason?.maxLength) reason.maxLength = schema.reason.maxLength;
    hint.textContent = t("At least {n} characters.", { n: schema.reason?.minLength || 1 });
    q = { limit: { ...r.quota?.limit }, used: { ...r.quota?.used } };
    // Image storage is counted apart from the quota (images_gb).
    if (r.images_gb?.limit_gib !== undefined) Object.assign(q.limit, { images_gb: r.images_gb.limit_gib }), Object.assign(q.used, { images_gb: r.images_gb.used_gib || 0 });
    // carrel's own dimensions, then the plugins' with their titles (#2082).
    // A plugin may also declare one of carrel's own (snapshots): listed once.
    const plugins = (r.plugin_dimensions || []).filter((d) => !quotaNames[d]);
    units = Object.fromEntries(plugins.map((d) => [d, r.quota?.units?.[d] || ""]));
    const dims = [...Object.keys(quotaNames), ...plugins].filter((d) => q.limit[d] !== undefined);
    const name = (d) => quotaNames[d] || r.titles?.[d] || capital(d).replace(/ (gb|mb)$/, "");
    choose.replaceChildren(...dims.map((d) => h("option", { value: d }, t(name(d)))));
    submit.disabled = false;
    show();
  }, (e) => tell(status, e));
  choose.addEventListener("change", show);
  more.addEventListener("input", show);
  const form = h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      const d = choose.value;
      submit.disabled = true;
      status.replaceChildren();
      try {
        // A plugin's limit may hold a fraction; the request takes a whole total.
        const r = await call("request_create", { ...scope, kind: "quota", dimension: d, amount: Math.ceil((q.limit[d] || 0) + Number(more.value) * unitIn(d)[0]), reason: reason.value.trim(), ...(until.value ? { until: until.value } : {}) });
        const approved = r.request?.status === "approved";
        if (close) return close();
        slot.replaceChildren(h("div.rows", h("div.row", h("div.grow.muted", approved ? "Approved. The new limit holds now." : "Sent. An admin decides; the Requests page shows the answer."))));
        if (approved) setTimeout(() => after?.(), 1500);
        return;
      } catch (err) {
        // The site checks the new total; the form asks how much more.
        const e = err.error || {};
        if (e.field === "amount" && (e.rule === "minimum" || e.rule === "maximum")) {
          const [div, u] = unitIn(d);
          const more = (v) => `${num((v - (q.limit[d] || 0)) / div)}${u}`;
          err.message = t(rules[e.rule], { field: t("How much more"), min: more(e.min), max: more(e.max) });
        }
        tell(status, err, form);
      }
      submit.disabled = false;
    },
  },
  h("label.named", h("span", "Resource"), h("span.field", choose), now),
  h("label.named", h("span", "How much more"), h("span.field.narrow", more), unit, total),
  h("label.named", h("span", "Reason"), h("span.field", reason), hint),
  h("label.named", h("span", "Until (optional)"), h("span.field.narrow", until), h("span.sub", "A small increase until a date at most 30 days ahead is approved at once; without a date an admin decides.")),
  status, submit, h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"));
  return form;
}

// ---- One machine: power, SSH, services, snapshots ----

const running = (m) => m.power_state === "running" || (m.power_state === undefined && m.state === "ready");

// act runs a tool from a button, shows its error next to it, then reloads.
// Work that takes a while shows its progress in place, which keeps the row
// of work that failed.
function act(button, status, run, after, place) {
  return async () => {
    button.disabled = true;
    status.textContent = "";
    try {
      const r = await run();
      const op = r?.operation || r?.operations?.[0];
      if (op && !op.done) {
        const p = progress(op);
        place.replaceChildren(p.el);
        if ((await p.done).state !== "succeeded") {
          button.disabled = false;
          return;
        }
      }
      after();
    } catch (e) {
      tell(status, e);
      button.disabled = false;
    }
  };
}

// creates says whether an operation makes a machine.
const creates = (op) => op.tool === "machine_create" && op.target;

// The stages of a creation, from the phase its operation is in.
const stages = ["Queued", "Creating the disk", "Starting", "SSH ready"];
const stageOf = (op) => (op.state === "succeeded" ? stages.length : { provisioning: 1, waiting_for_guest: 2 }[op.phase] || 0);
const clock = (seconds) => `${Math.floor(seconds / 60)}:${String(Math.floor(seconds % 60)).padStart(2, "0")}`;

// creating follows a machine's creation, stage by stage, then shows its page,
// which starts with the SSH command. Nothing asks the machine itself until it
// exists (#1780).
async function creating(name, op) {
  const reload = () => machinePage(name);
  const word = h("span.name", "Creating");
  let mark = dot("busy", t("Creating"));
  const total = h("span.muted");
  app.replaceChildren(h("div.hero", h("h1.headline.phone-only", name), h("div.head", h("div.actions", mark, word, total))));
  const list = h("div.rows.steps");
  const problem = h("div");
  app.append(h("div.grid", h("div.stack", section("Progress", null, list, problem))));
  app.removeAttribute("aria-busy");
  // seen is when this page saw each stage begin; a reload knows only the start.
  // reached is the furthest stage seen: a failed operation no longer says it.
  const seen = { 0: op.created_at };
  let current = op;
  let reached = stageOf(op);
  const draw = () => {
    const at = reached;
    const bad = current.done && current.state !== "succeeded";
    const now = Date.now() / 1000;
    total.textContent = clock(Math.max(0, now - current.created_at));
    list.replaceChildren(...stages.map((label, i) => {
      const took = i < at && seen[i] && seen[i + 1] ? clock(seen[i + 1] - seen[i]) : i === at && !bad && seen[i] ? clock(now - seen[i]) : "";
      const kind = i < at ? "" : i > at ? "off" : bad ? "bad" : "busy";
      return h("div.row", dot(kind, t({ "": "Done", off: "Waiting", bad: "Failed", busy: "Working" }[kind])), h("div.grow", label), h("span.sub", took));
    }));
  };
  const tick = setInterval(draw, 1000);
  draw();
  while (!current.done) {
    const r = await call("operation_get", { operation_id: current.id, wait_seconds: 2 }).catch(() => null);
    if (!r) await new Promise((ok) => setTimeout(ok, 5000));
    const next = r?.operations?.[0] || current;
    for (let i = reached + 1; i <= stageOf(next); i++) seen[i] = Date.now() / 1000;
    reached = Math.max(reached, stageOf(next));
    current = next;
    draw();
  }
  clearInterval(tick);
  if (current.state === "succeeded") return reload();
  mark.replaceWith(mark = dot("bad", t("Failed")));
  word.textContent = t("Failed");
  const message = [why(current.error || { message: "The machine was not created" }), idLine(current.error?.error_id || current.id)];
  problem.replaceChildren(failed(message, null, h("a.btn.outline", { href: to("/") }, "Back to machines")));
}

async function machinePage(name) {
  const reload = () => machinePage(name);
  const head = h("div.hero", h("div.skeleton.title"));
  const slot = h("div");
  const busy = h("div");
  const left = h("div.stack", section("SSH", null, skeleton(1)), section("Services", null, skeleton(2)));
  const right = h("div.stack", section("Snapshots", null, skeleton(2)));
  app.replaceChildren(head, slot, busy, h("div.grid", left, right));
  app.removeAttribute("aria-busy");
  // A machine still being made has stages to show, not a page yet; one whose
  // creation failed shows why.
  const made = await call("operation_list").then((r) => (r.operations || []).find((o) => creates(o) && o.target === name), () => null);
  if (made && !made.done) return creating(name, made);
  const usage = Promise.all([call("machine_metrics_get", { machine: name, detail: "full" }), import(`/web/chart.js${new URL(import.meta.url).search}`)])
    .then(([r, { charts }]) => ((r.metrics || []).some((s) => s.maxmem) ? h("div.charts", charts(h, r.metrics)) : empty("No numbers in the last hour.")));
  const snaps = call("snapshot_list", { machine: name }).catch((e) => ({ error: e }));
  usage.catch(() => {}); // a page that fails below never shows it
  let m, domains, ports, apps;
  try {
    const [g, d, p, a] = await Promise.all([
      call("machine_get", { machine: name }),
      call("domain_list").catch(() => ({ domains: [] })),
      call("port_list").catch(() => ({ ports: [] })),
      call("app_list").catch(() => ({ apps: [] })),
    ]);
    m = g.machines?.[0];
    domains = (d.domains || []).filter((x) => x.machine === name);
    ports = (p.ports || []).filter((x) => x.machine === name);
    apps = (a.apps || []).filter((x) => x.machine === name);
  } catch (e) {
    if (made && made.state !== "succeeded") return creating(name, made);
    app.replaceChildren(failed(e, reload));
    return;
  }
  const status = h("span.sub.status");
  const s = state(m);
  const on = running(m);
  const power = h("button.btn.default", {}, on ? "Shut down" : "Start");
  power.addEventListener("click", act(power, status, () => call("machine_power", { machine: name, action: on ? "shutdown" : "start", wait_seconds: 0 }), reload, busy));
  const run = (v) => act(power, status, () => call("machine_power", { machine: name, action: v, wait_seconds: 0 }), reload, busy)();
  const more = menu("More", [
    on && ["Reboot", () => run("reboot")],
    on && ["Force stop", () => run("stop")],
    m.kind !== "ct" && (m.power_state === "paused" ? ["Resume", () => run("resume")] : on && ["Pause", () => run("pause")]),
    ["Rename", () => modal(slot, "Rename machine", typedForm(slot, "New name", "Rename", async (value) => {
      await call("machine_rename", { machine: name, name: value, confirm: name });
      location.href = to(`/m/${encodeURIComponent(value)}`);
    }))],
    "-",
    ["Delete", () => slot.replaceChildren(typedForm(slot, t("Type {name} to delete it and its disks", { name }), "Delete", async (value) => {
      await call("machine_delete", { machine: name, confirm: value, wait_seconds: 0 });
      location.href = to("/");
    }, true)), true],
  ]);
  head.replaceChildren(h("h1.headline.phone-only", name), h("div.head", h("div.actions", dot(s.kind, t(s.word)), h("span.name", s.word), h("span.muted", size(m))), h("div.actions", status, power, more)));

  const command = m.ssh || m.ssh_short || "";
  const copy = copyButton(command, "btn.outline");
  const consoleStatus = h("span.sub");
  const open = h("button.btn.ghost", {}, "Open console");
  open.addEventListener("click", async () => {
    try {
      const r = await call("machine_console_create", { machine: name });
      const url = r.url || r.console?.url;
      if (url) window.open(url, "_blank", "noopener");
    } catch (e) {
      tell(consoleStatus, e);
    }
  });
  const ssh = section("SSH", h("div.actions", consoleStatus, open),
    command ? h("div.row", h("pre.block.grow", command), copy) : empty("No SSH for this machine."));

  const rows = [];
  for (const d of domains) {
    const b = h("button.btn.ghost", {}, "Remove");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("domain_delete", { domain: d.name, wait_seconds: 0 }), reload, busy));
    rows.push(h("div.row", h("div.grow", h("div.name", d.url || d.name), h("div.sub", t("Domain, port {port}", { port: d.target_port }))), st, b));
  }
  for (const a of apps) {
    const b = h("button.btn.ghost", {}, "Roll back");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("app_rollback", { app: a.name }), reload, busy));
    rows.push(h("div.row", h("div.grow", h("div.name", a.name), h("div.sub", t("App, {branch}", { branch: a.branch || "" }))), st, a.previous && b));
  }
  for (const p of ports) {
    const b = h("button.btn.ghost", {}, "Remove");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("port_delete", { port_id: p.id, wait_seconds: 0 }), reload, busy));
    rows.push(h("div.row", h("div.grow", h("div.name", t("{proto} {public} to {port}", { proto: (p.proto || "tcp").toUpperCase(), public: p.public_port, port: p.port })), h("div.sub", p.endpoint || "Public port")), st, b));
  }
  await tools.ready.catch(() => {});
  left.replaceChildren(ssh, later(usage, (all) => section("Usage", null, all), 4, "Usage"), section("Services", null, rows.length ? h("div.rows", rows) : empty("Nothing published.")), ...[pages.machineSettings(m, reload)].filter(Boolean));

  const take = h("button.btn.ghost", {}, "Take snapshot");
  const snapSlot = h("div");
  const snapBusy = h("div");
  // The name starts as the date and time, which a person can keep.
  const now = new Date().toLocaleString("sv-SE").replace(/\D/g, "");
  take.addEventListener("click", () => snapSlot.replaceChildren(typedForm(snapSlot, "Snapshot name", "Take", async (value) => {
    const r = await call("snapshot_create", { machine: name, name: value, wait_seconds: 0 });
    const op = r.operation || r.operations?.[0];
    if (!op || op.done) return reload();
    const p = progress(op);
    snapBusy.replaceChildren(p.el);
    p.done.then((o) => o.state === "succeeded" && reload());
  }, false, `snap-${now.slice(0, 8)}-${now.slice(8, 14)}`)));
  right.replaceChildren(section("Snapshots", take, snapSlot, snapBusy, later(snaps, (sn) => {
    if (sn.error) return failed(sn.error);
    const list = (sn.snapshots || []).map((n) => {
      const label = typeof n === "string" ? n : n.name;
      // How big: what it holds when its plugin measured it, else the disk
      // it was taken of.
      const big = n.usage === "reported" && n.charge?.snapshot_gb != null ? `${num(n.charge.snapshot_gb)} GiB` : n.disk_gb ? t("{n} GiB disk", { n: n.disk_gb }) : "";
      const about = [n.created_at && day(n.created_at), big].filter(Boolean).join(", ");
      const b = h("button.btn.ghost", {}, "Restore");
      b.addEventListener("click", () => ask(snapSlot, t("Restore {name}? Changes made after it are lost, and the machine restarts.", { name: label }), "Restore", "Restoring…", async () => {
        const r = await call("snapshot_rollback", { machine: name, name: label, confirm: label, wait_seconds: 0 });
        const op = r.operation || r.operations?.[0];
        if (!op || op.done) return reload();
        const p = progress(op);
        snapBusy.replaceChildren(p.el);
        p.done.then((o) => o.state === "succeeded" && reload());
      }));
      return h("div.row", h("div.grow", h("div.name", label), about && h("div.sub", about)), b);
    });
    return list.length ? h("div.rows", list) : empty("No snapshots yet.");
  }, 2)));
}

// typedForm asks for one value and runs submit with it.
function typedForm(slot, placeholder, label, submit, danger = false, value = "") {
  const input = h("input", { name: "name", placeholder, "aria-label": placeholder, required: true, autocomplete: "off", value });
  const status = h("span.sub.status");
  const button = h(danger ? "button.btn.destructive" : "button.btn.default", { type: "submit" }, label);
  const form = h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      button.disabled = true;
      status.textContent = "";
      try {
        await submit(input.value);
        slot.replaceChildren();
      } catch (err) {
        tell(status, err);
        button.disabled = false;
      }
    },
  }, h("span.field.grow", input), button, h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
  setTimeout(() => input.focus());
  return form;
}

// ---- Admin: what waits for an admin and how the site is ----
//
// Every part asks its own tool and fills in when that tool answers: node_list
// reads every node and is the slowest. The rest is a page of its own each
// (console.js).

function adminPage() {
  const after = () => adminPage();
  app.removeAttribute("aria-busy");
  app.replaceChildren(h("div.hero", h("h1.headline", "Admin")), h("div.groups",
    pages.brief("/admin/requests", { keep: (r) => r.status === "pending", none: "Nothing waits for you.", after }), pages.brief("/admin/nodes", { after }), pages.brief("/admin/errors", { after })));
}

// ---- The sidebar, the project menu and the generated pages ----

// projects lets a member of projects choose whose things the page shows, as a
// step of the trail.
async function projects() {
  const who = await call("whoami", { detail: "summary" });
  if ((who.tenants || []).length < 2) return;
  const slug = tenant || who.default_tenant;
  const choose = h("details.menu", h("summary.cornerlink", `${slug} ▾`), h("div.window", who.tenants.map((t) =>
    h("a.item", { href: to(location.pathname.startsWith("/m/") ? "/" : location.pathname, t.slug === who.default_tenant ? "" : t.slug), "aria-current": t.slug === slug && "true" }, t.slug))));
  const steps = [...document.querySelectorAll(".trail li")];
  (steps.find((li) => li.textContent === "Carrel") || steps[0]).after(h("li.project", choose));
}

let pages;
const route = location.pathname.match(/^\/m\/([^/]+)$/);
if (!noSidebar()) {
  const { default: build } = await import(`/web/console.js${new URL(import.meta.url).search}`);
  pages = build({ h, call, modal, ask, menu, empty, dot, bar, copyButton, failed, section, skeleton, later, tools, to, app, progress, problem, tell, idLine, requestForm, quotaNames });
  const path = route ? "/" : location.pathname;
  const draw = () => document.querySelector("main > .side").replaceChildren(...pages.sidebar(path));
  if (tools.all.size) draw();
  tools.ready.then(draw, () => {});
  for (const a of document.querySelectorAll('.trail a[href="/"]')) a.href = to("/");
  const admin = location.pathname.startsWith("/admin");
  if (!admin) projects().catch(() => {});
  if (admin && !tools.all.size) await tools.ready.catch(() => {});
  if (location.pathname.startsWith("/r/") || location.pathname.startsWith("/admin/")) {
    if (!tools.all.size) await tools.ready.catch((e) => app.replaceChildren(failed(e.message, () => location.reload())));
    const here = pages.page(path);
    if (!here) app.replaceChildren(empty("No such page."));
    else {
      document.title = `${t(here.title)} | Carrel`;
      document.querySelector(".trail li:last-child .cornerlink").textContent = t(here.title);
      if (tools.all.size) pages.resource(here);
    }
  }
}
if (route) machinePage(decodeURIComponent(route[1]));
else if (location.pathname === "/admin") adminPage();
else if (!/^\/(r|admin)\//.test(location.pathname)) overview();
