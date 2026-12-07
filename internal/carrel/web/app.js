// The site's own pages. Every button calls a tool through POST /v1/tools/<name>,
// the same tools a member's agent calls on /mcp. Nothing here talks to any
// other API. Text from the server is always set as text, never as HTML.

const app = document.getElementById("app");

// call runs one tool with the session cookie. A missing or ended session goes
// back to the home page to sign in again.
async function call(name, args = {}) {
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
  if (!body.ok) throw new Error(body.error?.message || "The request failed");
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
  return h("div.box", h("div.row", h("div.grow.error", message), h("button", { onclick: retry }, "Try again")));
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
  app.setAttribute("aria-busy", "true");
  let who, machines, ops, capacity;
  try {
    [who, machines, ops, capacity] = await Promise.all([
      call("whoami"),
      call("machine_list"),
      call("operation_list", { state: "unfinished" }),
      call("capacity_get").then((r) => r.capacity).catch(() => null),
    ]);
  } catch (e) {
    app.replaceChildren(failed(e.message, overview));
    app.removeAttribute("aria-busy");
    return;
  }
  const tenant = who.tenants?.find((t) => t.slug === who.default_tenant) || who.tenants?.[0];
  const form = h("div");
  const head = h("div.head", h("h1", "Machines"), h("button.primary", { onclick: () => form.replaceChildren(createForm(form)) }, "New machine"));
  const running = (ops.operations || []).filter((o) => !o.done);
  const banners = running.map((op) => {
    wait(op, overview);
    return h("div.banner", h("span.dot.busy"), h("div.grow", h("span.name", doing(op))));
  });
  const list = machines.machines || [];
  const rows = list.length
    ? h("div.box", list.map((m) => {
        const s = state(m);
        return h("a.row", { href: `/m/${encodeURIComponent(m.name)}` }, h(`span.${s.dot.replace(" ", ".")}`), h("div.grow", h("div.name", m.name), h("div.sub", size(m))), h("span.sub", s.word));
      }))
    : h("div.box", h("div.note", "No machines yet."));
  const side = h("div.stack", quota(tenant), site(capacity));
  app.replaceChildren(head, form, ...banners, h("div.grid", h("section", rows), side));
  app.removeAttribute("aria-busy");
}

function createForm(slot) {
  const name = h("input", { name: "name", placeholder: "Name", required: true, pattern: "[a-z][a-z0-9-]{0,31}", "aria-label": "Machine name", autocomplete: "off" });
  const status = h("span.sub");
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
  }, name, h("button.primary", { type: "submit" }, "Create"), h("button.quiet", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
  setTimeout(() => name.focus());
  return form;
}

const dimensions = [["vcpu", "vCPU", 1], ["memory_mb", "Memory", 1024], ["disk_gb", "Disk", 1]];

function meter(label, used, limit, unit = "", gray = false) {
  const pct = limit ? Math.min(100, Math.round((used / limit) * 100)) : 0;
  return h("div.meter",
    h("div.line", h("span", label), h("span.num", `${Math.round(used)} of ${Math.round(limit)}${unit}`)),
    h(gray ? "div.bar.gray" : "div.bar", { role: "meter", "aria-label": label, "aria-valuenow": Math.round(used), "aria-valuemax": Math.round(limit) }, h("i", { style: { width: `${pct}%` } })));
}

function quota(tenant) {
  const q = tenant?.quota || {};
  const slot = h("div");
  const box = h("div.box", dimensions.map(([k, label, div]) => meter(label, (q.used?.[k] || 0) / div, (q.limit?.[k] || 0) / div, div > 1 ? " GiB" : k === "disk_gb" ? " GiB" : "")));
  return h("section", h("h2", "Quota", h("button.quiet", { onclick: () => slot.replaceChildren(requestForm(slot, tenant)) }, "Request more")), slot, box);
}

