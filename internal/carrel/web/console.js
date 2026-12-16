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
// when says which rows an action is for. quiet closes the form when it worked,
// for a change the page itself shows; leave closes it at once, for long work.
const ended = (o) => ["succeeded", "failed", "cancelled"].includes(o.state);
const groups = [
  { title: "Machines", pages: [
    { path: "/", title: "Machines",
      head: [action("machine_create", "New machine", { show: ["image", "size"], leave: true }), action("deployment_plan", "Preview a deployment"), action("deployment_apply", "Deploy a group"), action("catalog_get", "What this site offers")] },
    { path: "/r/images", title: "Images", list: action("image_list"), arg: "image", field: "name",
      row: (i) => [i.name, [upper(i.kind), i.size_bytes && `${(i.size_bytes / 2 ** 30).toFixed(1)} GiB`].filter(Boolean).join(", "), i.state],
      head: [action("image_import", "Import an image"), action("iso_import", "Import an ISO")],
      actions: [action("image_delete", "Delete")] },
  ] },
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
  { title: "Apps", pages: [
    { path: "/r/apps", title: "Apps", list: action("app_list"), arg: "app", field: "name",
      row: (a) => [a.name, [a.machine, a.repo, a.branch].filter(Boolean).join(", ")],
      head: [action("app_create", "New app", { show: ["branch"] })],
      actions: [action("app_get", "Details"), action("app_logs_get", "Logs"), action("app_deploy", "Deploy a release"), action("app_rollback", "Roll back"), action("env_trust", "Trust a machine's key"), action("app_webhook_rotate", "New webhook secret"), action("app_delete", "Delete")] },
    { path: "/r/services", title: "Services", list: action("service_list"), arg: "service", field: "name",
      row: (s) => [s.name, s.host, s.state],
      head: [action("service_deploy", "New service", { show: ["port"] })],
      actions: [action("service_get", "Details"), action("service_logs_get", "Logs"), action("service_update", "Change"), action("service_rollback", "Roll back"), action("service_schedule_create", "Add a schedule"), action("service_schedule_delete", "Remove a schedule"), action("service_delete", "Delete")] },
    { path: "/r/environment", title: "Environment", none: "No environment sets yet.", list: action("env_list"), arg: "env", field: "name",
      row: (s) => [s.name, [listed(s.keys), s.updated_at && `changed ${when(s.updated_at)}`].filter(Boolean).join(", ")],
      head: [action("env_upload", "New set")],
      actions: [action("env_access_update", "Who may use it"), action("env_delete", "Delete")] },
    { path: "/r/runners", title: "Runners", list: action("runner_list"), arg: "runner", field: "name",
      row: (r) => [r.name, [r.machine, r.url].filter(Boolean).join(", ")],
      head: [action("runner_create", "New runner")],
      actions: [action("runner_delete", "Remove")] },
  ] },
  { title: "Account", pages: [
    { path: "/r/ssh-keys", title: "SSH keys", list: action("ssh_key_list"), arg: "ssh_key_id", field: "id",
      row: (k) => [String(k.key).split(" ").slice(2).join(" ") || String(k.key).split(" ")[0], `added by ${k.by}`],
      head: [action("ssh_key_create", "Add a key")],
      actions: [action("ssh_key_delete", "Remove")] },
    { path: "/r/requests", title: "Requests", list: action("request_list"), arg: "request_id", field: "id",
      row: (r) => [[capital(r.kind), r.name || r.public_port].filter(Boolean).join(": "), r.reason, r.status],
      head: [action("quota_request", "Request more quota"), action("site_request", "Request a site"), action("site_pair", "Pair your own site"), action("site_pair_cancel", "Cancel the pairing")],
      actions: [] },
    { path: "/r/webhooks", title: "Webhooks", list: action("webhook_list"), arg: "webhook", field: "id",
      row: (w) => [w.url, listed(w.types) || "Every event"],
      head: [action("webhook_create", "Add a webhook")],
      actions: [action("webhook_test", "Send a test"), action("webhook_rotate", "New secret"), action("webhook_delete", "Remove")] },
    { path: "/r/activity", title: "Activity", none: "Nothing yet.", list: action("operation_list"), arg: "operation_id", field: "id",
      row: (o) => [`${capital(o.tool)}${o.target ? `: ${o.target}` : ""}`, when(o.created_at), o.state],
      head: [],
      actions: [action("operation_get", "Details"), action("operation_retry", "Try again", { when: (o) => o.state === "failed" }), action("operation_cancel", "Cancel", { when: (o) => !ended(o) })] },
  ] },
];

