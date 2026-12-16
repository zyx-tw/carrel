// The site's own pages. Every button calls a tool through POST /v1/tools/<name>,
// the same tools a member's agent calls on /mcp. Nothing here talks to any
// other API. Text from the server is always set as text, never as HTML.

// The console's pages have a sidebar beside the page itself.
const app = document.querySelector("main > .page") || document.getElementById("app");

// tenant is the project the page works in, from the address; none is the
// person's own. to keeps it in a link.
const tenant = location.pathname === "/admin" ? null : new URLSearchParams(location.search).get("tenant");
const to = (path, slug = tenant) => (slug ? `${path}?tenant=${encodeURIComponent(slug)}` : path);

// tools is what the account may run (GET /v1/tools), by name. It is kept for
// the tab, so the sidebar is there at once on the next page.
const tools = { all: new Map() };
const keep = `tools ${new URL(import.meta.url).search} ${document.body.dataset.user}`;
try { tools.all = new Map(JSON.parse(sessionStorage.getItem(keep) || "[]").map((t) => [t.name, t])); } catch { /* ask again */ }
tools.ready = noSidebar() ? Promise.resolve() : fetch("/v1/tools", { credentials: "same-origin" }).then(async (r) => {
  if (r.status === 401) location.href = "/";
  if (!r.ok) throw new Error(`The site's actions did not load (HTTP ${r.status})`);
  const list = (await r.json()).tools;
  tools.all = new Map(list.map((t) => [t.name, t]));
  try { sessionStorage.setItem(keep, JSON.stringify(list)); } catch { /* full or blocked */ }
});
function noSidebar() { return !document.querySelector("main > .side"); }

// call runs one tool with the session cookie. A missing or ended session goes
// back to the home page to sign in again.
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
    location.href = "/";
    throw new Error("Signed out");
  }
  const body = await r.json().catch(() => ({ ok: false, error: { message: `HTTP ${r.status}` } }));
  if (!body.ok) {
    // The id is what a person quotes to an admin (error_get finds it).
    const id = body.error?.error_id || r.headers.get("X-Request-Id");
    throw new Error((body.error?.message || "The request failed").replace(/\.$/, "") + (id ? `. Error ID ${id}` : ""));
  }
  return body;
}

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
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) {
    if (c === null || c === undefined || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

const gib = (mb) => Math.round((mb || 0) / 1024);
const size = (m) => `${m.cpu ?? m.vcpu ?? "?"} vCPU, ${gib(m.memory_mb)} GiB, ${m.disk_gb ?? "?"} GiB`;
const capital = (s) => (s ? s[0].toUpperCase() + s.slice(1).replaceAll("_", " ") : "");
const noMachines = "noMachines" in document.body.dataset;

// section is a titled group of the page: [TITLE] and an action on its right.
const section = (title, action, ...children) => h("section", h("h2.section-title", h("span.name", title), action || null), ...children);

// modal shows form in a dialog and puts it in slot. Cancel, Escape and a
// click on the backdrop close it; so does anything that replaces slot.
function modal(slot, title, form) {
  const dialog = h("dialog.modal", h("h2.title", title), form);
  dialog.addEventListener("close", () => { if (dialog.isConnected) slot.replaceChildren(); });
  dialog.addEventListener("click", (e) => { if (e.target === dialog) dialog.close(); });
  slot.replaceChildren(dialog);
  dialog.showModal();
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
    (e) => slot.replaceChildren(title ? section(title, null, h("div.rows", h("div.row", h("div.grow.error", e.message)))) : h("div.rows", h("div.row", h("div.grow.error", e.message)))),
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

const empty = (text) => h("div.empty", text);

// A machine's state as a word and a dot.
function state(m) {
  const s = m.power_state === "running" && m.state === "ready" ? "running" : m.state || m.power_state || "unknown";
  const word = { ready: "Running", running: "Running", stopped: "Stopped", paused: "Paused", frozen: "Frozen", deleted: "Deleted" }[s] || capital(s);
  const dot = ["ready", "running"].includes(s) ? "dot" : ["stopped", "frozen", "deleted"].includes(s) ? "dot off" : "dot busy";
  return { word, dot };
}

// What an unfinished operation is doing, in words.
const verbs = {
  machine_create: "Creating", machine_delete: "Deleting", machine_power: "Changing power of", machine_update: "Resizing",
  machine_freeze: "Freezing", machine_thaw: "Thawing", deployment_apply: "Deploying", domain_create: "Publishing", image_import: "Importing",
};
function doing(op) {
  const target = op.target || "";
  return `${verbs[op.tool] || capital(op.tool)} ${target}`.trim();
}

function failed(message, retry) {
  return h("div.rows", h("div.row", h("div.grow.error", message), h("button.btn.outline", { onclick: retry }, "Try again")));
}

// wait follows an operation until it is done, then runs after.
async function wait(op, after) {
  let current = op;
  while (current && !current.done) {
    const r = await call("operation_get", { operation_id: current.id, wait_seconds: 20 }).catch(() => null);
    current = r?.operations?.[0] || current;
    if (!r) await new Promise((ok) => setTimeout(ok, 5000));
  }
  after();
}

// ---- Overview: my machines, quota, operations in progress, the site ----

async function overview() {
  const form = h("div");
  const head = h("div.hero", h("div.head", h("h1.headline", "Machines"), h("button.btn.default", { onclick: () => modal(form, "New machine", createForm(form)) }, "New machine")));
  const list = h("div", skeleton(4));
  const side = h("div.stack", section("Quota", null, skeleton(3)), section("Site", null, skeleton(3)));
  const banners = h("div");
  const objects = h("div");
  app.replaceChildren(head, form, banners, h("div.grid", h("div.stack", h("section", list), objects), side));
  app.removeAttribute("aria-busy");
  // capacity_get reads the nodes: the site part fills in when it answers.
  const capacity = call("capacity_get", { detail: "full" }).then((r) => r.capacity).catch(() => null);
  let who, machines, ops;
  try {
    [who, machines, ops] = await Promise.all([call("whoami", { detail: "full" }), call("machine_list"), call("operation_list", { state: "unfinished" })]);
  } catch (e) {
    list.replaceChildren(failed(e.message, overview));
    return;
  }
  const own = who.tenants?.find((t) => t.slug === (tenant || who.default_tenant)) || who.tenants?.[0];
  banners.replaceChildren(...(ops.operations || []).filter((o) => !o.done).map((op) => {
    wait(op, overview);
    return h("div.banner", h("span.dot.busy"), h("div.grow", h("span.name", doing(op))));
  }));
  const rows = machines.machines || [];
  list.replaceChildren(rows.length
    ? h("div.rows", rows.map((m) => {
        const s = state(m);
        return h("a.row", { href: to(`/m/${encodeURIComponent(m.name)}`) }, h(`span.${s.dot.replace(" ", ".")}`), h("div.grow", h("div.name", m.name), h("div.sub", size(m))), h("span.sub", s.word));
      }))
    : empty("No machines yet."));
  side.replaceChildren(quota(own), later(capacity, site, 3, "Site"));
  call("plugin_object_list", { tenant: own?.slug }).then((r) => objects.replaceChildren(pluginObjects(r.objects || [], own)), () => {});
}

// num shows an amount with at most 2 decimals: 0.03 hours stays 0.03.
const num = (v) => String(Math.round((v || 0) * 100) / 100);
const day = (iso) => (iso ? new Date(iso).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) : "");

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
    const dot = o.outcome === "failed" ? "dot.bad" : o.outcome ? "dot" : o.state === "ready" && !o.fields?.status ? "dot" : "dot.busy";
    const used = Object.entries(o.usage || {}).map(([d, v]) => `${num(v)} ${units[d] || capital(d)}`).join(", ");
    const facts = Object.entries(o.fields || {}).filter(([k]) => k !== "status").map(([k, v]) => `${capital(k)} ${k.endsWith("_start") || k.endsWith("_at") ? day(v) : v}`);
    return h("div.row", h(`span.${dot}`),
      h("div.grow", h("div.name", o.name), h("div.sub", [o.machine, day(o.created_at)].filter(Boolean).join(", ")), facts.length ? h("div.sub", facts.join(", ")) : null),
      h("div.end", h("span.sub", word), used ? h("span.sub.num", used) : null));
  })))));
}

