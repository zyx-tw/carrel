// The console's sidebar and its generated pages (#1754): one page per kind of
// resource. A page names the tool that lists it and the actions on it; the
// rows, the forms and the results come from what GET /v1/tools says of each
// tool, so a new argument shows without a change here. cmd/carrel-actions
// reads the action("...") calls below as what the pages offer, in full.

const action = (tool, label, more = {}) => ({ tool, label, ...more });
const upper = (s) => String(s || "").toUpperCase();
const listed = (v) => (Array.isArray(v) ? v.map((x) => (typeof x === "object" ? x.name || x.machine || "" : x)).join(", ") : v || "");

// A page: the arg that names one of its objects in other tools and the field
// that holds it, its row as [title, details, state], the actions of the page
// (head, the first is the main one) and of a row. show lists the optional
// arguments a form opens with; the others are under More options.
const groups = [
  { title: "Machines", pages: [{ path: "/", title: "Machines" }] },
  { title: "Network", pages: [
    { path: "/r/ports", title: "Ports", list: action("port_list"), arg: "port_id", field: "id",
      row: (p) => [`${p.machine || p.vip || ""}, ${upper(p.proto)} ${p.port}`, p.endpoint || `Public port ${p.public_port}`],
      head: [action("port_create", "Open a port", { show: ["machine"] }), action("port_request", "Request a fixed port", { show: ["public_port", "machine", "port", "proto"] })],
      actions: [action("port_delete", "Close")] },
    { path: "/r/domains", title: "Domains", list: action("domain_list"), arg: "domain", field: "name",
      row: (d) => [d.name, [d.machine || d.vip || d.service, d.target_port && `port ${d.target_port}`].filter(Boolean).join(", "), d.state],
      head: [action("domain_create", "Add a domain", { show: ["machine", "sub", "target_port"] }), action("domain_request", "Request another name", { show: ["machine", "target_port"] })],
      actions: [action("domain_update", "Change proxying"), action("domain_transfer", "Transfer"), action("domain_delete", "Remove")] },
    { path: "/r/connections", title: "Connections", list: action("peer_list"), arg: "peer_id", field: "id",
      row: (p) => [`${[p.from_tenant, p.from_machine].filter(Boolean).join(", ")} to ${p.machine}`, `${upper(p.proto) || "TCP"} ${p.port}`],
      head: [action("peer_create", "Allow a connection", { show: ["from_machine"] })],
      actions: [action("peer_delete", "Remove")] },
    { path: "/r/networks", title: "Networks", list: action("network_list"), arg: "network", field: "name",
      row: (n) => [n.name, [n.cidr, capital(n.mode)].filter(Boolean).join(", ")],
      head: [action("network_create", "New network", { show: ["cidr"] })],
      actions: [action("machine_nic_attach", "Attach a machine"), action("network_delete", "Delete")] },
    { path: "/r/virtual-ips", title: "Virtual IPs", list: action("vip_list"), arg: "vip", field: "name",
      row: (v) => [v.name, [v.address, listed(v.machines)].filter(Boolean).join(", "), v.state],
      head: [action("vip_create", "New virtual IP")],
      actions: [action("vip_delete", "Delete")] },
    { path: "/r/public-ips", title: "Public IPs", list: action("public_ip_list"), arg: "address", field: "address",
      row: (a) => [a.address, [listed(a.machine), listed(a.ports)].filter(Boolean).join(", "), a.state],
      head: [action("public_ip_request", "Request a public IP")],
      actions: [action("public_ip_attach", "Attach to a machine", { show: ["ports"] }), action("public_ip_delete", "Give back")] },
    { path: "/r/vpn", title: "VPN", list: action("vpn_client_list"), arg: "vpn_client", field: "name",
      row: (c) => [c.name, [c.address, c.expires_at && `until ${when(c.expires_at)}`].filter(Boolean).join(", "), c.state],
      head: [action("vpn_client_create", "Add a computer", { show: ["hours"] })],
      actions: [action("vpn_client_delete", "Remove")] },
  ] },
];
const pages = groups.flatMap((g) => g.pages);

