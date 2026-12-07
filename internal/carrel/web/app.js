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
      call("capacity_get").catch(() => null),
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
        return h("div.row", h(`span.${s.dot.replace(" ", ".")}`), h("div.grow", h("div.name", m.name), h("div.sub", size(m))), h("span.sub", s.word));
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

overview();