function createForm(slot) {
  const name = h("input", { name: "name", placeholder: "Name", required: true, pattern: "[a-z][a-z0-9-]{0,31}", "aria-label": "Machine name", autocomplete: "off" });
  const status = h("span.sub.status");
  const form = h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      status.textContent = "";
      form.querySelectorAll("button").forEach((b) => (b.disabled = true));
      try {
        const r = await call("machine_create", { name: name.value, wait_seconds: 0 });
        slot.replaceChildren();
        const op = r.operation || r.operations?.[0];
        if (op && !op.done) wait(op, overview);
        overview();
      } catch (err) {
        status.textContent = err.message;
        form.querySelectorAll("button").forEach((b) => (b.disabled = false));
      }
    },
  }, h("span.field.grow", name), h("button.btn.default", { type: "submit" }, "Create"), h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
  setTimeout(() => name.focus());
  return form;
}

const dimensions = [["vcpu", "vCPU", 1], ["memory_mb", "Memory", 1024], ["disk_gb", "Disk", 1]];

// meter is a used-of-limit line; the bar turns amber past 75% and red past 90%.
function meter(label, used, limit, unit = "") {
  const pct = limit ? Math.min(100, Math.round((used / limit) * 100)) : 0;
  const level = pct > 90 ? "div.bar.high" : pct > 75 ? "div.bar.mid" : "div.bar";
  return h("div.meter",
    h("div.line", h("span", label), h("span.num.muted", `${num(used)} of ${num(limit)}${unit}`)),
    h(level, { role: "meter", "aria-label": label, "aria-valuenow": Math.round(used), "aria-valuemax": Math.round(limit) }, h("i", { style: { width: `${pct}%` } })));
}