// The settings of one machine, below its services: what each is now and what
// can be done with it.
const ct = (m) => m.kind === "ct";
const settings = [
  { title: "Size", now: (m) => `${m.cpu} vCPU, ${m.memory_mb / 1024} GiB, ${m.disk_gb} GiB`, actions: [action("machine_update", "Change size", { show: ["cpu", "memory_mb", "disk_gb"], quiet: true })] },
  { title: "Usage", now: () => "", actions: [action("machine_metrics_get", "Show")] },
  { title: "Who may sign in", now: () => "", actions: [action("machine_access_update", "Change", { show: ["grant", "revoke"] }), action("machine_access_reset", "Put a new key in")] },
  { title: "Database access", for: (m) => m.database, now: () => "", actions: [action("database_access_update", "Change", { show: ["grant", "revoke"] })] },
  { title: "Networks", now: (m) => (m.nics || []).map((n) => n.network_name).filter(Boolean).join(", ") || "Only the main one", actions: [action("machine_nic_attach", "Attach", { quiet: true }), action("machine_nic_detach", "Detach", { when: (m) => m.nics?.length })] },
  { title: "Labels", now: (m) => Object.entries(m.labels || {}).map(([k, v]) => `${k}=${v}`).join(", ") || "None", actions: [action("machine_labels_update", "Change", { quiet: true })] },
  { title: "ISO", for: (m) => !ct(m), now: () => "", actions: [action("machine_iso_attach", "Insert", { quiet: true }), action("machine_iso_detach", "Take out")] },
  { title: "Frozen storage", now: (m) => (m.state === "frozen" ? "Parked" : "In use"), actions: [action("machine_freeze", "Park this machine", { quiet: true, when: (m) => m.state !== "frozen" }), action("machine_thaw", "Bring it back", { quiet: true, when: (m) => m.state === "frozen" })] },
];
const pages = groups.flatMap((g) => g.pages);

// Where the choices of an argument come from: a tool, what of its answer, and
// the arguments of the form it needs.
const each = (key, name = "name") => (r) => (dig(r, key) || []).map((x) => x[name]);
const sources = {
  machine: ["machine_list", each("machines")],
  iso: ["image_list", (r) => r.images.filter((i) => i.kind === "iso").map((i) => i.name)],
  site: ["catalog_get", each("sites")],
  release: ["app_get", each("releases", "id"), ["app"]],
  schedule: ["service_get", each("schedules"), ["service"]],
  nic: ["machine_get", (r) => (dig(r, "nics") || []).map((n) => [n.index, n.network_name || `Card ${n.index}`]), ["machine"]],
};
for (const p of pages) if (p.arg && !p.arg.endsWith("_id")) sources[p.arg] ||= [p.list.tool, (r, list) => (r[list] || []).map((x) => x[p.field])];
// An argument of the same name that means another thing in one tool.
const own = {
  machine_create: { image: ["catalog_get", each("images")] },
  service_deploy: { service: null, image: null }, env_upload: { env: null }, site_request: { site: null },
};

// dig finds key in an answer, however deep the tool puts it.
function dig(v, key) {
  if (!v || typeof v !== "object") return undefined;
  if (!Array.isArray(v) && key in v) return v[key];
  for (const x of Object.values(v)) {
    const found = dig(x, key);
    if (found !== undefined) return found;
  }
  return undefined;
}