// Where the choices of an argument come from: the list of that resource.
const sources = { machine: ["machine_list", "name"], from_machine: null };
for (const p of pages) if (p.arg && !p.arg.endsWith("_id")) sources[p.arg] = [p.list.tool, p.field];

// The envelope of every change. The page sets the tenant and follows the work.
const envelope = ["tenant", "idempotency_key", "dry_run", "detail", "wait_seconds"];
// What a result says about the call, not about the thing.
const noise = ["ok", "operation", "operations", "dry_run", "reserved", "resource_changes", "delta", "quota_before", "quota_after", "changed", "suggestions", "site", "readiness", "state", "id", "verification"];
const words = { proto: "Protocol", sub: "Subdomain", cidr: "Address range (CIDR)", vip: "Virtual IP", hours: "Hours it works", public_key: "WireGuard public key", from_tenant: "From account or project", from_machine: "From machine", name: "Name", proxied: "Through Cloudflare", address: "Public IP" };
const capital = (s) => (s ? String(s)[0].toUpperCase() + String(s).slice(1).replaceAll("_", " ") : "");
const label = (name) => words[name] || capital(name);
const when = (at) => new Date(typeof at === "number" ? at * 1000 : at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export default function ({ h, call, modal, menu, empty, failed, skeleton, tools, to, app }) {
  // A network or a port holds no data, so its tool is not marked destructive.
  const dangerous = (name) => name.endsWith("_delete") || !!tools.all.get(name).annotations?.destructiveHint;
  const offered = (all, list) => (list || []).filter((a) => all.has(a.tool));

  // sidebar is every page the account has a tool for; on a phone it folds
  // behind a button with the page's name.
  function sidebar(all, here) {
    const links = () => h("nav", { "aria-label": "Console" }, groups.map((g) => {
      const open = g.pages.filter((p) => !p.list || all.has(p.list.tool));
      return open.length ? h("div", h("div.sub", g.title), open.map((p) => h("a", { href: to(p.path), "aria-current": p === here && "page" }, p.title))) : null;
    }));
    return [links(), h("details.menu.pick", h("summary.btn.outline", `${here?.title || "Menu"} ▾`), h("div.window", links()))];
  }

  // follow waits for the work a call started and returns its result.
  async function follow(result) {
    let op = result.operation || (result.operations?.length === 1 ? result.operations[0] : null);
    while (op && !op.done) {
      const r = await call("operation_get", { operation_id: op.id, wait_seconds: 20 }).catch(() => null);
      op = r?.operations?.[0] || op;
      if (!r) await new Promise((ok) => setTimeout(ok, 5000));
    }
    if (op && op.state !== "succeeded") throw new Error(`${(op.error?.message || "It failed").replace(/\.$/, "")}. Error ID ${op.error?.error_id || op.id}`);
    return op ? { ...result, ...op.result } : result;
  }

  // facts shows a result as name and value, long text to copy.
  function facts(value) {
    const out = [];
    const add = (name, v) => {
      if (v === null || v === undefined || v === "" || (Array.isArray(v) && !v.length)) return;
      if (typeof v === "object" && !Array.isArray(v)) {
        for (const [k, x] of Object.entries(v)) if (!noise.includes(k)) add(k, x);
        return;
      }
      const text = Array.isArray(v) ? (typeof v[0] === "object" ? JSON.stringify(v, null, 2) : v.join("\n")) : typeof v === "boolean" ? (v ? "Yes" : "No") : name.endsWith("_at") ? when(v) : String(v);
      if (text.includes("\n") || text.length > 48) {
        const copy = h("button.btn.ghost", { type: "button", onclick: () => navigator.clipboard?.writeText(text).then(() => (copy.textContent = "Copied")) }, "Copy");
        out.push(h("div.fact-long", h("div.line", h("span.sub", label(name)), copy), h("pre.block", text)));
      } else out.push(h("div.row.fact", h("span.sub", label(name)), h("div.grow", text)));
    };
    add("", value);
    return out;
  }

  // input is the control of one argument: a choice, a list, JSON or text. now
  // is the value an update changes; without one, an update leaves it alone.
  async function input(name, schema, { required, shown, update, now }) {
    const common = { name, required };
    const types = [schema.type].flat();
    const yesNo = types.includes("boolean") && (required || update);
    if (types.includes("boolean") && !yesNo) return h("label.check", h("input", { name, type: "checkbox", checked: schema.default === true }), h("span", label(name)));
    let choices = yesNo ? [["true", "Yes"], ["false", "No"]] : schema.enum?.map((v) => [v, ["tcp", "udp"].includes(v) ? upper(v) : capital(v)]);
    const source = sources[name];
    if (!choices && source && types.includes("string")) {
      const [tool, field] = source;
      const list = await call(tool).then((r) => r[tools.all.get(tool)?.output?.list] || [], () => []);
      if (list.length) choices = list.map((x) => [x[field], x[field]]);
    }
    let control;
    if (choices) {
      const first = String(now ?? (update ? "" : schema.default) ?? (required && !yesNo ? choices[0][0] : ""));
      control = h("select", { ...common, "data-kind": yesNo ? "bool" : "text" }, (!required || !first) && h("option", { value: "" }, update && !required ? "Leave as it is" : shown || required ? "Choose one" : "None"), choices.map(([v, text]) => h("option", { value: v, selected: v === first }, text)));
      control.value = first;
    } else if (types.includes("array") || types.includes("object") || !schema.type) {
      const json = types.includes("object") || (types.includes("array") && schema.items?.type !== "string" && schema.items?.type !== "integer");
      control = h("textarea", { ...common, rows: 3, spellcheck: "false", "data-kind": json ? "json" : "lines" });
    } else {
      const number = types.includes("integer") || types.includes("number");
      control = h("input", { ...common, type: number ? "number" : "text", min: schema.minimum, max: schema.maximum, step: types.includes("number") ? "any" : undefined,
        maxlength: schema.maxLength, autocomplete: "off", autocapitalize: "none", spellcheck: "false", "data-kind": number ? "number" : "text" });
      if (schema.default !== undefined && !update) control.value = schema.default;
    }
    if (now !== undefined && !choices) control.value = Array.isArray(now) ? now.join("\n") : typeof now === "object" ? JSON.stringify(now, null, 2) : now;
    control.dataset.was = update && !required ? control.value : "";
    return h("label.named", h("span", label(name)), h("span.field", control));
  }

  function read(form, properties) {
    const args = {};
    for (const el of form.querySelectorAll("[name]")) {
      const { name } = el;
      if (el.type === "checkbox") {
        if (el.checked !== (properties[name].default === true)) args[name] = el.checked;
        continue;
      }
      const text = el.value.trim();
      if (text === el.dataset.was.trim()) continue; // empty, or as it was
      if (el.dataset.kind === "bool") args[name] = text === "true";
      else if (!text) args[name] = el.dataset.kind === "lines" ? [] : el.dataset.kind === "text" ? "" : null;
      else if (el.dataset.kind === "number") args[name] = Number(text);
      else if (el.dataset.kind === "lines") args[name] = text.split(/[\n,]+/).map((s) => s.trim()).filter(Boolean).map((s) => (properties[name].items?.type === "integer" ? Number(s) : s));
      else if (el.dataset.kind === "json") {
        // Text stays text where the argument takes more than one shape.
        if (!properties[name].type && !/^[[{]/.test(text)) args[name] = text;
        else try { args[name] = JSON.parse(text); } catch { throw new Error(`${label(name)} is not JSON`); }
      } else args[name] = text;
    }
    return args;
  }

  // open shows an action's form, runs it and shows what came out of it. given
  // are the arguments the row already answers.
  async function open(a, given, subject, after, row = {}) {
    const tool = tools.all.get(a.tool);
    const { properties = {}, required = [] } = tool.inputSchema;
    const names = Object.keys(properties).filter((n) => !envelope.includes(n) && !(n in given));
    const main = names.filter((n) => (required.includes(n) || a.show?.includes(n)) && n !== "confirm");
    const rest = names.filter((n) => !main.includes(n) && n !== "confirm");
    const controls = (list) => Promise.all(list.map((n) => input(n, properties[n], { required: required.includes(n), shown: a.show?.includes(n), update: a.tool.endsWith("_update"), now: a.tool.endsWith("_update") ? row[n] : undefined })));
    const danger = dangerous(a.tool);
    const slot = h("div");
    document.body.append(slot); // the page under it is drawn again
    const close = () => { slot.remove(); };
    const status = h("span.sub.status.error", { role: "status" });
    const submit = h(danger ? "button.btn.destructive" : "button.btn.default", { type: "submit" }, a.label);
    const confirm = names.includes("confirm") && h("label.named", h("span", subject ? `Type ${subject} to confirm` : "Confirm"), h("span.field", h("input", { name: "confirm", "data-was": "", required: required.includes("confirm"), autocomplete: "off", autocapitalize: "none", spellcheck: "false" })));
    const form = h("form.inline", {
      onsubmit: async (e) => {
        e.preventDefault();
        status.textContent = "";
        submit.disabled = true;
        submit.textContent = "Working…";
        try {
          const args = { ...given, ...read(form, properties) };
          if ("wait_seconds" in properties) args.wait_seconds = 0;
          const shown = facts(await follow(await call(a.tool, args)));
          after();
          if (/_(delete|detach)$/.test(a.tool) || !shown.length) return close();
          form.replaceChildren(h("div.rows", shown), h("button.btn.default", { type: "button", onclick: close }, "Done"));
        } catch (err) {
          status.textContent = err.message;
          submit.disabled = false;
          submit.textContent = a.label;
        }
      },
    }, await controls(main), rest.length ? h("details.options", h("summary", "More options"), h("div.stacked", await controls(rest))) : null, confirm, status, submit, h("button.btn.ghost", { type: "button", onclick: close }, "Cancel"));
    modal(slot, subject ? `${a.label}: ${subject}` : a.label, form).addEventListener("close", close);
  }

  const dot = (word) => (["failed", "error", "conflict", "expired"].includes(word) ? "span.dot.bad" : !word || ["ready", "active", "assigned", "attached", "approved", "deleted", "verified"].includes(word) ? "span.dot" : "span.dot.busy");

  function rowMenu(title, actions) {
    const d = menu("⋯", actions);
    d.firstChild.setAttribute("aria-label", `Actions for ${title}`);
    return d;
  }

  // resource is the page of one kind: its objects and what can be done.
  async function resource(page) {
    const reload = () => resource(page);
    const [first, ...others] = offered(tools.all, page.head);
    const list = h("div", skeleton(3));
    const main = first && h("button.btn.default", { onclick: () => open(first, {}, "", reload) }, first.label);
    const more = others.length ? menu("More", others.map((a) => [a.label, () => open(a, {}, "", reload)])) : null;
    app.replaceChildren(h("div.hero", h("div.head", h("h1.headline", page.title), h("div.actions", more, main))), list);
    app.removeAttribute("aria-busy");
    let result;
    try {
      result = await call(page.list.tool);
    } catch (e) {
      list.replaceChildren(failed(e.message, reload));
      return;
    }
    const key = tools.all.get(page.list.tool).output.list;
    const rows = (result[key] || []).map((x) => {
      const [title, details, state] = page.row(x);
      const subject = String(x[page.field]);
      const actions = offered(tools.all, page.actions).map((a) => [a.label, () => open(a, { [page.arg]: x[page.field] }, page.arg.endsWith("_id") ? title : subject, reload, x), dangerous(a.tool)]);
      return h("div.row", h(dot(state)), h("div.grow", h("div.name", title), details && h("div.sub", details)), state && h("span.sub", capital(state)),
        actions.length ? rowMenu(title, actions) : null);
    });
    list.replaceChildren(rows.length ? h("div.rows", rows) : empty(`No ${page.title.replace(/^[A-Z](?=[a-z])/, (c) => c.toLowerCase())} yet.`));
  }

  return { sidebar, resource, page: (path) => pages.find((p) => p.path === path) };
}