function quota(tenant) {
  const q = tenant?.quota || {};
  const slot = h("div");
  const box = h("div", dimensions.map(([k, label, div]) => meter(label, (q.used?.[k] || 0) / div, (q.limit?.[k] || 0) / div, div > 1 ? " GiB" : k === "disk_gb" ? " GiB" : "")));
  // Plugins declare dimensions of their own: quota_get names them, with the
  // day a monthly one starts again from zero.
  call("quota_get", { tenant: tenant?.slug, detail: "full" }).then((r) => {
    const units = r.quota?.units || {};
    box.append(...(r.plugin_dimensions || []).map((d) => {
      const period = r.periods?.[d];
      const name = r.titles?.[d] || capital(d);
      const label = period ? `${name}, resets ${new Date(period.resets_at).toLocaleDateString(undefined, { dateStyle: "medium", timeZone: period.time_zone })}` : name;
      return meter(label, r.quota?.used?.[d] || 0, r.quota?.limit?.[d] || 0, units[d] ? ` ${units[d]}` : "");
    }));
  }, () => {});
  return section("Quota", h("button.btn.ghost", { onclick: () => modal(slot, "Request more quota", requestForm(slot, tenant)) }, "Request more"), slot, box);
}

function requestForm(slot, tenant) {
  let chosen = dimensions[0];
  const dim = menu(chosen[1], [], false);
  const pick = (d) => { chosen = d; dim.querySelector("summary").textContent = d[1]; };
  dim.querySelector(".window").append(...dimensions.map((d) => h("button.item", { type: "button", role: "menuitem", onclick: () => { pick(d); dim.open = false; } }, d[1])));
  dim.querySelector("summary").className = "btn outline";
  const amount = h("input", { name: "amount", type: "number", min: 1, required: true, placeholder: "New total", "aria-label": "New total" });
  const reason = h("input", { name: "reason", required: true, placeholder: "Reason", "aria-label": "Reason" });
  const status = h("span.sub.status");
  return h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      try {
        await call("quota_request", { tenant: tenant?.slug, dimension: chosen[0], amount: Number(amount.value) * chosen[2], reason: reason.value });
        slot.replaceChildren(h("div.row", h("div.grow.muted", "Sent. An admin decides.")));
      } catch (err) {
        status.textContent = err.message;
      }
    },
  }, dim, h("span.field.narrow", amount), h("span.field.grow", reason), h("button.btn.default", { type: "submit" }, "Send"), h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

function site(c) {
  if (!c) return section("Site", null, h("div.rows", h("div.row", h("div.grow.muted", "Capacity is not available right now."))));
  const a = c.allocatable || {};
  const blocked = c.policy?.storage_admission_blocked;
  return section("Site", null, h("div",
    h("div.row", h(blocked ? "span.dot.busy" : "span.dot"), h("div.grow", "Free to create"), h("span.sub", blocked ? "Storage full" : "Normal")),
    meter("vCPU", a.vcpu?.committed || 0, a.vcpu?.limit || 0),
    meter("Memory", a.memory_gib?.committed || 0, a.memory_gib?.limit || 0, " GiB")));
}

// ---- One machine: power, SSH, services, snapshots ----

const running = (m) => m.power_state === "running" || (m.power_state === undefined && m.state === "ready");

// act runs a tool from a button, shows its error next to it, then reloads.
function act(button, status, run, after) {
  return async () => {
    button.disabled = true;
    status.textContent = "";
    try {
      const r = await run();
      const op = r?.operation || r?.operations?.[0];
      if (op && !op.done) {
        status.textContent = "Working…";
        await wait(op, () => {});
      }
      after();
    } catch (e) {
      status.textContent = e.message;
      button.disabled = false;
    }
  };
}