// The envelope of every change. The page sets the tenant and follows the work.
const envelope = ["tenant", "idempotency_key", "dry_run", "detail", "wait_seconds"];
// What a result says about the call, not about the thing.
const noise = ["ok", "operation", "operations", "dry_run", "reserved", "resource_changes", "delta", "quota_before", "quota_after", "changed", "site", "readiness", "state", "id", "verification", "poll_after_seconds", "suggestions", "attempts", "backend_code", "component", "recovery", "phase", "next_action_detail", "done", "code"];
const words = { proto: "Protocol", sub: "Subdomain", cidr: "Address range (CIDR)", vip: "Virtual IP", hours: "Hours it works", public_key: "WireGuard public key", from_tenant: "From account or project", from_machine: "From machine", name: "Name", proxied: "Through Cloudflare", address: "Public IP" };
const acronyms = /\b(id|ip|ips|ssh|url|cpu|vcpu|dhcp|mtu|iso|gpu|vpn|vip|nic|ca|os|sha256)\b/gi;
const capital = (s) => (s ? (String(s)[0].toUpperCase() + String(s).slice(1).replaceAll("_", " ")).replace(acronyms, (w) => (w.toLowerCase() === "ips" ? "IPs" : w.toLowerCase() === "vcpu" ? "vCPU" : w.toUpperCase())) : "");
const label = (name) => words[name] || capital(name).replace(/ gb$/, " (GiB)").replace(/ mb$/, " (MiB)");
const when = (at) => new Date(typeof at === "number" ? at * 1000 : at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

export default function ({ h, call, modal, menu, empty, failed, section, skeleton, tools, to, app }) {
  // A network or a port holds no data, so its tool is not marked destructive.
  const dangerous = (name) => /[_-](delete|remove)$/.test(name) || !!tools.all.get(name).annotations?.destructiveHint;
  const offered = (all, list) => (list || []).filter((a) => all.has(a.tool));

  // ---- Plugins: a page for each one the site has, from what its tools say ----

  const acronym = (s) => (s.length < 4 ? upper(s) : capital(s));
  function pluginPages(all) {
    const found = new Map();
    for (const t of all.values()) {
      if (!t.plugin) continue;
      const name = t.name.slice(0, t.name.indexOf("_"));
      if (!found.has(name)) found.set(name, []);
      found.get(name).push(t);
    }
    return [...found].map(([name, own]) => {
      const list = own.find((t) => t.object?.effect === "list") || own.find((t) => t.output);
      const columns = list?.output?.columns || [];
      const state = ["outcome", "status", "state"].filter((c) => columns.includes(c));
      const needs = (t) => (t.inputSchema.required || []).filter((a) => !["machine", "confirm"].includes(a));
      // On a row: what uses or removes one of the things listed.
      const onRow = (t) => t !== list && (!t.object || t.object.kind === list?.object?.kind) && t.object?.effect !== "create" && needs(t).some((a) => columns.includes(a) && a === columns[0]);
      const words = (t, row) => {
        const parts = t.name.slice(name.length + 1).split("-");
        const verb = capital(parts.pop());
        return parts.length ? `${verb} ${parts.join(" ")}` : row || !t.object ? verb : `${verb} ${name.startsWith(t.object.kind) ? t.object.kind : name}`;
      };
      const others = own.filter((t) => t !== list);
      const key = list?.output?.list || "";
      return {
        path: `/r/${name}`, title: key.startsWith(name) ? capital(key) : acronym(name), none: "Nothing yet.", plugin: true, list: list && { tool: list.name }, field: columns[0], arg: columns[0],
        row: (x) => [String(x[columns[0]]), columns.slice(1).filter((c) => !state.includes(c) && x[c] !== undefined && x[c] !== null && x[c] !== "").map((c) => `${label(c)} ${/_at$|^created$/.test(c) ? when(x[c]) : x[c]}`).join(", "), state.map((c) => x[c]).find(Boolean)],
        head: others.filter((t) => !onRow(t)).sort((a, b) => (b.object?.effect === "create") - (a.object?.effect === "create")).map((t) => ({ tool: t.name, label: words(t, false) })),
        actions: others.filter(onRow).map((t) => ({ tool: t.name, label: words(t, true) })),
      };
    });
  }
  const shown = () => groups.map((g, i) => ({ ...g, pages: i ? g.pages : [g.pages[0], ...pluginPages(tools.all), ...g.pages.slice(1)] }));
  const page = (path) => shown().flatMap((g) => g.pages).find((p) => p.path === path);

  // sidebar is every page the account has a tool for; on a phone it folds
  // behind a button with the page's name.
  function sidebar(here) {
    const links = () => h("nav", { "aria-label": "Console" }, shown().map((g) => {
      const open = g.pages.filter((p) => !p.list || tools.all.has(p.list.tool));
      return open.length ? h("div", h("div.sub", g.title), open.map((p) => h("a", { href: to(p.path), "aria-current": p.path === here && "page" }, p.title))) : null;
    }));
    return [links(), h("details.menu.pick", h("summary.btn.outline", `${page(here)?.title || "Menu"} ▾`), h("div.window", links()))];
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

  // ---- Results ----

  const scalar = (v) => v === null || typeof v !== "object";
  const said = (name, v) => (typeof v === "boolean" ? (v ? "Yes" : "No") : /(_at|^at|_ts)$/.test(name) && v ? when(v) : String(v));
  const value = (name, v) => (/^https?:\/\/\S+$/.test(v) ? h("a.link", { href: v, target: "_blank", rel: "noopener" }, v.length > 60 ? "Open" : v) : said(name, v));

  function long(name, text) {
    const copy = h("button.btn.ghost", { type: "button", onclick: () => navigator.clipboard?.writeText(text).then(() => (copy.textContent = "Copied")) }, "Copy");
    return h("div.fact-long", h("div.line", h("span.sub", label(name)), copy), h("pre.block", text));
  }

  // facts shows a result: name and value, long text to copy, a list of things
  // as rows.
  function facts(result) {
    const out = [];
    const add = (name, v) => {
      if (v === null || v === undefined || v === "" || noise.includes(name) || (Array.isArray(v) && !v.length)) return;
      // A next step for a program is a tool's name; for a person, a sentence.
      if (name === "next_action" && !/ /.test(v)) return;
      if (Array.isArray(v) && v.every((x) => x && !scalar(x) && Object.values(x).every((y) => scalar(y) || (Array.isArray(y) && y.every(scalar))))) {
        out.push(h("div.fact-long", h("span.sub", label(name)), h("div.rows", v.map((x) => {
          const [first, ...rest] = Object.entries(x).filter(([k, y]) => y !== null && y !== "" && !(Array.isArray(y) && !y.length));
          return h("div.row", h("div.grow", h("div.name", value(...first)), rest.length ? h("div.sub", rest.flatMap(([k, y], i) => [i ? ", " : "", `${label(k)} `, value(k, Array.isArray(y) ? y.join(", ") : y)])) : null));
        }))));
      } else if (Array.isArray(v) && !v.every(scalar)) out.push(long(name, JSON.stringify(v, null, 2)));
      else if (!scalar(v) && !Array.isArray(v)) Object.entries(v).forEach(([k, x]) => add(k, x));
      else {
        const text = Array.isArray(v) ? v.join("\n") : said(name, v);
        const link = value(name, text);
        out.push(typeof link !== "string" || !(text.includes("\n") || text.length > 48) ? h("div.row.fact", h("span.sub", label(name)), h("div.grow", link)) : long(name, text));
      }
    };
    Object.entries(result).forEach(([k, v]) => add(k, v));
    return out;
  }

  // ---- Forms ----

  // skeletonOf writes the shape of a JSON argument, as its placeholder.
  const shape = (s) => (s?.type === "array" ? [shape(s.items)] : s?.type === "object" && s.properties ? Object.fromEntries(Object.entries(s.properties).map(([k, v]) => [k, shape(v)])) : s?.enum ? s.enum.join(" or ") : s?.type === "integer" ? 0 : s?.type === "boolean" ? false : "");

  // input is the control of one argument: a choice, a list, JSON or text. now
  // is the value an update changes; without one, an update leaves it alone.
  // given are the arguments the row answers, for choices that depend on them.
  async function input(name, schema, { required, shown, update, now, tool, given, path = name }) {
    const common = { name: path, required, title: schema.description };
    const types = [schema.type].flat();
    const yesNo = types.includes("boolean") && (required || update);
    if (types.includes("boolean") && !yesNo) return h("label.check", { title: schema.description }, h("input", { name: path, type: "checkbox", checked: schema.default === true, "data-was": String(schema.default === true) }), h("span", label(name)));
    if (types.includes("object") && schema.properties) {
      const parts = Object.entries(schema.properties);
      // An empty object is a yes: it asks for the thing with nothing to say.
      if (!parts.length) return h("label.check", { title: schema.description }, h("input", { name: path, type: "checkbox", "data-kind": "empty", "data-was": "false" }), h("span", label(name)));
      return h("fieldset", { title: schema.description }, h("legend", label(name)), await Promise.all(parts.map(([k, v]) => input(k, v, { required: required && schema.required?.includes(k), shown: true, tool, given, path: `${path}.${k}` }))));
    }
    let choices = yesNo ? [["true", "Yes"], ["false", "No"]] : schema.enum?.map((v) => [v, ["tcp", "udp", "vm", "ct"].includes(v) ? upper(v) : capital(v)]);
    const source = own[tool]?.[name] !== undefined ? own[tool][name] : sources[name];
    if (!choices && source && !types.includes("array")) {
      const [from, read, needs = []] = source;
      if (tools.all.has(from) && needs.every((n) => n in given)) {
        const list = await call(from, Object.fromEntries(needs.map((n) => [n, given[n]]))).then((r) => read(r, tools.all.get(from).output?.list), () => []);
        if (list.length) choices = [...new Map(list.map((x) => (Array.isArray(x) ? x : [x, x])))];
      }
    }
    const number = types.includes("integer") || types.includes("number");
    let control;
    if (choices) {
      const first = String(now ?? (update ? "" : schema.default) ?? (required && !yesNo ? choices[0][0] : ""));
      control = h("select", { ...common, "data-kind": yesNo ? "bool" : number ? "number" : "text" }, (!required || !first) && h("option", { value: "" }, update && !required ? "Leave as it is" : required ? "Choose one" : "Default"), choices.map(([v, text]) => h("option", { value: v, selected: String(v) === first }, text)));
      control.value = first;
    } else if (types.includes("array") && ["string", "integer", undefined].includes(schema.items?.type)) {
      control = h("textarea", { ...common, rows: 2, spellcheck: "false", placeholder: schema.items?.enum?.join(", "), "data-kind": schema.items?.type === "integer" ? "numbers" : "lines" });
    } else if (types.includes("array") || (types.includes("object") && schema.additionalProperties?.type !== "string")) {
      control = h("textarea", { ...common, rows: 3, spellcheck: "false", placeholder: JSON.stringify(shape(schema)), "data-kind": "json" });
    } else if (types.includes("object")) {
      control = h("textarea", { ...common, required: false, rows: 2, spellcheck: "false", placeholder: "name=value", "data-kind": "pairs", "data-always": required ? "yes" : "" });
    } else {
      control = schema.maxLength > 1000 ? h("textarea", { ...common, rows: 2, maxlength: schema.maxLength, spellcheck: "false", "data-kind": "text" })
        : h("input", { ...common, type: number ? "number" : "text", min: schema.minimum, max: schema.maximum, step: types.includes("number") ? "any" : undefined,
          minlength: schema.minLength, maxlength: schema.maxLength, autocomplete: "off", autocapitalize: "none", spellcheck: "false", "data-kind": number ? "number" : "text" });
      if (schema.default !== undefined && !update) control.value = schema.default;
    }
    if (now !== undefined && !choices) control.value = Array.isArray(now) ? now.join("\n") : typeof now === "object" ? Object.entries(now).map(([k, v]) => `${k}=${v}`).join("\n") : now;
    // What it starts with is not sent: a default is the tool's to fill in.
    control.dataset.was = required ? "" : control.value;
    return h("label.named", h("span", label(name)), h("span.field", control));
  }

  const parse = {
    bool: (s) => s === "true",
    number: (s) => (s ? Number(s) : null),
    lines: (s) => s.split(/[\n,]+/).map((x) => x.trim()).filter(Boolean),
    numbers: (s) => parse.lines(s).map(Number),
    pairs: (s) => Object.fromEntries(s.split("\n").map((x) => x.trim()).filter(Boolean).map((x) => { const at = x.indexOf("="); return at < 0 ? [x, ""] : [x.slice(0, at).trim(), x.slice(at + 1).trim()]; })),
    json: (s, name) => { try { return JSON.parse(s); } catch { throw new Error(`${label(name)} is not JSON`); } },
    text: (s) => s,
  };

  function read(form) {
    const args = {};
    for (const el of form.querySelectorAll("[name]")) {
      const steps = el.name.split(".");
      const raw = el.type === "checkbox" ? String(el.checked) : el.value.trim();
      if (raw === el.dataset.was.trim() && !el.dataset.always) continue; // empty, or as it was
      const last = steps.pop();
      const into = steps.reduce((o, k) => (o[k] ||= {}), args);
      into[last] = el.dataset.kind === "empty" ? {} : el.type === "checkbox" ? el.checked : parse[el.dataset.kind](raw, last);
    }
    return args;
  }

  // open shows an action's form, runs it and shows what came out of it. given
  // are the arguments the page already answers. Something to read is read at
  // once, with its options below.
  async function open(a, given, subject, after, row = {}) {
    const tool = tools.all.get(a.tool);
    const { properties = {}, required = [] } = tool.inputSchema;
    const names = Object.keys(properties).filter((n) => !envelope.includes(n) && !(n in given));
    const main = [...new Set([...required, ...(a.show || [])])].filter((n) => names.includes(n) && n !== "confirm");
    const rest = names.filter((n) => !main.includes(n) && n !== "confirm");
    const update = /_update$/.test(a.tool);
    const controls = (list) => Promise.all(list.map((n) => input(n, properties[n], { required: required.includes(n), shown: a.show?.includes(n), update, now: update ? row[n] : undefined, tool: a.tool, given })));
    const reads = !!tool.annotations?.readOnlyHint;
    const slot = h("div");
    document.body.append(slot); // the page under it is drawn again
    const close = () => { slot.remove(); };
    const status = h("span.sub.status.error", { role: "status" });
    const name = reads ? "Show" : a.label;
    const submit = h(dangerous(a.tool) ? "button.btn.destructive" : "button.btn.default", { type: "submit" }, name);
    const result = h("div.rows.result");
    const confirm = names.includes("confirm") && (properties.confirm.type === "boolean" ? h("label.check", h("input", { name: "confirm", type: "checkbox", "data-was": "false", required: required.includes("confirm") }), h("span", "I am sure"))
      : h("label.named", h("span", subject ? `Type ${subject} to confirm` : "Type its name to confirm"), h("span.field", h("input", { name: "confirm", "data-was": "", "data-kind": "text", required: required.includes("confirm"), autocomplete: "off", autocapitalize: "none", spellcheck: "false" }))));
    const run = async () => {
      status.textContent = "";
      submit.disabled = true;
      submit.textContent = reads ? "Reading…" : "Working…";
      try {
        const args = { ...read(form), ...given };
        if ("wait_seconds" in properties && !reads) args.wait_seconds = 0;
        const answer = await call(a.tool, args);
        if (a.leave) {
          close();
          after();
          follow(answer).catch((e) => {
            const told = h("div");
            document.body.append(told);
            modal(told, `${a.label}${args.name ? `: ${args.name}` : ""} failed`, h("form.inline", { method: "dialog" }, h("p.error", e.message), h("button.btn.default", { type: "submit" }, "Close"))).addEventListener("close", () => told.remove());
          });
          return;
        }
        const shown = facts(reads ? (answer.operations?.length === 1 ? answer.operations[0] : answer) : await follow(answer));
        if (reads) result.replaceChildren(...(shown.length ? shown : [empty("Nothing to show.")]));
        else {
          after();
          if (a.quiet || /[_-](delete|detach|remove|cancel)$/.test(a.tool) || !shown.length) return close();
          form.replaceChildren(h("div.rows.result", shown), h("button.btn.default", { type: "button", onclick: close }, "Done"));
          return;
        }
      } catch (err) {
        status.textContent = err.message;
      }
      submit.disabled = false;
      submit.textContent = name;
    };
    const form = h("form.inline", { onsubmit: (e) => { e.preventDefault(); run(); } }, reads ? result : null, await controls(main),
      rest.length ? h("details.options", { open: !main.length && !Object.keys(given).length }, h("summary", reads ? "Options" : "More options"), h("div.stacked", await controls(rest))) : null, confirm, status, !reads || names.length ? submit : null, h("button.btn.ghost", { type: "button", onclick: close }, reads ? "Close" : "Cancel"));
    modal(slot, subject ? `${a.label}: ${subject}` : a.label, form).addEventListener("close", close);
    if (reads && !main.length && (Object.keys(given).length || !rest.length)) {
      result.replaceChildren(skeleton(3));
      await run();
      if (status.textContent) result.replaceChildren();
    }
  }

  // ---- Pages ----

  const dot = (word) => (["failed", "error", "conflict", "expired", "rejected"].includes(word) ? "span.dot.bad" : !word || ["ready", "active", "assigned", "attached", "approved", "deleted", "verified", "succeeded", "ok", "done"].includes(word) ? "span.dot" : ["cancelled", "stopped"].includes(word) ? "span.dot.off" : "span.dot.busy");

  // act makes the buttons of a list of actions: the first by itself, or all
  // of them in a menu.
  const entries = (list, given, subject, after, x) => list.map((a) => [a.label, () => open(a, given, subject, after, x), dangerous(a.tool)]);
  function rowMenu(title, items) {
    const d = menu("⋯", items);
    d.firstChild.setAttribute("aria-label", `Actions for ${title}`);
    return d;
  }
  function headActions(p, given, after) {
    const [first, ...others] = offered(tools.all, p.head);
    return [others.length ? menu("More", entries(others, given, "", after)) : null, first && h("button.btn.default", { onclick: () => open(first, given, "", after) }, first.label)];
  }

  // resource is the page of one kind: its things and what can be done. A
  // list that is of one machine has the machine chosen above it.
  async function resource(p) {
    const reload = () => resource(p);
    const list = h("div", skeleton(3));
    const given = {};
    const actions = h("div.actions");
    const head = h("div.hero", h("div.head", h("h1.headline", p.title), actions));
    app.replaceChildren(head, list);
    app.removeAttribute("aria-busy");
    const tool = p.list && tools.all.get(p.list.tool);
    if (p.plugin) {
      const machines = await call("machine_list").then((r) => r.machines || [], () => []);
      if (!machines.length) return list.replaceChildren(empty("It needs a machine. You have none yet."));
      const asked = new URLSearchParams(location.search).get("machine");
      given.machine = machines.some((m) => m.name === asked) ? asked : machines[0].name;
      const choose = h("select", { "aria-label": "Machine", onchange: () => {
        const u = new URL(location.href);
        u.searchParams.set("machine", choose.value);
        history.replaceState(null, "", u);
        reload();
      } }, machines.map((m) => h("option", { value: m.name, selected: m.name === given.machine }, m.name)));
      choose.value = given.machine;
      list.before(h("label.named.of", h("span", "Machine"), h("span.field", choose)));
    }
    actions.replaceChildren(...headActions(p, given, reload).filter(Boolean));
    if (!tool) return list.replaceChildren();
    let result;
    try {
      result = await call(p.list.tool, given);
    } catch (e) {
      list.replaceChildren(failed(e.message, reload));
      return;
    }
    const rows = (result[tool.output.list] || []).map((x) => {
      const [title, details, state] = p.row(x);
      const mine = offered(tools.all, p.actions).filter((a) => !a.when || a.when(x));
      const named = p.arg.endsWith("_id") || p.field === "id" ? title : String(x[p.field]);
      return h("div.row", h(dot(state)), h("div.grow", h("div.name", title), details && h("div.sub", details)), state && h("span.sub", capital(state)),
        mine.length ? rowMenu(title, entries(mine, { ...given, [p.arg]: x[p.field] }, named, reload, x)) : null);
    });
    list.replaceChildren(rows.length ? h("div.rows", rows) : empty(p.none || `No ${p.title.replace(/^[A-Z](?=[a-z])/, (c) => c.toLowerCase())} yet.`));
  }

  // machineSettings is the section of a machine's page with the rest of what
  // can be done to it.
  function machineSettings(m, after) {
    const rows = settings.filter((s) => !s.for || s.for(m)).map((s) => {
      const mine = offered(tools.all, s.actions).filter((a) => !a.when || a.when(m));
      const now = s.now(m);
      return mine.length ? h("div.row", h("div.grow", h("div.name", s.title), now && h("div.sub", now)),
        mine.length > 1 ? rowMenu(s.title, entries(mine, { machine: m.name }, m.name, after, m)) : h("button.btn.ghost", { onclick: () => open(mine[0], { machine: m.name }, m.name, after, m) }, mine[0].label)) : null;
    }).filter(Boolean);
    return rows.length ? section("Settings", null, h("div.rows", rows)) : null;
  }

  return { sidebar, resource, page, machineSettings, headActions };
}