function requestForm(slot, tenant) {
  const dim = h("select", { name: "dimension", "aria-label": "What" }, dimensions.map(([k, label]) => h("option", { value: k }, label)));
  const amount = h("input", { name: "amount", type: "number", min: 1, required: true, placeholder: "New total", "aria-label": "New total", class: "narrow" });
  const reason = h("input", { name: "reason", required: true, placeholder: "Reason", "aria-label": "Reason" });
  const status = h("span.sub");
  return h("form.inline", {
    onsubmit: async (e) => {
      e.preventDefault();
      const div = dimensions.find(([k]) => k === dim.value)[2];
      try {
        await call("quota_request", { tenant: tenant?.slug, dimension: dim.value, amount: Number(amount.value) * div, reason: reason.value });
        slot.replaceChildren(h("div.note", "Sent. An admin decides."));
      } catch (err) {
        status.textContent = err.message;
      }
    },
  }, dim, amount, reason, h("button.primary", { type: "submit" }, "Send"), h("button.quiet", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

function site(c) {
  if (!c) return h("section", h("h2", "Site"), h("div.box", h("div.note", "Capacity is not available right now.")));
  const a = c.allocatable || {};
  const blocked = c.policy?.storage_admission_blocked;
  return h("section", h("h2", "Site"), h("div.box",
    h("div.row", h(blocked ? "span.dot.busy" : "span.dot"), h("div.grow", "Free to create"), h("span.sub", blocked ? "Storage full" : "Normal")),
    meter("vCPU", a.vcpu?.committed || 0, a.vcpu?.limit || 0, "", true),
    meter("Memory", a.memory_gib?.committed || 0, a.memory_gib?.limit || 0, " GiB", true)));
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
  document.querySelector("header.top a.crumb").replaceChildren(h("span", "Machines"), h("span", { "aria-hidden": "true" }, "/"), h("span", name));
  document.querySelector('nav a[aria-current]')?.removeAttribute("aria-current");
  app.setAttribute("aria-busy", "true");
  let m, domains, ports, apps, snaps;
  try {
    const [g, d, p, a, s] = await Promise.all([
      call("machine_get", { machine: name }),
      call("domain_list").catch(() => ({ domains: [] })),
      call("port_list").catch(() => ({ ports: [] })),
      call("app_list").catch(() => ({ apps: [] })),
      call("snapshot_list", { machine: name }).catch((e) => ({ error: e.message })),
    ]);
    m = g.machines?.[0];
    domains = (d.domains || []).filter((x) => x.machine === name);
    ports = (p.ports || []).filter((x) => x.machine === name);
    apps = (a.apps || []).filter((x) => x.machine === name);
    snaps = s;
  } catch (e) {
    app.replaceChildren(failed(e.message, () => machinePage(name)));
    app.removeAttribute("aria-busy");
    return;
  }
  const reload = () => machinePage(name);
  const status = h("span.sub");
  const slot = h("div");
  const s = state(m);
  const on = running(m);
  const power = h("button.primary", {}, on ? "Shut down" : "Start");
  power.addEventListener("click", act(power, status, () => call("machine_power", { machine: name, action: on ? "shutdown" : "start", wait_seconds: 0 }), reload));
  const more = h("select", { "aria-label": "More actions", onchange: (e) => { const v = e.target.value; e.target.value = ""; moreAction(v); } },
    h("option", { value: "" }, "More"),
    on && h("option", { value: "reboot" }, "Reboot"),
    on && h("option", { value: "stop" }, "Force stop"),
    h("option", { value: "rename" }, "Rename"),
    h("option", { value: "delete" }, "Delete"));
  function moreAction(v) {
    if (v === "reboot" || v === "stop") act(more, status, () => call("machine_power", { machine: name, action: v, wait_seconds: 0 }), reload)();
    if (v === "rename") slot.replaceChildren(typedForm(slot, "New name", "Rename", async (value) => {
      await call("machine_rename", { machine: name, name: value, confirm: name });
      location.href = `/m/${encodeURIComponent(value)}`;
    }));
    if (v === "delete") slot.replaceChildren(typedForm(slot, `Type ${name} to delete it and its disks`, "Delete", async (value) => {
      await call("machine_delete", { machine: name, confirm: value, wait_seconds: 0 });
      location.href = "/";
    }));
  }
  const head = h("div.head", h("div.title", h(`span.${s.dot.replace(" ", ".")}`), h("span.name", s.word), h("span.muted", size(m))), h("div.actions", status, power, more));

  const command = m.ssh || m.ssh_short || "";
  const copy = h("button", { onclick: () => navigator.clipboard?.writeText(command).then(() => (copy.textContent = "Copied")) }, "Copy");
  const consoleStatus = h("span.sub");
  const open = h("button.quiet", {}, "Open console");
  open.addEventListener("click", async () => {
    try {
      const r = await call("machine_console_create", { machine: name });
      const url = r.url || r.console?.url;
      if (url) window.open(url, "_blank", "noopener");
    } catch (e) {
      consoleStatus.textContent = e.message;
    }
  });
  const ssh = h("section", h("h2", "SSH", h("span", consoleStatus, open)),
    h("div.box", command ? h("div.row", h("pre", command), copy) : h("div.note", "No SSH for this machine.")));

  const rows = [];
  for (const d of domains) {
    const b = h("button.quiet", {}, "Remove");
    const st = h("span.sub");
    b.addEventListener("click", act(b, st, () => call("domain_delete", { domain: d.name, wait_seconds: 0 }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", d.url || d.name), h("div.sub", `Domain, port ${d.target_port}`)), st, b));
  }
  for (const a of apps) {
    const b = h("button.quiet", {}, "Roll back");
    const st = h("span.sub");
    b.addEventListener("click", act(b, st, () => call("app_rollback", { app: a.name }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", a.name), h("div.sub", `App, ${a.branch || ""}`)), st, a.previous && b));
  }
  for (const p of ports) {
    const b = h("button.quiet", {}, "Remove");
    const st = h("span.sub");
    b.addEventListener("click", act(b, st, () => call("port_delete", { port_id: p.id, wait_seconds: 0 }), reload));
    rows.push(h("div.row", h("div.grow", h("div.name", `${(p.proto || "tcp").toUpperCase()} ${p.public_port} to ${p.port}`), h("div.sub", p.endpoint || "Public port")), st, b));
  }
  const services = h("section", h("h2", "Services"), h("div.box", rows.length ? rows : h("div.note", "Nothing published.")));

  const snapStatus = h("span.sub");
  const take = h("button.quiet", {}, "Take snapshot");
  const snapSlot = h("div");
  take.addEventListener("click", () => snapSlot.replaceChildren(typedForm(snapSlot, "Snapshot name", "Take", async (value) => {
    const r = await call("snapshot_create", { machine: name, name: value });
    const op = r.operation || r.operations?.[0];
    if (op && !op.done) await wait(op, () => {});
    reload();
  })));
  const list = snaps.error ? [h("div.note", snaps.error)] : (snaps.snapshots || []).map((n) => {
    const label = typeof n === "string" ? n : n.name;
    const b = h("button.quiet", {}, "Restore");
    const st = h("span.sub");
    b.addEventListener("click", () => {
      if (!confirm(`Restore ${label}? Changes made after it are lost, and the machine restarts.`)) return;
      act(b, st, () => call("snapshot_rollback", { machine: name, name: label, confirm: label }), reload)();
    });
    return h("div.row", h("div.grow", h("div.name", label)), st, b);
  });
  const snapshots = h("section", h("h2", "Snapshots", h("span", snapStatus, take)), snapSlot, h("div.box", list.length ? list : h("div.note", "No snapshots.")));

  app.replaceChildren(head, slot, h("div.grid", h("div.stack", ssh, services), snapshots));
  app.removeAttribute("aria-busy");
}

// typedForm asks for one value and runs submit with it.
function typedForm(slot, placeholder, label, submit) {
  const input = h("input", { name: "name", placeholder, "aria-label": placeholder, required: true, autocomplete: "off" });
  const status = h("span.sub");
  const button = h("button.primary", { type: "submit" }, label);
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
  }, input, button, h("button.quiet", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
  setTimeout(() => input.focus());
  return form;
}

// ---- Admin: requests and members, capacity, nodes, audit ----

async function adminPage() {
  app.setAttribute("aria-busy", "true");
  let requests, tenants, capacity, nodes, audit, accounts, upgrade;
  try {
    [requests, tenants, capacity, nodes, audit, accounts, upgrade] = await Promise.all([
      call("request_list", { all: true }),
      call("tenant_list"),
      call("capacity_get").then((r) => r.capacity).catch(() => null),
      call("node_list").catch((e) => ({ error: e.message })),
      call("audit_list", { all: true }).catch((e) => ({ error: e.message })),
      "accounts" in document.body.dataset ? call("account_list").then((r) => r.accounts) : null,
      call("upgrade_get").catch(() => null),
    ]);
  } catch (e) {
    app.replaceChildren(failed(e.message, adminPage));
    app.removeAttribute("aria-busy");
    return;
  }
  const reload = () => adminPage();
  const slugs = Object.fromEntries((tenants.tenants || []).map((t) => [t.n, t.slug]));

  const pending = (requests.requests || []).filter((r) => r.status === "pending").map((r) => {
    const st = h("span.sub");
    const approve = h("button.primary", {}, "Approve");
    const reject = h("button", {}, "Reject");
    approve.addEventListener("click", act(approve, st, () => call("request_approve", { request_id: r.id }), reload));
    reject.addEventListener("click", act(reject, st, () => call("request_reject", { request_id: r.id }), reload));
    const what = r.kind === "quota" ? `${r.dimension} ${r.amount}` : r.name || r.port || r.kind;
    return h("div.row", h("div.grow", h("div.name", `${slugs[r.tenant_n] || "?"} asks for ${what}`), h("div.sub", r.reason || "")), st, reject, approve);
  });
  const members = (tenants.tenants || []).map((t) => {
    const used = t.quota?.used || {};
    const limit = t.quota?.limit || {};
    const st = h("span.sub");
    const active = t.status === "active";
    const b = h("button.quiet", {}, active ? "Suspend" : "Resume");
    b.addEventListener("click", () => {
      if (active && !confirm(`Suspend ${t.slug}? Its machines stop and it cannot change anything until resumed.`)) return;
      act(b, st, () => call(active ? "tenant_suspend" : "tenant_resume", { tenant: t.slug }), reload)();
    });
    const kind = String(t.subject || "").startsWith("user:") ? "" : "Project, ";
    return h("div.row", h("div.grow", h("div.name", t.slug), h("div.sub", `${kind}${used.machines || 0} machines, ${used.vcpu || 0} of ${limit.vcpu || 0} vCPU`)), h("span.sub", capital(t.status)), st, b);
  });
  let membersBox;
  if (accounts) {
    membersBox = accountsSection(accounts, tenants.tenants || [], pending, reload);
  } else {
    // Accounts live with the issuer: an admin adds a person to its groups there.
    const issuer = document.body.dataset.issuerAdmin;
    membersBox = h("section", h("h2", "Members", issuer && h("a.button.quiet", { href: issuer, target: "_blank", rel: "noopener" }, "Add people")), h("div.box", [...pending, ...members].length ? [...pending, ...members] : h("div.note", "No members yet.")));
  }

  const a = capacity?.allocatable || {};
  const capacityBox = h("section", h("h2", "Capacity"), capacity ? h("div.box",
    meter("vCPU", a.vcpu?.committed || 0, a.vcpu?.limit || 0),
    meter("Memory", a.memory_gib?.committed || 0, a.memory_gib?.limit || 0, " GiB"),
    meter("Storage", a.disk_gib?.committed || 0, a.disk_gib?.limit || 0, " GiB")) : h("div.box", h("div.note", "Capacity is not available right now.")));

  const nodeRows = nodes.error ? [h("div.note", nodes.error)] : (nodes.nodes || []).map((n) => {
    const st = h("span.sub");
    const b = h("button.quiet", {}, n.drained ? "Undrain" : "Drain");
    b.addEventListener("click", () => {
      if (!n.drained && !confirm(`Drain ${n.name}? New machines go elsewhere and its machines move away.`)) return;
      act(b, st, () => call(n.drained ? "node_undrain" : "node_drain", { node: n.name }), reload)();
    });
    const sub = n.error ? n.error.message : n.drained ? "Draining" : "Normal";
    return h("div.row", h(n.error ? "span.dot.off" : n.drained ? "span.dot.busy" : "span.dot"), h("div.grow", h("div.name", n.name), h("div.sub", sub)), st, b);
  });
  const nodesBox = h("section", h("h2", "Nodes"), h("div.box", nodeRows.length ? nodeRows : h("div.note", "No nodes.")));

  // The box's host upgrades itself when this is on (carrel upgrade, #1567).
  // A site with no nodes, such as the main site, has no host to do it.
  let upgradeBox = null;
  if (upgrade?.host) {
    const st = h("span.sub");
    const b = h("button.quiet", {}, upgrade.auto ? "Turn off" : "Turn on");
    b.addEventListener("click", act(b, st, () => call("upgrade_update", { auto: !upgrade.auto }), reload));
    const last = upgrade.last ? `, last run ${upgrade.last.result}${upgrade.last.to ? " " + upgrade.last.to : ""}` : "";
    upgradeBox = h("section", h("h2", "Upgrades"), h("div.box",
      h("div.row", h("div.grow", h("div.name", `Carrel ${upgrade.running?.version || ""}`), h("div.sub", `Automatic upgrades ${upgrade.auto ? "on" : "off"}, ${upgrade.window}${last}`)), st, b)));
  }

  const entries = audit.error ? [] : audit.entries || [];
  const shown = h("tbody");
  const two = (n) => String(n).padStart(2, "0");
  const time = (at) => { const d = new Date(at * 1000); return `${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`; };
  const fill = (n) => shown.replaceChildren(...entries.slice(0, n).map((e) => h("tr", h("td.num", time(e.at)), h("td", e.actor_username || e.tenant_slug || e.actor || ""), h("td", e.tool), h("td.hide-phone", e.outcome || ""))));
  fill(10);
  const all = h("button.quiet", { onclick: () => { fill(entries.length); all.remove(); } }, "Show all");
  const auditBox = h("section", h("h2", "Audit"), h("div.box", audit.error ? h("div.note", audit.error) : [
    h("table", h("thead", h("tr", h("th", "Time"), h("th", "Who"), h("th", "Action"), h("th.hide-phone", "Outcome"))), shown),
    entries.length > 10 && h("div.row.center", all),
  ]));

  app.replaceChildren(h("div.head", h("h1", "Admin")), h("div.grid", h("div.stack", membersBox, auditBox), h("div.stack", capacityBox, nodesBox, upgradeBox)));
  app.removeAttribute("aria-busy");
}

// accountsSection is Members on a site with no issuer: Carrel accounts, each
// with its one next step, and the requests waiting above them.
function accountsSection(accounts, tenants, pending, reload) {
  // A tenant is the account's by subject: a slug folds "." and "_" into "-".
  const bySubject = Object.fromEntries(tenants.map((t) => [t.subject, t]));
  const slot = h("div");
  const rows = accounts.filter((a) => a.state !== "rejected").map((a) => {
    const st = h("span.sub");
    const t = bySubject[`user:${a.sub}`];
    const run = (tool, button) => act(button, st, () => call(tool, { username: a.username }), reload);
    const machines = t ? `${t.quota?.used?.machines || 0} machines` : "";
    let sub = "", actions = [];
    if (a.state === "pending") {
      sub = "Signed up, waiting";
      const reject = h("button", {}, "Reject");
      const approve = h("button.primary", {}, "Approve");
      reject.addEventListener("click", run("account_reject", reject));
      approve.addEventListener("click", run("account_approve", approve));
      actions = [reject, approve];
    } else if (a.state === "invited") {
      sub = "Invitation sent";
      const again = h("button.quiet", {}, "New link");
      again.addEventListener("click", () => invite(slot, a.username, a.admin));
      actions = [again];
    } else if (a.state === "revoked") {
      sub = "Revoked";
      const approve = h("button.quiet", {}, "Approve");
      approve.addEventListener("click", run("account_approve", approve));
      actions = [approve];
    } else {
      sub = [a.admin && "Admin", machines, t && t.status !== "active" && capital(t.status)].filter(Boolean).join(", ");
      const self = a.username === document.body.dataset.user;
      const more = h("select", { "aria-label": `More for ${a.username}`, onchange: (e) => { const v = e.target.value; e.target.value = ""; choose(v); } },
        h("option", { value: "" }, "More"),
        !self && h("option", { value: "revoke" }, "Revoke"),
        h("option", { value: "link" }, "New passkey link"),
        t && h("option", { value: "tenant" }, t.status === "active" ? "Suspend machines" : "Resume machines"));
      function choose(v) {
        if (v === "revoke" && confirm(`Revoke ${a.username}? They and their agents are signed out at once. Their machines keep running.`)) run("account_revoke", more)();
        if (v === "link") invite(slot, a.username, a.admin);
        if (v === "tenant") {
          const active = t.status === "active";
          if (active && !confirm(`Suspend ${t.slug}? Its machines stop and it cannot change anything until resumed.`)) return;
          act(more, st, () => call(active ? "tenant_suspend" : "tenant_resume", { tenant: t.slug }), reload)();
        }
      }
      actions = [more];
    }
    return h("div.row", h("div.grow", h("div.name", a.username), h("div.sub", sub)), st, ...actions);
  });
  const add = h("button.quiet", { onclick: () => slot.replaceChildren(newAccountForm(slot)) }, "New account");
  const all = [...pending, ...rows];
  return h("section", h("h2", "Members", add), slot, h("div.box", all.length ? all : h("div.note", "No accounts yet.")));
}

// newAccountForm asks for a username and whether the person is an admin.
function newAccountForm(slot) {
  const name = h("input", { name: "username", placeholder: "Username", "aria-label": "Username", required: true, autocomplete: "off", autocapitalize: "none", spellcheck: "false" });
  const admin = h("input", { type: "checkbox", name: "admin", id: "new-admin" });
  const status = h("span.sub");
  setTimeout(() => name.focus());
  return h("form.inline", {
    onsubmit: (e) => {
      e.preventDefault();
      invite(slot, name.value.trim(), admin.checked, status);
    },
  }, name, h("label.check", { for: "new-admin" }, admin, "Admin"), h("button.primary", { type: "submit" }, "Invite"), h("button.quiet", { type: "button", onclick: () => slot.replaceChildren() }, "Cancel"), status);
}

// invite makes a passkey link for username and shows it to copy.
async function invite(slot, username, admin, status) {
  try {
    const r = await call("account_create", { username, admin: !!admin });
    const link = r.invite_url;
    const copy = h("button", { onclick: () => navigator.clipboard?.writeText(link).then(() => (copy.textContent = "Copied")) }, "Copy");
    slot.replaceChildren(h("div.box", h("div.row", h("div.grow", h("div.name", `Link for ${username}`), h("div.sub", "Good once, for 48 hours"), h("pre", link)), copy,
      h("button.quiet", { onclick: () => adminPage() }, "Done"))));
  } catch (e) {
    if (status) status.textContent = e.message;
    else slot.replaceChildren(h("div.box", h("div.note.error", e.message)));
  }
}

const route = location.pathname.match(/^\/m\/([^/]+)$/);
if (route) machinePage(decodeURIComponent(route[1]));
else if (location.pathname === "/admin") adminPage();
else overview();