async function machinePage(name) {
  const reload = () => machinePage(name);
  const head = h("div.hero", h("div.skeleton.title"));
  const slot = h("div");
  const left = h("div.stack", section("SSH", null, skeleton(1)), section("Services", null, skeleton(2)));
  const right = h("div.stack", section("Snapshots", null, skeleton(2)));
  app.replaceChildren(head, slot, h("div.grid", left, right));
  app.removeAttribute("aria-busy");
  const snaps = call("snapshot_list", { machine: name }).catch((e) => ({ error: e.message }));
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
    app.replaceChildren(failed(e.message, reload));
    return;
  }
  const status = h("span.sub.status");
  const s = state(m);
  const on = running(m);
  const power = h("button.btn.default", {}, on ? "Shut down" : "Start");
  power.addEventListener("click", act(power, status, () => call("machine_power", { machine: name, action: on ? "shutdown" : "start", wait_seconds: 0 }), reload));
  const run = (v) => act(power, status, () => call("machine_power", { machine: name, action: v, wait_seconds: 0 }), reload)();
  const more = menu("More", [
    on && ["Reboot", () => run("reboot")],
    on && ["Force stop", () => run("stop")],
    ["Rename", () => modal(slot, "Rename machine", typedForm(slot, "New name", "Rename", async (value) => {
      await call("machine_rename", { machine: name, name: value, confirm: name });
      location.href = to(`/m/${encodeURIComponent(value)}`);
    }))],
    "-",
    ["Delete", () => slot.replaceChildren(typedForm(slot, `Type ${name} to delete it and its disks`, "Delete", async (value) => {
      await call("machine_delete", { machine: name, confirm: value, wait_seconds: 0 });
      location.href = to("/");
    }, true)), true],
  ]);
  head.replaceChildren(h("h1.headline.phone-only", name), h("div.head", h("div.actions", h(`span.${s.dot.replace(" ", ".")}`), h("span.name", s.word), h("span.muted", size(m))), h("div.actions", status, power, more)));

  const command = m.ssh || m.ssh_short || "";
  const copy = h("button.btn.outline", { onclick: () => navigator.clipboard?.writeText(command).then(() => (copy.textContent = "Copied")) }, "Copy");
  const consoleStatus = h("span.sub");
  const open = h("button.btn.ghost", {}, "Open console");
  open.addEventListener("click", async () => {
    try {
      const r = await call("machine_console_create", { machine: name });
      const url = r.url || r.console?.url;
      if (url) window.open(url, "_blank", "noopener");
    } catch (e) {
      consoleStatus.textContent = e.message;
    }
  });
  const ssh = section("SSH", h("div.actions", consoleStatus, open),
    command ? h("div.row", h("pre.block.grow", command), copy) : empty("No SSH for this machine."));

  const rows = [];
  for (const d of domains) {
    const b = h("button.btn.ghost", {}, "Remove");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("domain_delete", { domain: d.name, wait_seconds: 0 }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", d.url || d.name), h("div.sub", `Domain, port ${d.target_port}`)), st, b));
  }
  for (const a of apps) {
    const b = h("button.btn.ghost", {}, "Roll back");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("app_rollback", { app: a.name }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", a.name), h("div.sub", `App, ${a.branch || ""}`)), st, a.previous && b));
  }
  for (const p of ports) {
    const b = h("button.btn.ghost", {}, "Remove");
    const st = h("span.sub.status");
    b.addEventListener("click", act(b, st, () => call("port_delete", { port_id: p.id, wait_seconds: 0 }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", `${(p.proto || "tcp").toUpperCase()} ${p.public_port} to ${p.port}`), h("div.sub", p.endpoint || "Public port")), st, b));
  }
  left.replaceChildren(ssh, section("Services", null, rows.length ? h("div.rows", rows) : empty("Nothing published.")));

  const take = h("button.btn.ghost", {}, "Take snapshot");
  const snapSlot = h("div");
  take.addEventListener("click", () => snapSlot.replaceChildren(typedForm(snapSlot, "Snapshot name", "Take", async (value) => {
    const r = await call("snapshot_create", { machine: name, name: value });
    const op = r.operation || r.operations?.[0];
    if (op && !op.done) await wait(op, () => {});
    reload();
  })));
  right.replaceChildren(section("Snapshots", take, snapSlot, later(snaps, (sn) => {
    if (sn.error) return h("div.rows", h("div.row", h("div.grow.error", sn.error)));
    const list = (sn.snapshots || []).map((n) => {
      const label = typeof n === "string" ? n : n.name;
      const b = h("button.btn.ghost", {}, "Restore");
      const st = h("span.sub.status");
      b.addEventListener("click", () => {
        if (!confirm(`Restore ${label}? Changes made after it are lost, and the machine restarts.`)) return;
        act(b, st, () => call("snapshot_rollback", { machine: name, name: label, confirm: label }), reload)();
      });
      return h("div.row", h("div.grow", h("div.name", label)), st, b);
    });
    return list.length ? h("div.rows", list) : empty("No snapshots yet.");
  }, 2)));
}

// typedForm asks for one value and runs submit with it.
function typedForm(slot, placeholder, label, submit, danger = false) {
  const input = h("input", { name: "name", placeholder, "aria-label": placeholder, required: true, autocomplete: "off" });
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
        status.textContent = err.message;
        button.disabled = false;
      }
    },
  }, h("span.field.grow", input), button, h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
  setTimeout(() => input.focus());
  return form;
}

// ---- Admin: requests and members, then what this kind of site has ----
//
// Every part asks its own tool and fills in when that tool answers: node_list
// reads every node and is the slowest.

function adminPage() {
  const reload = () => adminPage();
  const requests = call("request_list", { all: true, detail: "full" });
  const tenants = call("tenant_list", { detail: "full" });
  const accounts = "accounts" in document.body.dataset ? call("account_list").then((r) => r.accounts) : Promise.resolve(null);
  const members = later(Promise.all([requests, tenants, accounts]), ([r, t, a]) => membersSection(r, t, a, reload), 4, "Members");
  const head = h("div.hero", h("h1.headline", "Admin"));
  app.removeAttribute("aria-busy");
  // A site with no issuer is its own sign-in: its groups and its clients.
  const own = "accounts" in document.body.dataset ? [groupsSection(reload), clientsSection(reload)] : [];
  if (noMachines) {
    // The main site: who may sign in, and the organizations it registers.
    app.replaceChildren(head, h("div.groups", members, ...own, orgsSection(reload)));
    return;
  }
  const audit = later(call("audit_list", { all: true, detail: "full" }), auditSection, 5, "Audit");
  const errors = later(call("error_list"), errorsSection, 3, "Errors");
  const capacity = later(call("capacity_get", { detail: "full" }).then((r) => r.capacity), capacitySection, 3, "Capacity");
  const nodes = later(call("node_list"), (n) => nodesSection(n, reload), 3, "Nodes");
  const upgrade = later(call("upgrade_get").catch(() => null), (u) => upgradeSection(u, reload) || h("div"), 1);
  app.replaceChildren(head, h("div.grid", h("div.stack", members, ...own, errors, audit), h("div.stack", capacity, nodes, upgrade)));
}

function membersSection(requests, tenants, accounts, reload) {
  const slugs = Object.fromEntries((tenants.tenants || []).map((t) => [t.n, t.slug]));
  const pending = (requests.requests || []).filter((r) => r.status === "pending").map((r) => {
    const st = h("span.sub.status");
    const approve = h("button.btn.default", {}, "Approve");
    const reject = h("button.btn.outline", {}, "Reject");
    const zone = r.kind === "lab_zone";
    // A lab zone is trusted with every tenant it serves: the admin checks
    // its name, node and key before approving.
    approve.addEventListener("click", (e) => {
      if (zone && !confirm(`Approve lab zone ${r.lab_zone} as trusted? Node ${r.node}, key SHA-256 ${r.key_sha256}.`)) return;
      act(approve, st, () => call("request_approve", { request_id: r.id }), reload)(e);
    });
    reject.addEventListener("click", act(reject, st, () => call("request_reject", { request_id: r.id }), reload));
    const what = r.kind === "quota" ? `${r.dimension} ${r.amount}` : zone ? `lab zone ${r.lab_zone} (node ${r.node}, key ${r.key_sha256})` : r.name || r.port || r.kind;
    return h("div.row", h("div.grow", h("div.name", `${slugs[r.tenant_n] || "?"} asks for ${what}`), h("div.sub", r.reason || "")), st, reject, approve);
  });
  if (accounts) return accountsSection(accounts, tenants.tenants || [], pending, reload);
  const rows = (tenants.tenants || []).map((t) => {
    const used = t.quota?.used || {};
    const limit = t.quota?.limit || {};
    const st = h("span.sub.status");
    const active = t.status === "active";
    const kind = String(t.subject || "").startsWith("user:") ? "" : "Project";
    // The main site runs no machines: no machine counts, nothing to suspend.
    const sub = noMachines ? kind : `${kind ? kind + ", " : ""}${used.machines || 0} machines, ${used.vcpu || 0} of ${limit.vcpu || 0} vCPU`;
    const more = noMachines ? null : menu("More", [[active ? "Suspend" : "Resume", () => {
      if (active && !confirm(`Suspend ${t.slug}? Its machines stop and it cannot change anything until resumed.`)) return;
      act(more, st, () => call(active ? "tenant_suspend" : "tenant_resume", { tenant: t.slug }), reload)();
    }, active]]);
    return h("div.row", h("div.grow", h("div.name", t.slug), sub && h("div.sub", sub)), !active && h("span.badge", capital(t.status)), st, more);
  });
  // Accounts live with the issuer: an admin adds a person to its groups there.
  const issuer = document.body.dataset.issuerAdmin;
  const all = [...pending, ...rows];
  return section("Members", issuer && h("a.btn.ghost", { href: issuer, target: "_blank", rel: "noopener" }, "Add people"), all.length ? h("div.rows", all) : empty("No members yet."));
}

function capacitySection(c) {
  const a = c?.allocatable || {};
  return section("Capacity", null, c ? h("div",
    meter("vCPU", a.vcpu?.committed || 0, a.vcpu?.limit || 0),
    meter("Memory", a.memory_gib?.committed || 0, a.memory_gib?.limit || 0, " GiB"),
    meter("Storage", a.disk_gib?.committed || 0, a.disk_gib?.limit || 0, " GiB")) : empty("Capacity is not available right now."));
}

function nodesSection(nodes, reload) {
  // A site with one node gets that node's fields at the top level.
  const list = nodes.nodes || (nodes.inventory || nodes.error ? [{ ...nodes, name: nodes.name || nodes.inventory?.node || "This node" }] : []);
  const rows = list.map((n) => {
    const st = h("span.sub.status");
    const more = menu("More", [[n.drained ? "Undrain" : "Drain", () => {
      if (!n.drained && !confirm(`Drain ${n.name}? New machines go elsewhere and its machines move away.`)) return;
      act(more, st, () => call(n.drained ? "node_undrain" : "node_drain", { node: n.name }), reload)();
    }]]);
    const sub = n.error ? n.error.message : n.drained ? "Draining" : "";
    return h("div.row", h(n.error ? "span.dot.bad" : n.drained ? "span.dot.busy" : "span.dot"), h("div.grow", h("div.name", n.name), sub && h("div.sub", sub)), st, more);
  });
  return section("Nodes", null, rows.length ? h("div.rows", rows) : empty("No nodes yet."));
}

// The box's host upgrades itself when this is on (carrel upgrade, #1567).
// A site with no nodes, such as the main site, has no host to do it.
function upgradeSection(upgrade, reload) {
  if (!upgrade?.host) return null;
  const st = h("span.sub.status");
  const b = h("button.btn.ghost", {}, upgrade.auto ? "Turn off" : "Turn on");
  b.addEventListener("click", act(b, st, () => call("upgrade_update", { auto: !upgrade.auto }), reload));
  const last = upgrade.last ? `, last run ${upgrade.last.result}${upgrade.last.to ? " " + upgrade.last.to : ""}` : "";
  return section("Upgrades", null, h("div.rows",
    h("div.row", h("div.grow", h("div.name", `Carrel ${upgrade.running?.version || ""}`), h("div.sub", `Automatic upgrades ${upgrade.auto ? "on" : "off"}, ${upgrade.window}${last}`)), st, b)));
}

const two = (n) => String(n).padStart(2, "0");
const stamp = (at) => { const d = new Date(typeof at === "number" ? at * 1000 : at); return `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`; };

function auditSection(audit) {
  const entries = audit.entries || [];
  const shown = h("tbody");
  const fill = (n) => shown.replaceChildren(...entries.slice(0, n).map((e) => h("tr", h("td.num", stamp(e.at).slice(5)), h("td", e.actor_username || e.tenant_slug || e.actor || ""), h("td", e.tool), h("td.hide-phone", e.outcome || ""))));
  fill(10);
  const all = h("button.btn.ghost", { onclick: () => { fill(entries.length); all.remove(); } }, "Show all");
  return section("Audit", null, entries.length ? h("div.table",
    h("table", h("thead", h("tr", h("th", "Time"), h("th", "Who"), h("th", "Action"), h("th.hide-phone", "Outcome"))), shown),
    entries.length > 10 && h("div.row", h("div.grow"), all)) : empty("No audit entries yet."));
}

// errorsSection finds a failure by the id a member quotes, and lists the
// latest that are the site's fault.
function errorsSection(list) {
  const slot = h("div");
  const open = async (id) => {
    slot.replaceChildren(skeleton(2));
    try {
      slot.replaceChildren(errorDetail(await call("error_get", { error_id: id })));
    } catch (e) {
      slot.replaceChildren(h("div.rows", h("div.row", h("div.grow.error", e.message))));
    }
  };
  const find = field({ name: "error_id", placeholder: "Error ID", "aria-label": "Error ID", required: true, pattern: "\\s*[0-9a-f]{32}\\s*", autocomplete: "off", spellcheck: "false" }, ".grow");
  const form = h("form.row", { onsubmit: (e) => { e.preventDefault(); open(find.querySelector("input").value.trim()); } }, find, h("button.btn.outline", { type: "submit" }, "Find"));
  const rows = (list.errors || []).slice(0, 5).map((x) => h("div.row",
    h("div.grow", h("div.name", x.tool || x.route || ""), h("div.sub", `${stamp(Date.parse(x.at) / 1000).slice(5)}, ${x.code}`)),
    h("button.btn.ghost", { onclick: () => open(x.error_id) }, "Details")));
  return section("Errors", null, form, slot, rows.length ? h("div.rows", rows) : empty("No errors in the last 30 days."));
}

function errorDetail(r) {
  const x = r.record || {};
  const op = r.operation;
  const facts = [["ID", r.error_id], ["What", x.tool || x.route || op?.tool], ["Who", x.tenant || op?.tenant], ["Code", x.code || op?.error?.code], ["Message", x.message || op?.error?.message], ["Version", x.version], ["Cause", x.bug?.error]];
  return h("div", h("div.rows", facts.filter(([, v]) => v).map(([k, v]) => h("div.row.fact", h("div.sub", k), h("div.grow", v)))),
    x.bug?.stack && h("details.stacktrace", h("summary", "Stack"), h("pre.block", x.bug.stack)));
}

// orgsSection is the main site's register of organizations: each box that
// runs Carrel on its own machines and domain.
function orgsSection(reload) {
  const slot = h("div");
  const add = h("button.btn.ghost", { onclick: () => modal(slot, "Register organization", orgForm(slot, reload)) }, "Register");
  return section("Organizations", add, slot, later(call("org_list"), (r) => {
    const rows = (r.orgs || []).map((o) => {
      // A box that has not claimed yet shows the button for a new code in
      // place of a badge: the old code stops.
      let renew = null;
      if (!o.claimed) {
        const st = h("span.sub.status");
        const b = h("button.btn.ghost", {}, "New claim code");
        b.addEventListener("click", async () => {
          b.disabled = true;
          try {
            claimShown(slot, await call("org_claim_create", { org: o.name }), reload);
          } catch (err) {
            st.textContent = err.message;
            b.disabled = false;
          }
        });
        renew = [st, b];
      }
      return h("div.row",
        h("div.grow", h("div.name", o.name), h("div.sub", o.origin)),
        h("span.sub.num.hide-phone", stamp(o.created_at).slice(0, 10)),
        ...(renew || [h("span.badge.default", "Claimed")]));
    });
    return rows.length ? h("div.rows", rows) : empty("No organizations yet.");
  }));
}

function orgForm(slot, reload) {
  const name = h("input", { name: "name", placeholder: "Name", "aria-label": "Name", required: true, pattern: "[a-z][a-z0-9-]{0,30}", autocomplete: "off", autocapitalize: "none", spellcheck: "false" });
  const origin = h("input", { name: "origin", type: "url", placeholder: "https://carrel.example.org", "aria-label": "Address", required: true });
  const status = h("span.sub.status");
  const button = h("button.btn.default", { type: "submit" }, "Register");
  setTimeout(() => name.focus());
  return h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      button.disabled = true;
      try {
        claimShown(slot, await call("org_create", { name: name.value.trim(), origin: origin.value.trim() }), reload);
      } catch (err) {
        status.textContent = err.message;
        button.disabled = false;
      }
    },
  }, h("span.field", name), h("span.field.grow", origin), button, h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

// claimShown shows a claim code once, from org_create or org_claim_create.
function claimShown(slot, r, reload) {
  const copy = h("button.btn.outline", { onclick: () => navigator.clipboard?.writeText(r.claim_code).then(() => (copy.textContent = "Copied")) }, "Copy");
  slot.replaceChildren(h("div.rows",
    h("div.row", h("div.grow", h("div.name", `Claim code for ${r.org.name}`), h("div.sub", "Shown once. It works for 7 days."), h("pre.block", r.claim_code)), copy),
    h("div.row", h("div.grow.sub", r.next_action || ""), h("button.btn.ghost", { onclick: reload }, "Done"))));
}

// accountsSection is Members on a site with no issuer: Carrel accounts, each
// with its one next step, and the requests waiting above them.
function accountsSection(accounts, tenants, pending, reload) {
  // A tenant is the account's by subject: a slug folds "." and "_" into "-".
  const bySubject = Object.fromEntries(tenants.map((t) => [t.subject, t]));
  const slot = h("div");
  const rows = accounts.filter((a) => a.state !== "rejected").map((a) => {
    const st = h("span.sub.status");
    const t = bySubject[`user:${a.sub}`];
    const run = (tool, button) => act(button, st, () => call(tool, { username: a.username }), reload);
    const machines = t && !noMachines ? `${t.quota?.used?.machines || 0} machines` : "";
    let sub = "", actions = [];
    if (a.state === "pending") {
      sub = "Signed up, waiting";
      const reject = h("button.btn.outline", {}, "Reject");
      const approve = h("button.btn.default", {}, "Approve");
      reject.addEventListener("click", run("account_reject", reject));
      approve.addEventListener("click", run("account_approve", approve));
      actions = [reject, approve];
    } else if (a.state === "invited") {
      sub = "Invitation sent";
      actions = [h("button.btn.ghost", { onclick: () => invite(slot, a.username, a.admin) }, "New link")];
    } else if (a.state === "revoked") {
      sub = "Revoked";
      const approve = h("button.btn.ghost", {}, "Approve");
      approve.addEventListener("click", run("account_approve", approve));
      actions = [approve];
    } else {
      sub = [a.admin && "Admin", machines, t && t.status !== "active" && capital(t.status)].filter(Boolean).join(", ");
      const self = a.username === document.body.dataset.user;
      // root is the site's own account: its password is set on the server only.
      const more = a.root ? null : menu("More", [
        ["New passkey link", () => invite(slot, a.username, a.admin)],
        t && !noMachines && [t.status === "active" ? "Suspend machines" : "Resume machines", () => {
          const active = t.status === "active";
          if (active && !confirm(`Suspend ${t.slug}? Its machines stop and it cannot change anything until resumed.`)) return;
          act(more, st, () => call(active ? "tenant_suspend" : "tenant_resume", { tenant: t.slug }), reload)();
        }],
        !self && "-",
        !self && ["Revoke", () => {
          if (confirm(`Revoke ${a.username}? They and their agents are signed out at once. Their machines keep running.`)) run("account_revoke", more)();
        }, true],
      ]);
      if (a.root) sub = ["Site owner", sub].filter(Boolean).join(", ");
      actions = more ? [more] : [];
    }
    return h("div.row", h("div.grow", h("div.name", a.username), sub && h("div.sub", sub)), st, ...actions);
  });
  const add = h("button.btn.ghost", { onclick: () => modal(slot, "New account", newAccountForm(slot)) }, "New account");
  const all = [...pending, ...rows];
  return section("Members", add, slot, all.length ? h("div.rows", all) : empty("No accounts yet."));
}

// inlineForm is a one-line form in slot: its fields, a submit button that
// runs submit with the form, and Cancel.
function inlineForm(slot, fields, label, submit) {
  const status = h("span.sub.status");
  const button = h("button.btn.default", { type: "submit" }, label);
  setTimeout(() => fields.find((f) => f.tagName === "INPUT")?.focus());
  return h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      button.disabled = true;
      status.textContent = "";
      try {
        await submit(e.target);
      } catch (err) {
        status.textContent = err.message;
        button.disabled = false;
      }
    },
  }, ...fields.map((f) => f.type === "checkbox" ? f.parentNode || f : h("span.field.grow", f)), button, h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

const text = (name, placeholder, extra = {}) => h("input", { name, placeholder, "aria-label": placeholder, autocomplete: "off", autocapitalize: "none", spellcheck: "false", ...extra });

function check(name, label) {
  const box = h("input", { type: "checkbox", name, id: `check-${name}` });
  return h("label.check", { for: box.id }, box, label).firstChild;
}

// groupsSection lists the site's groups and their members. Clients that ask
// for the groups scope get them in the groups claim.
function groupsSection(reload) {
  const slot = h("div");
  const add = h("button.btn.ghost", {
    onclick: () => modal(slot, "New group", inlineForm(slot, [text("group", "Name", { required: true, pattern: "[a-z0-9][a-z0-9._-]{0,63}" }), text("description", "Description"), check("project", "Project")], "Create",
      async (f) => { await call("group_create", { group: f.group.value.trim(), description: f.description.value.trim(), project: f.project.checked }); reload(); })),
  }, "New group");
  return section("Groups", add, slot, later(call("group_list"), (r) => h("div.rows", (r.groups || []).map((g) => {
    const st = h("span.sub.status");
    const who = g.members.length ? g.members.join(", ") : "No members";
    const member = (tool, key) => () => modal(slot, tool === "add" ? "Add member" : "Remove member", inlineForm(slot, [text("username", "Username", { required: true })], tool === "add" ? "Add" : "Remove",
      async (f) => { await call("group_update", { group: g.name, [key]: [f.username.value.trim()] }); reload(); }));
    const more = menu("More", [
      ["Add member", member("add", "add")],
      g.members.length && ["Remove member", member("remove", "remove")],
      !g.builtin && "-",
      !g.builtin && ["Delete", () => {
        if (confirm(`Delete ${g.name}? Its members leave it.`)) act(more, st, () => call("group_delete", { group: g.name, confirm: g.name }), reload)();
      }, true],
    ]);
    const kind = [g.project && "Project", g.description].filter(Boolean).join(", ");
    return h("div.row", h("div.grow", h("div.name", g.name), h("div.sub", kind ? `${kind}. ${who}` : who)), st, more);
  }))));
}

// clientsSection lists the applications that sign people in here, and
// registers one: its secret shows once.
function clientsSection(reload) {
  const slot = h("div");
  const add = h("button.btn.ghost", {
    onclick: () => modal(slot, "New client", inlineForm(slot, [text("name", "Name", { required: true }), text("redirect", "Redirect URI", { type: "url", required: true }), check("public", "Public")], "Register",
      async (f) => {
        const r = await call("client_create", { name: f.name.value.trim(), redirect_uris: [f.redirect.value.trim()], auth_method: f.public.checked ? "none" : "client_secret_basic" });
        const lines = [`Issuer: ${r.issuer}`, `Client ID: ${r.client.client_id}`, r.client_secret && `Client secret: ${r.client_secret}`].filter(Boolean).join("\n");
        const copy = h("button.btn.outline", { onclick: () => navigator.clipboard?.writeText(lines).then(() => (copy.textContent = "Copied")) }, "Copy");
        slot.replaceChildren(h("div.rows", h("div.row", h("div.grow", h("div.name", r.client.name), h("div.sub", r.client_secret ? "The secret shows only now" : "Public client: no secret"), h("pre.block", lines)), copy,
          h("button.btn.ghost", { onclick: reload }, "Done"))));
      })),
  }, "New client");
  return section("Sign-in clients", add, slot, later(call("client_list"), (r) => {
    const rows = (r.clients || []).map((c) => {
      const st = h("span.sub.status");
      const more = menu("More", [["Delete", () => {
        if (confirm(`Delete ${c.name}? It can no longer sign anyone in, and its tokens stop at once.`)) act(more, st, () => call("client_delete", { client_id: c.client_id }), reload)();
      }, true]]);
      return h("div.row", h("div.grow", h("div.name", c.name), h("div.sub", c.client_id)), st, more);
    });
    return rows.length ? h("div.rows", rows) : empty("No clients yet.");
  }));
}

// newAccountForm asks for a username and whether the person is an admin.
function newAccountForm(slot) {
  const name = h("input", { name: "username", placeholder: "Username", "aria-label": "Username", required: true, autocomplete: "off", autocapitalize: "none", spellcheck: "false" });
  const admin = h("input", { type: "checkbox", name: "admin", id: "new-admin" });
  const status = h("span.sub.status");
  setTimeout(() => name.focus());
  return h("form.inline", {
    onsubmit: (e) => {
      e.preventDefault();
      invite(slot, name.value.trim(), admin.checked, status);
    },
  }, h("span.field.grow", name), h("label.check", { for: "new-admin" }, admin, "Admin"), h("button.btn.default", { type: "submit" }, "Invite"), h("button.btn.ghost", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

// invite makes a passkey link for username and shows it to copy.
async function invite(slot, username, admin, status) {
  try {
    const r = await call("account_create", { username, admin: !!admin });
    const link = r.invite_url;
    const copy = h("button.btn.outline", { onclick: () => navigator.clipboard?.writeText(link).then(() => (copy.textContent = "Copied")) }, "Copy");
    slot.replaceChildren(h("div.rows", h("div.row", h("div.grow", h("div.name", `Link for ${username}`), h("div.sub", "Good once, for 48 hours"), h("pre.block", link)), copy,
      h("button.btn.ghost", { onclick: () => adminPage() }, "Done"))));
  } catch (e) {
    if (status) status.textContent = e.message;
    else slot.replaceChildren(h("div.rows", h("div.row", h("div.grow.error", e.message))));
  }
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

const route = location.pathname.match(/^\/m\/([^/]+)$/);
if (!noSidebar()) {
  const { default: build } = await import(`/web/console.js${new URL(import.meta.url).search}`);
  const pages = build({ h, call, modal, menu, empty, failed, skeleton, tools, to, app });
  const here = pages.page(route ? "/" : location.pathname);
  const draw = () => document.querySelector("main > .side").replaceChildren(...pages.sidebar(tools.all, here));
  if (tools.all.size) draw();
  tools.ready.then(draw, () => {});
  for (const a of document.querySelectorAll('.trail a[href="/"]')) a.href = to("/");
  projects().catch(() => {});
  if (location.pathname.startsWith("/r/")) {
    if (!tools.all.size) await tools.ready.catch((e) => app.replaceChildren(failed(e.message, () => location.reload())));
    if (!here) app.replaceChildren(empty("No such page."));
    else {
      document.title = `${here.title} | Carrel`;
      document.querySelector(".trail li:last-child .cornerlink").textContent = here.title;
      if (tools.all.size) pages.resource(here);
    }
  }
}
if (route) machinePage(decodeURIComponent(route[1]));
else if (location.pathname === "/admin") adminPage();
else if (!location.pathname.startsWith("/r/")) overview();
