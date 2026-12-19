// The console's sidebar and its generated pages (#1754): one page per kind of
// resource. A page names the tool that lists it and the actions on it; the
// rows, the forms and the results come from what GET /v1/tools says of each
// tool, so a new argument shows without a change here. cmd/carrel-actions
// reads the action("...") calls below as what the pages offer, in full.

const { t, lang, locale, capital, label } = await import(`/web/i18n.js${new URL(import.meta.url).search}`);

const action = (tool, label, more = {}) => ({ tool, label, ...more });
const upper = (s) => String(s || "").toUpperCase();
// sized is what a machine or a size preset has, as a person reads it.
const sized = (m) => `${m.cpu} vCPU, ${m.memory_mb / 1024} GiB, ${m.disk_gb} GiB`;
const listed = (v) => (Array.isArray(v) ? v.map((x) => (typeof x === "object" ? x.name || x.machine || "" : x)).join(", ") : v || "");

// A page: the arg that names one of its objects in other tools and the field
// that holds it, its row as [title, details, state], the actions of the page
// (head, the first is the main one) and of a row. show lists the optional
// arguments a form opens with; the others are under More options.
// when says which rows an action is for. quiet closes the form when it worked,
// for a change the page itself shows; go opens the page of what the work
// makes, which follows the work from there.
const ended = (o) => ["succeeded", "failed", "cancelled"].includes(o.state);
const groups = [
  { title: "Machines", pages: [
    { path: "/", title: "Machines",
      head: [action("machine_create", "New machine", { show: ["image", "size", "site"], keys: true, go: (args, r) => `/m/${encodeURIComponent((r.operation || r.operations?.[0])?.target || args.name)}` }), action("deployment_plan", "Preview a deployment"), action("deployment_apply", "Deploy a group"), action("catalog_get", "What this site offers")] },
    { path: "/r/images", title: "Images", list: action("image_list"), arg: "image", field: "name",
      row: (i) => [i.name, [upper(i.kind), i.size_bytes && `${(i.size_bytes / 2 ** 30).toFixed(1)} GiB`].filter(Boolean).join(", "), i.state],
      head: [action("image_import", "Import an image"), action("iso_import", "Import an ISO")],
      actions: [action("image_delete", "Delete")] },
  ] },
  { title: "Network", pages: [
    { path: "/r/ports", title: "Ports", list: action("port_list"), arg: "port_id", field: "id",
      row: (p) => [`${p.machine || p.vip || ""}, ${upper(p.proto)} ${p.port}`, p.endpoint || t("Public port {port}", { port: p.public_port })],
      head: [action("port_create", "Open a port", { show: ["machine"] }), action("request_create", "Request a fixed port", { given: { kind: "port" }, show: ["public_port", "machine", "port", "proto"] })],
      actions: [action("port_delete", "Close")] },
    { path: "/r/domains", title: "Domains", list: action("domain_list"), arg: "domain", field: "name",
      row: (d) => [d.name, [d.machine || d.vip || d.service, d.target_port && t("port {port}", { port: d.target_port })].filter(Boolean).join(", "), d.state],
      head: [action("domain_create", "Add a domain", { show: ["machine", "sub", "target_port"] }), action("request_create", "Request another name", { given: { kind: "domain" }, show: ["name", "domain_kind", "machine", "target_port"] })],
      actions: [action("domain_update", "Change proxying"), action("domain_transfer", "Transfer"), action("domain_delete", "Remove")] },
    { path: "/r/connections", title: "Connections", list: action("peer_list"), arg: "peer_id", field: "id",
      row: (p) => [t("{from} to {to}", { from: [p.from_tenant, p.from_machine].filter(Boolean).join(", "), to: p.machine }), `${upper(p.proto) || "TCP"} ${p.port}`],
      head: [action("peer_create", "Allow a connection", { show: ["from_machine"] })],
      actions: [action("peer_delete", "Remove")] },
    { path: "/r/networks", title: "Networks", list: action("network_list"), arg: "network", field: "name",
      row: (n) => [n.name, [n.cidr, capital(n.mode)].filter(Boolean).join(", ")],
      head: [action("network_create", "New network", { show: ["cidr"] })],
      actions: [action("machine_nic_attach", "Attach a machine"), action("network_delete", "Delete")] },
    { path: "/r/virtual-ips", title: "Virtual IPs", list: action("vip_list"), arg: "vip", field: "name",
      row: (v) => [v.name, [v.address, listed(v.machines)].filter(Boolean).join(", "), v.state],
      head: [action("vip_create", "Change machines")],
      actions: [action("vip_delete", "Delete")] },
    { path: "/r/public-ips", title: "Public IPs", list: action("public_ip_list"), arg: "address", field: "address",
      row: (a) => [a.address, [listed(a.machine), listed(a.ports)].filter(Boolean).join(", "), a.state],
      actions: [action("public_ip_attach", "Attach to a machine", { show: ["ports"] }), action("public_ip_delete", "Give back")] },
    { path: "/r/vpn", title: "VPN", list: action("vpn_client_list"), arg: "vpn_client", field: "name",
      row: (c) => [c.name, [c.address, c.expires_at && t("until {when}", { when: when(c.expires_at) })].filter(Boolean).join(", "), c.state],
      head: [action("vpn_client_create", "Add a computer", { show: ["hours"] })],
      actions: [action("vpn_client_delete", "Remove")] },
  ] },
  { title: "Apps", pages: [
    { path: "/r/apps", title: "Apps", list: action("app_list"), arg: "app", field: "name",
      row: (a) => [a.name, a.runs_on === "service_host" ? [t("Sleeps when idle"), a.state].filter(Boolean).join(", ") : [a.machine, a.repo, a.branch].filter(Boolean).join(", ")],
      head: [action("app_create", "New app", { show: ["branch", "image"] })],
      actions: [action("app_get", "Details"), action("app_logs_get", "Logs"), action("app_deploy", "Deploy"), action("app_rollback", "Roll back"), action("app_update", "Change"), action("app_schedule_create", "Add a schedule"), action("app_schedule_delete", "Remove a schedule"), action("env_trust", "Trust a machine's key"), action("app_webhook_rotate", "New webhook secret"), action("app_delete", "Delete")] },
    { path: "/r/environment", title: "Environment", none: "No environment sets yet.", list: action("env_list"), arg: "env", field: "name",
      row: (s) => [s.name, [listed(s.keys), s.updated_at && t("changed {when}", { when: when(s.updated_at) })].filter(Boolean).join(", ")],
      head: [action("env_upload", "New set")],
      actions: [action("access_update", "Who may use it"), action("env_delete", "Delete")] },
    { path: "/r/databases", title: "Databases", none: "No shared databases yet.", list: action("database_list"), arg: "database", field: "name",
      row: (d) => [d.name, t("{used} of {gb} GB", { used: Math.round((d.used_mb || 0) / 1024 * 10) / 10, gb: d.gb }), d.state],
      head: [action("database_create", "New database", { show: ["gb"] })],
      actions: [action("access_update", "Who may use it", { show: ["grant", "revoke"] }), action("database_update", "Change the size limit"), action("database_rollback", "Restore a daily dump"), action("database_delete", "Delete")] },
    { path: "/r/runners", title: "Runners", list: action("runner_list"), arg: "runner", field: "name",
      row: (r) => [r.name, [r.machine, r.url].filter(Boolean).join(", ")],
      head: [action("runner_create", "New runner")],
      actions: [action("runner_delete", "Remove")] },
  ] },
  { title: "Account", pages: [
    { path: "/r/ssh-keys", title: "SSH keys", list: action("ssh_key_list"), arg: "ssh_key_id", field: "id",
      row: (k) => [String(k.key).split(" ").slice(2).join(" ") || String(k.key).split(" ")[0], t("added by {name}", { name: k.by })],
      head: [action("ssh_key_create", "Add a key")],
      actions: [action("ssh_key_delete", "Remove")] },
    { path: "/r/requests", title: "Requests", list: action("request_list"), arg: "request_id", field: "id",
      row: (r) => [[capital(r.kind), r.name || r.public_port].filter(Boolean).join(": "), r.rejection_reason || r.reason, r.status],
      head: [action("request_create", "Request more quota", { given: { kind: "quota" } }), action("request_create", "Request a site", { given: { kind: "site" }, show: ["site"] }), action("site_pair", "Pair your own site"), action("site_pair_cancel", "Cancel the pairing")],
      actions: [] },
    { path: "/r/webhooks", title: "Webhooks", list: action("webhook_list"), arg: "webhook", field: "id",
      row: (w) => [w.url, listed(w.types) || t("Every event")],
      head: [action("webhook_create", "Add a webhook")],
      actions: [action("webhook_test", "Send a test"), action("webhook_rotate", "New secret"), action("webhook_delete", "Remove")] },
    { path: "/r/activity", title: "Activity", none: "Nothing yet.", list: action("operation_list"), arg: "operation_id", field: "id",
      row: (o) => [`${capital(o.tool)}${o.target ? `: ${o.target}` : ""}`, when(o.created_at), o.state],
      head: [action("audit_list", "Audit log"), action("error_get", "Find an error ID")],
      actions: [action("operation_get", "Details"), action("operation_retry", "Try again", { when: (o) => o.state === "failed" }), action("operation_cancel", "Cancel", { when: (o) => !ended(o) })] },
  ] },
];

// The settings of one machine, below its services: what each is now and what
// can be done with it.
const ct = (m) => m.kind === "ct";
const settings = [
  { title: "Size", now: sized, actions: [action("machine_update", "Change size", { show: ["cpu", "memory_mb", "disk_gb"], quiet: true })] },
  { title: "Removal", info: true, for: (m) => m.admin_action?.action === "removal", now: (m) => t("{name}, an admin, removes this machine: it is deleted {when}{held}. Start it to copy your data off before then.", { name: m.admin_action.username, when: when(m.admin_action.delete_after), held: m.admin_action.held ? t(" (held: {why})", { why: m.admin_action.held }) : "" }), actions: [] },
  { title: "Stopped by an admin", info: true, for: (m) => m.admin_action?.action === "stopped", now: (m) => `${m.admin_action.username}, ${when(m.admin_action.at)}`, actions: [] },
  { title: "Made by", info: true, for: (m) => m.created_by, now: (m) => t("{name}, an admin, {when}", { name: m.created_by.username, when: when(m.created_by.at) }), actions: [] },
  { title: "Who may sign in", now: () => "", actions: [action("access_update", "Change", { show: ["grant", "revoke"] }), action("machine_access_reset", "Put a new key in")] },
  { title: "Database access", for: (m) => m.database, now: () => "", actions: [action("access_update", "Change", { show: ["grant", "revoke"] })] },
  { title: "Networks", now: (m) => (m.nics || []).map((n) => n.network_name).filter(Boolean).join(", ") || "Only the main one", actions: [action("machine_nic_attach", "Attach", { quiet: true }), action("machine_nic_detach", "Detach", { when: (m) => m.nics?.length })] },
  { title: "Labels", now: (m) => Object.entries(m.labels || {}).map(([k, v]) => `${k}=${v}`).join(", ") || "None", actions: [action("machine_labels_update", "Change", { quiet: true })] },
  { title: "ISO", for: (m) => !ct(m), now: () => "", actions: [action("machine_iso_attach", "Insert", { quiet: true }), action("machine_iso_detach", "Take out")] },
  { title: "Frozen storage", now: (m) => (m.state === "frozen" ? "Parked" : "In use"), actions: [action("machine_freeze", "Park this machine", { quiet: true, when: (m) => m.state !== "frozen" }), action("machine_thaw", "Bring it back", { quiet: true, when: (m) => m.state === "frozen" })] },
];

// ---- Admin: the site's own pages ----
//
// args are what the list is asked with, rows takes the things out of an
// answer that has no plain list, and needs is a mark on the page's body for a
// tool that works on some sites only.
const used = (u = {}) => [u.machines && t(u.machines === 1 ? "{n} machine" : "{n} machines", { n: u.machines }), u.vcpu && `${u.vcpu} vCPU`, u.memory_mb && t("{n} GiB memory", { n: +(u.memory_mb / 1024).toFixed(1) }), u.disk_gb && t("{n} GiB disk", { n: u.disk_gb })].filter(Boolean).join(", ") || t("nothing in use");
const asked = (r) => (r.kind === "quota" ? `${t(label(r.dimension))} ${r.amount}` : r.kind === "lab_zone" ? t("Remote lab site {zone}", { zone: r.lab_zone }) : [capital(r.kind), r.name || r.public_port || r.port].filter(Boolean).join(" "));
const waiting = { when: (r) => r.status === "pending" };
const adminGroups = [
  { title: "Admin", pages: [
    { path: "/admin", title: "Overview" },
    { path: "/admin/requests", title: "Requests", list: action("request_list"), args: { all: true, detail: "full" }, arg: "request_id", field: "id",
      row: (r) => [`${r.tenant_slug || t("Someone")}: ${asked(r)}`, [r.node && t("node {name}", { name: r.node }), r.key_sha256 && t("key {sha}", { sha: r.key_sha256 }), r.reason].filter(Boolean).join(", "), r.status],
      actions: [action("request_approve", "Approve", { ...waiting, show: ["adopt"], quiet: true }), action("request_reject", "Reject", { ...waiting, show: ["reason"], quiet: true })] },
  ] },
  { title: "People", pages: [
    { path: "/admin/tenants", title: "Tenants", list: action("tenant_list"), arg: "tenant", field: "slug", issuer: true,
      row: (x) => [x.slug, capital([x.kind === "project" && t("project"), used(x.used)].filter(Boolean).join(", ")), x.status],
      actions: [action("quota_update", "Change limits"), action("machine_import", "Import a machine", { preview: true }), action("machine_migrate", "Move a machine"), action("machine_unfence", "Clear a machine's fence", { confirm: "the machine's name" }), action("plugin_record_delete", "Forget a plugin's record", { confirm: "the record's name" }), action("tenant_resume", "Resume", { quiet: true, when: (t) => t.status !== "active" }), action("tenant_transfer", "Give to another account", { preview: true, show: ["account", "replace_empty"], confirm: "the tenant's name", note: "The tenant keeps its name and machines; only its owner changes. The preview lists what moves and what blocks.", when: (t) => t.kind === "personal" && t.status === "active" }), action("tenant_suspend", "Suspend", { quiet: true, danger: true, note: "Its machines stop and it cannot change anything until you resume it.", when: (t) => t.status === "active" })] },
    { path: "/admin/usage", title: "Usage", list: action("tenant_list"), arg: "", field: "", bars: [["vCPU", "vcpu", 1, ""], ["Memory", "memory_mb", 1024, " GiB"], ["Disk", "disk_gb", 1, " GiB"], ["Machines", "machines", 1, ""]] },
    { path: "/admin/accounts", title: "Accounts", needs: "accounts", list: action("account_list"), arg: "username", field: "username",
      row: (a) => [a.username, [a.name, a.root ? t("Site owner") : a.admin && t("Admin"), a.email, a.state === "invited" && (a.invite_expires_at ? t("link until {when}", { when: when(a.invite_expires_at) }) : t("link ended"))].filter(Boolean).join(", "), a.state],
      head: [action("account_import", "Invite a list", { show: ["accounts", "group", "quota", "link_days"], preview: true, note: "One person a line: username, name, email. Paste the lines or pick a CSV file. Carrel sends no mail: hand each person their link." }), action("account_create", "Invite a person", { show: ["name", "email", "admin"] })],
      actions: [action("account_approve", "Approve", { quiet: true, when: (a) => a.state === "revoked" }), action("account_create", "New login link", { when: (a) => !a.root && ["active", "invited"].includes(a.state) }), action("account_revoke", "Revoke", { quiet: true, danger: true, note: "They and their agents are signed out at once. Their machines keep running.", when: (a) => !a.root && a.state === "active" }), action("account_revoke", "Take the invitation back", { quiet: true, danger: true, note: "The link stops working.", when: (a) => a.state === "invited" })] },
    { path: "/admin/groups", title: "Groups", needs: "accounts", list: action("group_list"), arg: "group", field: "name",
      row: (g) => [g.name, [g.project && t("Project"), g.description, listed(g.members) || t("No members")].filter(Boolean).join(", ")],
      head: [action("group_create", "New group", { show: ["description", "project"], quiet: true })],
      actions: [action("group_update", "Change", { show: ["add", "remove", "description"], quiet: true }), action("group_machines_create", "Give each member a machine", { show: ["spec"], preview: true, when: (g) => !g.builtin && !g.project, note: "Each member gets this machine in their own tenant, with the keys they saved. Preview lists who gets one and who does not, and why." }), action("group_machines_power", "Shut down their machines", { preview: true, show: ["action"], when: (g) => !g.builtin && !g.project, note: "Only the machines made with Give each member a machine. Every disk is kept; members can start them again." }), action("group_machines_delete", "Remove their machines", { preview: true, danger: true, show: ["grace_days"], when: (g) => !g.builtin && !g.project, note: "Each machine is shut down now and deleted after the grace days. Until then its member can start it and copy their data off, and you can take it back with undo." }), action("group_delete", "Delete", { when: (g) => !g.builtin })] },
    { path: "/admin/clients", title: "Login clients", needs: "accounts", list: action("client_list"), arg: "client_id", field: "client_id",
      row: (c) => [c.name, c.client_id],
      head: [action("client_create", "New client")],
      actions: [action("client_delete", "Delete", { note: "It can no longer sign anyone in, and its tokens stop at once." })] },
    { path: "/admin/organizations", title: "Organizations", needs: "orgs", list: action("org_list"), arg: "org", field: "name",
      row: (o) => [o.name, o.origin, t(o.claimed ? "Claimed" : "Not claimed")],
      head: [action("org_create", "Register")],
      actions: [action("org_claim_create", "New claim code", { when: (o) => !o.claimed }), action("org_report_approve", "Accept its report key", { quiet: true })] },
  ] },
  { title: "Infrastructure", pages: [
    { path: "/admin/nodes", title: "Nodes", list: action("node_list"), arg: "node", field: "name",
      // A site with one node gets that node's fields at the top level.
      rows: (r) => r.nodes || (r.inventory || r.error ? [{ ...r, name: r.name || r.inventory?.node || t("This node") }] : []),
      row: (n) => [n.name, n.error ? n.error.message : [n.version, n.remaining && t("{cpu} vCPU, {memory} GiB memory, {disk} GiB disk free", { cpu: n.remaining.vcpu, memory: Math.round(n.remaining.memory_gib), disk: Math.round(n.remaining.disk_gib) })].filter(Boolean).join(", "), n.error ? "error" : n.drained ? "draining" : n.connected === false ? "offline" : "ready"],
      head: [action("reconcile_run", "Repair the network"), action("platform_power", "Power of every machine", { preview: true, confirm: "the code the preview shows" }), action("source_create", "Add an import source")],
      actions: [action("node_undrain", "Use it again", { quiet: true, when: (n) => n.drained }), action("node_drain", "Drain", { note: "New machines go elsewhere and its machines move away.", when: (n) => !n.drained })] },
    { path: "/admin/sites", title: "Sites", list: action("catalog_get"), arg: "site", field: "name", rows: (r) => (r.sites || []).map((s) => ({ ...s, ...s.access })),
      row: (s) => [s.name, s.mode && t({ open: "Open to every tenant", limited: "Only the tenants named", request: "On request" }[s.mode] || s.mode)],
      head: [action("site_revoke", "Revoke a site", { note: "Its nodes are refused from their next request on." })],
      actions: [action("site_access_update", "Who may use it", { show: ["tenants", "groups"], quiet: true })] },
    { path: "/admin/zones", title: "DNS zones", list: action("zone_list"), arg: "zone", field: "name",
      row: (z) => [z.name, Array.isArray(z.open_to) ? t("Open to {who}", { who: listed(z.open_to) }) : z.open_to ? t("Open to {who}", { who: z.open_to }) : ""],
      head: [action("zone_create", "Add a zone", { show: ["token", "tenants"] })],
      actions: [action("zone_delete", "Remove")] },
    { path: "/admin/installs", title: "Installs", list: action("install_list"), arg: "install_id", field: "id",
      row: (i) => [i.name, [i.disk_serial && t("disk {serial}", { serial: i.disk_serial }), i.updated_at && when(i.updated_at)].filter(Boolean).join(", "), i.state],
      head: [action("install_create", "New install", { show: ["origin", "root_ssh_keys"] })],
      actions: [action("install_get", "Details")] },
    { path: "/admin/upgrades", title: "Upgrades", list: action("upgrade_get"), rows: (u) => (u.host ? [u] : []), arg: "", field: "", none: "This site has no host that upgrades itself.",
      row: (u) => [`Carrel ${u.running?.version || ""}`, [t(u.auto ? "Automatic upgrades on" : "Automatic upgrades off"), u.window, u.last && t("last run {what}", { what: [u.last.result, u.last.to].filter(Boolean).join(" ").replaceAll("_", " ") })].filter(Boolean).join(", ")],
      actions: [action("upgrade_update", "Change", { show: ["auto", "window"], quiet: true })] },
    { path: "/admin/plugins", title: "Plugins", list: action("plugin_list"), rows: (r) => r.plugins || [], arg: "name", field: "name",
      row: (p) => [p.name, [p.installed ? t("version {version}", { version: p.installed }) : p.description, p.state === "update_available" && t("{version} is out", { version: p.version }), p.last?.result === "failed" && p.last.detail].filter(Boolean).join(", "), p.state.replaceAll("_", " ")],
      actions: [action("plugin_create", "Install", { preview: true, show: ["settings"], note: "The preview lists the Proxmox VE rights its token gets. The host downloads it, checks its checksum and installs it on every node.", when: (p) => p.in_registry !== false && !["installed", "installing", "removing"].includes(p.state) }), action("plugin_delete", "Remove", { preview: true, danger: true, note: "Its tools go; the data it keeps stays.", when: (p) => p.installed && p.state !== "removing" })] },
  ] },
  { title: "Records", pages: [
    { path: "/admin/incidents", title: "Incidents", list: action("status_get"), rows: (r) => r.incidents || [], arg: "incident_id", field: "id",
      row: (i) => [i.title, [when(i.started_at), i.impact].filter(Boolean).join(", "), i.resolved_at ? "resolved" : "ongoing"],
      head: [action("incident_create", "Publish a note", { show: ["resolved_at", "cause", "fix", "follow_up"], quiet: true })],
      actions: [action("incident_update", "Change", { show: ["title", "resolved_at", "happened", "impact", "cause", "fix", "follow_up"], quiet: true }), action("incident_delete", "Take it down")] },
    { path: "/admin/errors", title: "Errors", none: "No errors in the last 30 days.", list: action("error_list"), arg: "error_id", field: "error_id",
      row: (x) => [x.message || x.code, [x.tool || x.route, x.tenant, when(x.at)].filter(Boolean).join(", "), "failed"],
      head: [action("error_get", "Find an error ID")],
      actions: [action("error_get", "Details")] },
    { path: "/admin/audit", title: "Audit", list: action("audit_list"), args: { all: true, detail: "full" }, arg: "", field: "",
      row: (e) => [capital(e.tool), [e.actor_username || e.actor || e.tenant_slug, when(e.at)].filter(Boolean).join(", "), e.outcome],
      head: [action("audit_list", "One tenant's")] },
  ] },
];
const onAdmin = location.pathname === "/admin" || location.pathname.startsWith("/admin/");
const pages = [...groups, ...adminGroups].flatMap((g) => g.pages);

// Where the choices of an argument come from: a tool, what of its answer, and
// the arguments of the form it needs.
const each = (key, name = "name") => (r) => (dig(r, key) || []).map((x) => x[name]);
const sources = {
  machine: ["machine_list", each("machines")],
  iso: ["image_list", (r) => r.images.filter((i) => i.kind === "iso").map((i) => i.name)],
  site: ["catalog_get", each("sites")],
  release: ["app_get", each("releases", "id"), ["app"]],
  schedule: ["app_get", each("schedules"), ["app"]],
  nic: ["machine_get", (r) => (dig(r, "nics") || []).map((n) => [n.index, n.network_name || `Card ${n.index}`]), ["machine"]],
};
for (const p of pages) if (p.arg && !p.arg.endsWith("_id")) sources[p.arg] ||= [p.list.tool, (r, list) => (p.rows ? p.rows(r) : r[list] || []).map((x) => x[p.field])];
// An argument of the same name that means another thing in one tool.
const own = {
  // A new machine goes to a site the tenant may use; catalog_get lists the closed ones too.
  machine_create: { image: ["catalog_get", each("images")], site: ["catalog_get", (r) => (r.sites || []).filter((s) => s.access?.usable !== false).map((s) => s.name)] },
  app_create: { image: null }, app_deploy: { image: null }, env_upload: { env: null }, request_create: { site: null },
  account_create: { username: null }, account_import: { group: ["group_list", (r) => (r.groups || []).filter((g) => !g.builtin).map((g) => g.name)] }, group_create: { group: null }, site_revoke: { site: null }, machine_migrate: { from: sources.node },
};

// The groups of a form's More options, in order; an argument in none of
// them is under Advanced.
const grouped = {
  machine_create: { Hardware: ["kind", "cpu", "memory_mb", "disk_gb", "swap_mb", "gpu", "nested_virt", "firmware", "tpm", "iso"],
    Network: ["network_access", "ipv6", "public_ssh"], "Start-up script": ["packages", "runcmd", "user_data", "health_checks"] },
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
// On the admin pages the tenant is an answer like any other.
const envelope = [...(onAdmin ? [] : ["tenant"]), "idempotency_key", "dry_run", "detail", "wait_seconds"];
// What a result says about the call, not about the thing.
const noise = ["ok", "operation", "operations", "dry_run", "reserved", "resource_changes", "delta", "quota_before", "quota_after", "changed", "site", "readiness", "id", "verification", "poll_after_seconds", "suggestions", "attempts", "backend_code", "component", "recovery", "phase", "next_action_detail", "done", "code", "confirm", "sub", "root"];
// Names that say nothing without the thing they are of.
const bare = ["avg", "last", "max", "min", "total", "used", "free", "limit", "remaining", "committed"];
// titled is the label of a value that is shown: a number says its own unit.
const titled = (name, v) => (typeof v === "number" ? label(name).replace(/ \([GM]iB\)$/, "") : label(name));
// amount is a number to read: 2 decimals at most, and never 0 for a little.
const amount = (name, v) => `${+v.toFixed(2) || +v.toPrecision(1)}${/_gb$/.test(name) ? " GiB" : /_mb$/.test(name) ? " MiB" : ""}`;
const when = (at) => new Date(typeof at === "number" ? at * 1000 : at).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });

export default function ({ h, call, modal, ask, menu, empty, dot, bar, copyButton, failed, section, skeleton, later, tools, to, app, progress, problem, tell, idLine, requestForm, quotaNames }) {
  // A network or a port holds no data, so its tool is not marked destructive.
  const risky = (a) => a.danger || dangerous(a.tool);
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
        row: (x) => [String(x[columns[0]]), columns.slice(1).filter((c) => !state.includes(c) && x[c] !== undefined && x[c] !== null && x[c] !== "").map((c) => `${titled(c, x[c])} ${/_at$|^created$/.test(c) ? when(x[c]) : typeof x[c] === "number" ? amount(c, x[c]) : x[c]}`).join(", "), state.map((c) => x[c]).find(Boolean)],
        head: others.filter((t) => !onRow(t)).sort((a, b) => (b.object?.effect === "create") - (a.object?.effect === "create")).map((t) => ({ tool: t.name, label: words(t, false) })),
        actions: others.filter(onRow).map((t) => ({ tool: t.name, label: words(t, true) })),
      };
    });
  }
  const available = (p) => (!p.list || tools.all.has(p.list.tool)) && (!p.needs || p.needs in document.body.dataset);
  const shown = () => onAdmin ? adminGroups : groups.map((g, i) => ({ ...g, pages: i ? g.pages : [g.pages[0], ...pluginPages(tools.all), ...g.pages.slice(1)] }));
  const page = (path) => shown().flatMap((g) => g.pages).find((p) => p.path === path);

  // sidebar is every page the account has a tool for; on a phone it folds
  // behind a button with the page's name.
  function sidebar(here) {
    const links = () => h("nav", { "aria-label": "Console" }, shown().map((g) => {
      const open = g.pages.filter(available);
      return open.length ? h("div", h("div.sub", g.title), open.map((p) => h("a", { href: to(p.path), "aria-current": p.path === here && "page" }, p.title))) : null;
    }));
    return [links(), h("details.menu.pick", h("summary.btn.outline", `${t(page(here)?.title || "Menu")} ▾`), h("div.window", links()))];
  }

  // follow waits for the work a call started and returns its result. place,
  // when given, shows the work while it runs.
  async function follow(result, place) {
    let op = result.operation || (result.operations?.length === 1 ? result.operations[0] : null);
    if (op && !op.done) {
      const p = progress(op);
      place?.replaceChildren(p.el);
      op = await p.done;
      place?.replaceChildren();
    }
    if (op && op.state !== "succeeded") throw problem(op.error || { message: "It failed" }, op.id);
    return op ? { ...result, ...op.result } : result;
  }

  // ---- Results ----

  const scalar = (v) => v === null || typeof v !== "object";
  const said = (name, v) => (typeof v === "boolean" ? (v ? "Yes" : "No") : ((/(_at|^at|_ts)$/.test(name) && v) || /^\d{4}-\d\d-\d\dT[\d:.]+(Z|[+-]\d\d:\d\d)$/.test(v)) ? when(v) : typeof v === "number" ? amount(name, v) : String(v));
  const value = (name, v) => (/^https?:\/\/\S+$/.test(v) ? h("a.link", { href: v, target: "_blank", rel: "noopener" }, v) : said(name, v));

  function long(name, text) {
    const copy = copyButton(text);
    return h("div.fact-long", h("div.line", h("span.sub", name), copy), h("pre.block", text));
  }

  // facts shows a result: name and value, long text to copy, a list of things
  // as rows.
  function facts(result) {
    const out = [];
    const add = (name, v, of = "") => {
      const title = of && bare.includes(name) ? `${label(of)}, ${name}` : titled(name, v);
      if (name === "state" && ["succeeded", "ready"].includes(v)) return;
      if (v === null || v === undefined || v === "" || noise.includes(name) || (Array.isArray(v) && !v.length)) return;
      // A configuration is a file to save, so it stays whole.
      if (/(^|_)config$/.test(name) && !scalar(v)) return out.push(long(title, JSON.stringify(v, null, 2)));
      // A next step for a program is a tool's name; for a person, a sentence.
      if (name === "next_action" && !/ /.test(v)) return;
      if (Array.isArray(v) && v.every((x) => x && !scalar(x) && Object.values(x).every((y) => scalar(y) || (Array.isArray(y) && y.every(scalar))))) {
        // A list with a link for each thing is one to hand out: it downloads as CSV.
        const download = v.some((x) => Object.keys(x).some((k) => k.endsWith("_url"))) && h("button.btn.outline", { type: "button", onclick: () => {
          const a = h("a", { href: URL.createObjectURL(new Blob([csvText(v)], { type: "text/csv" })), download: `${name}.csv` });
          a.click();
          setTimeout(() => URL.revokeObjectURL(a.href), 1000);
        } }, "Download as CSV");
        out.push(h("div.fact-long", h("span.sub", label(name)), h("div.rows", v.map((x) => {
          // A thing is named by its username or name when it has one.
          const shown = Object.entries(x).filter(([k, y]) => y !== null && y !== "" && !(Array.isArray(y) && !y.length));
          const lead = ["username", "name"].find((k) => shown.some(([key]) => key === k));
          const [first, ...rest] = lead ? [shown.find(([k]) => k === lead), ...shown.filter(([k]) => k !== lead)] : shown;
          return h("div.row", h("div.grow", h("div.name", value(...first)), rest.length ? h("div.sub", rest.flatMap(([k, y], i) => [i ? ", " : "", `${titled(k, y)} `, value(k, Array.isArray(y) ? y.join(", ") : y)])) : null));
        })), download || null));
      } else if (Array.isArray(v) && !v.every(scalar)) out.push(long(title, JSON.stringify(v, null, 2)));
      else if (!scalar(v) && !Array.isArray(v)) Object.entries(v).forEach(([k, x]) => add(k, x, name));
      else {
        const text = Array.isArray(v) ? v.join("\n") : said(name, v);
        // What is there to be copied: a code, a key, a command, a long address.
        const prose = /^[A-Z][^\n]* [^\n]* [^\n]*$/.test(text);
        out.push(/(code|token|secret|command)$/.test(name) || text.includes("\n") || (text.length > 48 && !prose) ? long(title, text) : h("div.row.fact", h("span.sub", title), h("div.grow", value(name, text))));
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
    let choices = yesNo ? [["true", "Yes"], ["false", "No"]] : schema.enum?.map((v) => [v, ["tcp", "udp", "vm", "ct"].includes(v) ? upper(v) : label(v)]);
    const source = own[tool]?.[name] !== undefined ? own[tool][name] : sources[name];
    if (!choices && source && !types.includes("array")) {
      const [from, read, needs = []] = source;
      if (tools.all.has(from) && needs.every((n) => n in given)) {
        const whose = given.tenant && tools.all.get(from).inputSchema.properties?.tenant ? ["tenant"] : [];
        const list = await call(from, Object.fromEntries([...needs, ...whose].map((n) => [n, given[n]]))).then((r) => read(r, tools.all.get(from).output?.list), () => []);
        if (list.length) choices = [...new Map(list.map((x) => (Array.isArray(x) ? x : [x, x])))];
      }
    }
    // A choice with one answer is no choice: a field shown up front that its
    // default already answers is left out, such as the site of a lab with one.
    if (shown && !required && source && choices && choices.length < 2) return null;
    const number = types.includes("integer") || types.includes("number");
    let control;
    if (choices) {
      const first = String(now ?? (update ? "" : schema.default) ?? (required && !yesNo ? choices[0][0] : ""));
      control = h("select", { ...common, "data-kind": yesNo ? "bool" : number ? "number" : "text" }, (!required || !first) && h("option", { value: "" }, update && !required ? "Leave as it is" : required ? "Choose one" : "Default"), choices.map(([v, text]) => h("option", { value: v, selected: String(v) === first }, text)));
      control.value = first;
    } else if (types.includes("array") && ["string", "integer", undefined].includes(schema.items?.type)) {
      control = h("textarea", { ...common, rows: 2, spellcheck: "false", placeholder: schema.items?.enum?.join(", "), "data-kind": schema.items?.type === "integer" ? "numbers" : "lines" });
    } else if (types.includes("array") && schema.items?.type === "object" && Object.values(schema.items.properties || {}).every((p) => p.type === "string")) {
      // A table: one line a row, its fields in the schema's order, as a CSV file has them.
      // The schema's keys come sorted: a person's columns go in the order a list has them.
      const rank = (k) => { const i = ["username", "name", "email"].indexOf(k); return i < 0 ? 9 : i; };
      const columns = Object.keys(schema.items.properties).sort((x, y) => rank(x) - rank(y));
      control = h("textarea", { ...common, rows: 6, spellcheck: "false", placeholder: columns.join(","), "data-kind": "rows", "data-columns": columns.join(",") });
      const file = h("input", { type: "file", accept: ".csv,text/csv,text/plain", "aria-label": t("{name} from a CSV file", { name: t(label(name)) }), onchange: async () => { if (file.files[0]) control.value = (await file.files[0].text()).trim(); } });
      control.dataset.was = "";
      return h("div.stacked", h("label.named", h("span", label(name)), h("span.field", control)), file);
    } else if (types.includes("object") && ["integer", "number"].includes(schema.additionalProperties?.type)) {
      control = h("textarea", { ...common, required: false, rows: 2, spellcheck: "false", placeholder: "name=value", "data-kind": "amounts" });
    } else if (types.includes("array") || (types.includes("object") && schema.additionalProperties?.type !== "string")) {
      control = h("textarea", { ...common, rows: 3, spellcheck: "false", placeholder: JSON.stringify(shape(schema)), "data-kind": "json" });
    } else if (types.includes("object")) {
      control = h("textarea", { ...common, required: false, rows: 2, spellcheck: "false", placeholder: "name=value", "data-kind": "pairs", "data-always": required ? "yes" : "" });
    } else if (name.endsWith("_at") && !number) {
      control = h("input", { ...common, type: "datetime-local", "data-kind": "time" });
      if (now) now = local(now);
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
    amounts: (s) => Object.fromEntries(Object.entries(parse.pairs(s)).map(([k, v]) => [k, Number(v)])),
    rows: (s, name, el) => {
      const columns = el.dataset.columns.split(",");
      const lines = csv(s).filter((cells) => cells.some((c) => c.trim()));
      // A header line names the columns, in any order.
      const head = lines[0]?.map((c) => c.trim().toLowerCase());
      const order = head?.includes(columns[0]) ? (lines.shift(), head) : columns;
      return lines.map((cells) => Object.fromEntries(order.map((k, i) => [k, (cells[i] || "").trim()]).filter(([k, v]) => columns.includes(k) && v)));
    },
    json: (s, name) => { try { return JSON.parse(s); } catch { throw new Error(t("{name} is not JSON", { name: t(label(name)) })); } },
    text: (s) => s,
    time: (s) => new Date(s).toISOString(),
  };
  // csv splits CSV text into lines of cells: commas or tabs, quotes as RFC 4180 has them.
  function csv(text) {
    const out = [[]];
    let cell = "", quoted = false;
    for (let i = 0; i < text.length; i++) {
      const c = text[i];
      if (quoted) {
        if (c === '"' && text[i + 1] === '"') (cell += '"'), i++;
        else if (c === '"') quoted = false;
        else cell += c;
      } else if (c === '"' && !cell) quoted = true;
      else if (c === "," || c === "\t") out.at(-1).push(cell), (cell = "");
      else if (c === "\n" || c === "\r") {
        if (c === "\r" && text[i + 1] === "\n") i++;
        out.at(-1).push(cell), (cell = ""), out.push([]);
      } else cell += c;
    }
    out.at(-1).push(cell);
    return out;
  }
  // csvText writes rows of things as a CSV file, a column for each field.
  function csvText(rows) {
    const first = ["username", "name", "email", "invite_url"];
    const rank = (k) => (first.includes(k) ? first.indexOf(k) : first.length);
    const columns = [...new Set(rows.flatMap((x) => Object.keys(x)))].sort((x, y) => rank(x) - rank(y));
    const cell = (v) => (/[",\n]/.test(String(v ?? "")) ? `"${String(v).replaceAll('"', '""')}"` : String(v ?? ""));
    return [columns, ...rows.map((x) => columns.map((k) => x[k]))].map((line) => line.map(cell).join(",")).join("\n") + "\n";
  }

  // local is a time as a datetime-local input writes it.
  const local = (at) => { const d = new Date(at); return new Date(d - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16); };

  function read(form) {
    const args = {};
    for (const el of form.querySelectorAll("[name]")) {
      const steps = el.name.split(".");
      const raw = el.type === "checkbox" ? String(el.checked) : el.value.trim();
      if (raw === el.dataset.was.trim() && !el.dataset.always) continue; // empty, or as it was
      const last = steps.pop();
      const into = steps.reduce((o, k) => (o[k] ||= {}), args);
      into[last] = el.dataset.kind === "empty" ? {} : el.type === "checkbox" ? el.checked : parse[el.dataset.kind](raw, last, el);
    }
    return args;
  }

  // keyName is how a person tells a public key from another: its comment, or
  // the end of the key.
  const keyName = (key) => { const [type, body = "", ...note] = key.split(" "); return note.join(" ") || `${type} …${body.slice(-8)}`; };

  // keyField is the SSH key of a new machine: the saved keys, all chosen, and
  // a pasted one, which is saved too. A key is required only when the site
  // has none for the person, as a dry run says. args gives what to send.
  async function keyField(given) {
    const whose = given.tenant ? { tenant: given.tenant } : {};
    const saved = await call("ssh_key_list", whose).then((r) => r.keys || [], () => []);
    const need = !saved.length && await call("machine_create", { ...whose, name: `key-check-${Date.now().toString(36)}`, dry_run: true }).then((r) => (r.requirements || []).includes("ssh_public_key"), () => true);
    const boxes = saved.map((k) => h("input", { type: "checkbox", checked: true, value: k.key }));
    const paste = h("textarea", { rows: 2, spellcheck: "false", required: need, "aria-label": saved.length ? "Another public key" : undefined, placeholder: saved.length ? "Paste another public key" : "ssh-ed25519 AAAA… you@laptop" });
    const el = saved.length ? h("fieldset", h("legend", "SSH key"), saved.map((k, i) => h("label.check", boxes[i], h("span", keyName(k.key)))), h("span.field", paste))
      : h("label.named", h("span", "SSH key"), h("span.field", paste));
    async function args() {
      const pasted = paste.value.split("\n").map((x) => x.trim()).filter(Boolean);
      const picked = boxes.filter((b) => b.checked).map((b) => b.value);
      if (saved.length && !picked.length && !pasted.length) throw new Error(t("Choose a saved key or paste one"));
      for (const key of pasted) await call("ssh_key_create", { ...whose, key });
      // All the saved keys and nothing new: the site fills them in itself.
      return pasted.length || picked.length < saved.length ? { ssh_keys: [...picked, ...pasted] } : {};
    }
    return { el, args };
  }

  // sections are the controls of More options, under their groups when the
  // tool has them.
  async function sections(tool, names, controls) {
    const groups = grouped[tool];
    if (!groups) return controls(names);
    const known = Object.values(groups).flat();
    return (await Promise.all([...Object.entries(groups), ["Advanced", names.filter((n) => !known.includes(n))]].map(async ([title, list]) => {
      const here = list.filter((n) => names.includes(n));
      return here.length ? [h("h3.group", title), ...(await controls(here))] : [];
    }))).flat();
  }

  // machineDefaults names the defaults of a new machine, as machine_create
  // picks them: the kind picks the image and the image its size. A default
  // is shown by name and still not sent, and it follows the choices above it
  // until the person picks another.
  async function machineDefaults(form) {
    const [kind, image, size] = ["kind", "image", "size"].map((n) => form.querySelector(`select[name="${n}"]`));
    const catalog = image && size ? await call("catalog_get", {}).catch(() => null) : null;
    if (!catalog) return;
    for (const o of size.options) if (catalog.sizes?.[o.value]) o.textContent = `${t(label(o.value))} (${sized(catalog.sizes[o.value])})`;
    // A default is what the select shows while the person has not picked:
    // its empty choice goes once it has a name.
    const pick = (el, v) => {
      if (el.value && el.value !== el.dataset.was) return;
      el.value = v || "";
      el.dataset.was = el.value;
      for (const o of el.options) if (!o.value) o.hidden = o.disabled = !!el.value;
    };
    const follow = () => {
      const images = (catalog.images || []).filter((i) => i.kind === (kind?.value || "vm"));
      const here = (name) => images.some((i) => i.name === name);
      if (image.value && !here(image.value)) image.value = "";
      pick(image, images.find((i) => i.default)?.name);
      for (const o of image.options) if (o.value) o.hidden = o.disabled = !here(o.value);
      pick(size, images.find((i) => i.name === image.value)?.default_size);
    };
    if (kind && !kind.value) pick(kind, "vm");
    follow();
    kind?.addEventListener("change", follow);
    image.addEventListener("change", follow);
  }

  // limits is the form of a tenant's quota (#1870): every limit with what is
  // used of it, each one to change. Only the changed ones are sent, one call
  // each, and every one is tried first, so a refused one changes nothing.
  // With a site chosen, only the limits a site has of its own are shown.
  // A plugin's dimension (GPU hours) shows its default: blank follows it (#2084).
  async function limits(a, given, subject, after) {
    const slot = h("div");
    document.body.append(slot);
    const close = () => slot.remove();
    const [list, catalog, got] = await Promise.all([call("tenant_list", { detail: "full" }), call("catalog_get", {}).catch(() => ({})),
      call("quota_get", { tenant: given.tenant, detail: "full" }).catch(() => ({}))]);
    const one = (list.tenants || []).find((x) => x.slug === given.tenant) || {};
    const q = one.quota || {};
    const limit = { ...got.quota?.limit, ...q.limit, images_gb: one.images_gb?.limit_gib };
    const used = { ...got.quota?.used, ...q.used, images_gb: one.images_gb?.used_gib };
    const perSite = "vcpu memory_mb disk_gb frozen_gb snapshots snapshot_gb backups_gb".split(" "); // as quota_update says of site
    // carrel's own dimensions, then the plugins' (a plugin that declares one
    // of carrel's own, such as snapshots, has no default of its own).
    const defaults = got.defaults || {};
    const following = new Set(got.following_default || []);
    const unit = (d) => (got.quota?.units?.[d] ? ` ${t(got.quota.units[d])}` : "");
    const name = (d) => (got.titles?.[d] ? t(got.titles[d]) : label(d));
    const dims = [...Object.keys(quotaNames), ...Object.keys(defaults).filter((d) => !quotaNames[d])].filter((d) => limit[d] !== undefined);
    const rows = dims.map((d) => {
      const plugin = d in defaults;
      const field = h("input", { name: d, type: "number", min: 0, step: 1, required: !plugin, "aria-label": name(d), autocomplete: "off" });
      const shown = plugin && following.has(d) ? "" : String(limit[d] ?? "");
      const hint = plugin ? String(defaults[d]) : "";
      field.value = field.dataset.was = shown;
      field.placeholder = hint;
      const usedText = t("{n} used", { n: +(+used[d] || 0).toFixed(1) });
      const sub = plugin ? t("{used}, default {limit}{unit}", { used: usedText, limit: +(+defaults[d]).toFixed(1), unit: unit(d) }) : usedText;
      return { d, plugin, field, shown, hint, el: h("label.row", h("div.grow", h("div.name", name(d)), h("div.sub", sub)), h("span.field", field)) };
    });
    const sites = (catalog.sites || []).map((x) => x.name);
    const site = sites.length > 1 && h("select", { "aria-label": "Site", onchange: () => {
      for (const r of rows) {
        r.el.hidden = !!site.value && !perSite.includes(r.d);
        if (!perSite.includes(r.d)) continue; // counts once per tenant, hidden
        r.field.required = !site.value && !r.plugin;
        // A site's own limit is not known here: blank, the total as its hint.
        r.field.value = r.field.dataset.was = site.value ? "" : r.shown;
        r.field.placeholder = site.value ? String(limit[r.d] ?? "") : r.hint;
      }
    } }, h("option", { value: "" }, "All sites"), sites.map((n) => h("option", { value: n }, n)));
    const status = h("span.sub.status.error", { role: "status" });
    const submit = h("button.btn.default", { type: "submit" }, a.label);
    const run = async () => {
      status.textContent = "";
      const changed = rows.filter((r) => !r.el.hidden && r.field.value.trim() !== r.field.dataset.was);
      if (!changed.length) return close();
      // A blank plugin limit is null: the tenant follows the plugin's default.
      const amount = (r) => (r.plugin && !site?.value && r.field.value.trim() === "" ? null : Number(r.field.value));
      const args = (r) => ({ tenant: given.tenant, dimension: r.d, amount: amount(r), ...(site?.value ? { site: site.value } : {}) });
      submit.disabled = true;
      submit.textContent = t("Working…");
      const done = [];
      let r;
      try {
        for (r of changed) await call(a.tool, { ...args(r), dry_run: true });
        for (r of changed) await call(a.tool, args(r)), done.push(name(r.d));
        after();
        return close();
      } catch (err) {
        status.replaceChildren(`${t(name(r.d))}: ${err.message.replace(/\.?$/, ".")} ${done.length ? t("{names} changed.", { names: done.map((x) => t(x)).join(", ") }) : t("Nothing changed.")}`, idLine(err.id));
        if (done.length) after();
      }
      submit.disabled = false;
      submit.textContent = a.label;
    };
    const form = h("form.inline", { onsubmit: (e) => { e.preventDefault(); run(); } },
      site ? h("label.named", h("span", "Site"), h("span.field", site)) : null, h("div.rows", rows.map((r) => r.el)), status, submit, h("button.btn.ghost", { type: "button", onclick: close }, "Cancel"));
    modal(slot, t("{action}: {name}", { action: t(a.label), name: subject }), form).addEventListener("close", close);
  }

  // requestQuota is the form of a quota request (app.js): how much more, not
  // the new total (#1923).
  function requestQuota(a, given, after) {
    const slot = h("div");
    document.body.append(slot);
    const close = () => slot.remove();
    const form = requestForm(slot, given.tenant ? { slug: given.tenant } : null, after, () => { close(); after(); });
    modal(slot, a.label, form).addEventListener("close", close);
  }

  // open shows an action's form, runs it and shows what came out of it. given
  // are the arguments the page already answers. Something to read is read at
  // once, with its options below.
  async function open(a, given, subject, after, row = {}) {
    if (a.tool === "quota_update") return limits(a, given, subject, after);
    if (a.tool === "request_create" && a.given?.kind === "quota") return requestQuota(a, given, after);
    // An action fixed to one kind of a tool (request_create) gives its
    // arguments and shows only the fields that kind takes.
    given = { ...a.given, ...given };
    const tool = tools.all.get(a.tool);
    const { properties = {}, required = [] } = tool.inputSchema;
    const keys = a.keys && properties.ssh_keys && !("ssh_keys" in given) ? await keyField(given) : null;
    const names = Object.keys(properties).filter((n) => !envelope.includes(n) && !(n in given) && !(keys && n === "ssh_keys")
      && (!a.given || required.includes(n) || a.show?.includes(n)));
    const main = [...new Set([...required, ...(a.show || [])])].filter((n) => names.includes(n) && n !== "confirm");
    const rest = names.filter((n) => !main.includes(n) && n !== "confirm");
    const update = /_update$/.test(a.tool);
    const controls = (list) => Promise.all(list.map((n) => input(n, properties[n], { required: required.includes(n), shown: a.show?.includes(n), update, now: update ? row[n] : undefined, tool: a.tool, given })));
    const reads = !!tool.annotations?.readOnlyHint;
    const slot = h("div");
    document.body.append(slot); // the page under it is drawn again
    const close = () => { slot.remove(); };
    const status = h("span.sub.status.error", { role: "status" });
    const working = h("div");
    const name = t(reads ? "Show" : a.label);
    const submit = h(risky(a) ? "button.btn.destructive" : "button.btn.default", { type: "submit" }, name);
    const result = h("div.rows.result");
    const confirm = names.includes("confirm") && (properties.confirm.type === "boolean" ? h("label.check", h("input", { name: "confirm", type: "checkbox", "data-was": "false", required: required.includes("confirm") }), h("span", "I am sure"))
      : h("label.named", h("span", a.confirm ? t("Type {what}", { what: t(a.confirm) }) : subject ? t("Type {name} to confirm", { name: subject }) : "Type its name to confirm"), h("span.field", h("input", { name: "confirm", "data-was": "", "data-kind": "text", required: required.includes("confirm"), autocomplete: "off", autocapitalize: "none", spellcheck: "false" }))));
    // preview asks what the change would do; a code it answers is filled in.
    const preview = a.preview && h("button.btn.outline", { type: "button", onclick: async () => {
      status.textContent = "";
      if (!form.reportValidity()) return;
      preview.disabled = true;
      try {
        const answer = await call(a.tool, { ...read(form), ...given, confirm: undefined, dry_run: true });
        result.replaceChildren(...facts(answer));
        const code = form.querySelector('[name="confirm"]');
        if (typeof answer.confirm === "string" && code) code.value = answer.confirm;
      } catch (err) {
        tell(status, err, form);
      }
      preview.disabled = false;
    } }, "Preview");
    const run = async () => {
      status.textContent = "";
      submit.disabled = true;
      submit.textContent = t(reads ? "Reading…" : "Working…");
      try {
        const args = { ...read(form), ...(keys ? await keys.args() : {}), ...given };
        // A form that goes waits a moment: a request that fails at once
        // keeps the form and what was typed in it.
        if ("wait_seconds" in properties && !reads) args.wait_seconds = a.go ? 2 : 0;
        const answer = await call(a.tool, args);
        if (a.go && answer.operation?.done) await follow(answer);
        if (a.go) {
          location.href = to(a.go(args, answer));
          return;
        }
        const shown = facts(reads ? (answer.operations?.length === 1 ? answer.operations[0] : answer) : await follow(answer, working));
        if (reads) result.replaceChildren(...(shown.length ? shown : [empty("Nothing to show.")]));
        else {
          after();
          if (a.quiet || /[_-](delete|detach|remove|cancel)$/.test(a.tool) || !shown.length) return close();
          form.replaceChildren(h("div.rows.result", shown), h("button.btn.default", { type: "button", onclick: close }, "Done"));
          return;
        }
      } catch (err) {
        tell(status, err, form);
      }
      submit.disabled = false;
      submit.textContent = name;
    };
    const form = h("form.inline", { onsubmit: (e) => { e.preventDefault(); run(); } }, reads ? result : null, a.note && h("p.sub", a.note), await controls(main), keys?.el,
      rest.length ? h("details.options", { open: !main.length && !Object.keys(given).length }, h("summary", reads ? "Options" : "More options"), h("div.stacked", await sections(a.tool, rest, controls))) : null, a.preview ? result : null, confirm, working, status, preview || null, !reads || names.length ? submit : null, h("button.btn.ghost", { type: "button", onclick: close }, reads ? "Close" : "Cancel"));
    if (a.tool === "machine_create") await machineDefaults(form);
    modal(slot, subject ? t("{action}: {name}", { action: t(a.label), name: subject }) : a.label, form).addEventListener("close", close);
    if (reads && !main.length && (Object.keys(given).length || !rest.length)) {
      result.replaceChildren(skeleton(3));
      await run();
      if (status.textContent) result.replaceChildren();
    }
  }

  // ---- Pages ----

  const kindOf = (word) => (["failed", "error", "conflict", "expired", "rejected", "revoked", "offline", "denied"].includes(word) ? "bad" : !word || ["ready", "active", "assigned", "attached", "approved", "deleted", "verified", "succeeded", "ok", "done", "claimed", "resolved"].includes(String(word).toLowerCase()) ? "" : ["cancelled", "stopped", "suspended"].includes(word) ? "off" : "busy");

  // act makes the buttons of a list of actions: the first by itself, or all
  // of them in a menu.
  const entries = (list, given, subject, after, x) => list.map((a) => [a.label, () => open(a, given, subject, after, x), risky(a)]);
  function rowMenu(title, items) {
    const d = menu("⋯", items);
    d.firstChild.setAttribute("aria-label", t("Actions for {name}", { name: t(title) }));
    return d;
  }
  function headActions(p, given, after) {
    const [first, ...others] = offered(tools.all, p.head);
    return [others.length ? menu("More", entries(others, given, "", after)) : null, first && h(tools.all.get(first.tool).annotations?.readOnlyHint ? "button.btn.outline" : "button.btn.default", { onclick: () => open(first, given, "", after) }, first.label)];
  }

  // resource is the page of one kind: its things and what can be done. A
  // list that is of one machine has the machine chosen above it.
  async function resource(p) {
    const reload = () => resource(p);
    const list = h("div", skeleton(3));
    const given = { ...p.args };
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
    const issuer = p.issuer && document.body.dataset.issuerAdmin;
    actions.replaceChildren(...[issuer && h("a.btn.ghost", { href: issuer, target: "_blank", rel: "noopener" }, "Add people"), ...headActions(p, p.args ? {} : given, reload)].filter(Boolean));
    if (!tool) return list.replaceChildren();
    let result;
    try {
      result = await call(p.list.tool, given);
    } catch (e) {
      list.replaceChildren(failed(e, reload));
      return;
    }
    if (p.bars) return list.replaceChildren(bars(p, result));
    // A plugin from before lists said how they read: the things in its answer,
    // by name, or the answer as it is.
    if (p.plugin && !tool.output) {
      const [key, found] = Object.entries(result).find(([, v]) => Array.isArray(v) && v.every((x) => x && !scalar(x))) || [];
      const plain = ({ name, id, ...x }) => Object.fromEntries(Object.entries({ name: name ?? id, ...x }).filter(([, v]) => v !== undefined && scalar(v)));
      const read = facts(found ? { [key]: found.map(plain) } : result);
      return list.replaceChildren(...(read.length ? read : [empty(nothing(p))]));
    }
    const rows = things(p, result, p.args ? {} : given, reload);
    list.replaceChildren(rows.length ? filterable(h("div.rows", rows)) : empty(nothing(p)));
  }
  const nothing = (p) => p.none || t("No {things} yet.", { things: lang === "en" ? p.title.replace(/^[A-Z](?=[a-z])/, (c) => c.toLowerCase()) : t(p.title) });

  // things makes the rows of a list's answer, each with its actions.
  function things(p, result, given, after, keep = () => true) {
    const all = p.rows ? p.rows(result) : result[tools.all.get(p.list.tool).output.list] || [];
    return all.filter(keep).map((x) => {
      const [title, details, state] = p.row(x);
      const mine = offered(tools.all, p.actions).filter((a) => !a.when || a.when(x));
      const named = !p.arg || p.arg.endsWith("_id") || p.field === "id" ? title : String(x[p.field]);
      const args = p.arg ? { ...given, [p.arg]: x[p.field] } : given;
      const keys = sortable(title, details, state);
      // The id is not shown, but a link to one thing finds it (#1868).
      if (p.field === "id" && x.id) keys["data-text"] += ` ${String(x.id).toLowerCase()}`;
      return h("div.row", keys, dot(kindOf(state), state ? capital(state) : ""), h("div.grow", h("div.name", title), details && h("div.sub", details)), state && h("span.sub", capital(state)),
        mine.length ? rowMenu(title, entries(mine, args, named, after, x)) : null);
    });
  }

  // ---- Filter and sort (#1866) ----
  //
  // sortable is what a row is filtered and sorted by, as its data: the words
  // the page shows of it, not its menu. labels are a machine's, one a line.
  const sortable = (name, details = "", state = "", labels = []) => ({ "data-name": String(name ?? ""), "data-state": state || "", "data-labels": labels.join("\n"),
    "data-text": [name, details, state, state && t(capital(state)), ...labels].filter(Boolean).join(" ").toLowerCase() });
  const order = (a, b) => a.localeCompare(b, undefined, { numeric: true, sensitivity: "base" });
  // filterable puts a filter box over a list longer than a glance, and heads
  // that sort it by name or state; the list starts in the order of its tool,
  // newest first where that is what it is. What is chosen stays in the
  // address, so the page drawn again after an action keeps it. sort: false
  // keeps the order of a table that has its own.
  function filterable(parent, { sort = true, content = parent } = {}) {
    const items = [...parent.children];
    const asked = new URLSearchParams(location.search);
    if (items.length <= 5 && !asked.get("q") && !asked.get("label")) return content;
    const keep = (k, v) => { const u = new URL(location.href); if (v) u.searchParams.set(k, v); else u.searchParams.delete(k); history.replaceState(null, "", u); };
    const box = h("input", { type: "search", name: "q", placeholder: "Filter", "aria-label": "Filter", "aria-keyshortcuts": "/", autocomplete: "off", autocapitalize: "none", spellcheck: "false",
      oninput: () => { keep("q", box.value.trim()); draw(); },
      onkeydown: (e) => { if (e.key !== "Escape") return; e.preventDefault(); if (box.value) { box.value = ""; keep("q", ""); draw(); } else box.blur(); } });
    box.value = asked.get("q") || "";
    const tags = [...new Set(items.flatMap((x) => (x.dataset.labels || "").split("\n").filter(Boolean)))].sort(order);
    const pick = tags.length ? h("select", { "aria-label": "Label", onchange: () => { keep("label", pick.value); draw(); } }, h("option", { value: "" }, "Every label"), tags.map((t) => h("option", { value: t }, t))) : null;
    if (pick) pick.value = tags.includes(asked.get("label")) ? asked.get("label") : "";
    let by = /^-?(name|state)$/.test(asked.get("sort")) ? asked.get("sort") : "";
    const heads = !sort ? [] : [["name", "Name"], items.some((x) => x.dataset.state) && ["state", "State"]].filter(Boolean).map(([key, text]) =>
      h("button.sort", { type: "button", "data-key": key, "data-text": text, onclick: () => { by = by === key ? `-${key}` : by === `-${key}` ? "" : key; keep("sort", by); draw(); } }, text));
    const none = empty("Nothing matches.");
    none.hidden = true;
    function draw() {
      const words = box.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
      let shown = 0;
      for (const x of items) {
        const ok = words.every((w) => x.dataset.text.includes(w)) && (!pick?.value || x.dataset.labels.split("\n").includes(pick.value));
        x.hidden = !ok;
        shown += ok;
      }
      none.hidden = !!shown;
      const [key, way] = by.startsWith("-") ? [by.slice(1), -1] : [by, 1];
      parent.replaceChildren(...(key ? [...items].sort((a, b) => way * (order(a.dataset[key], b.dataset[key]) || order(a.dataset.name, b.dataset.name))) : items));
      for (const b of heads) {
        const on = b.dataset.key === key;
        b.textContent = `${t(b.dataset.text)}${on ? (way > 0 ? " ↑" : " ↓") : ""}`;
        b.setAttribute("aria-label", t(!on ? "Sort by {what}" : way > 0 ? "Sort by {what}, ascending" : "Sort by {what}, descending", { what: t(b.dataset.text).toLowerCase() }));
      }
    }
    draw();
    return h("div.filtered", h("div.filter-bar", h("span.field.grow", box), pick && h("span.field.label-pick", pick)), heads.length ? h("div.list-head", heads) : null, content, none);
  }
  // "/" goes to the filter of the page, as on the docs.
  document.addEventListener("keydown", (e) => {
    if (e.key !== "/" || e.metaKey || e.ctrlKey || e.altKey || e.target.closest?.("input, textarea, select, [contenteditable]") || document.querySelector("dialog[open]")) return;
    const box = document.querySelector(".filter-bar input");
    if (!box) return;
    e.preventDefault();
    box.focus();
    box.select();
  });

  // bars is a table of what each tenant uses of its limits, the fullest first.
  function bars(p, result) {
    const rows = (result[tools.all.get(p.list.tool).output.list] || []).map((t) => {
      const limit = { ...result.default_limit, ...t.own_limit };
      const cells = p.bars.map(([, key, by, unit]) => ({ used: (t.used?.[key] || 0) / by, limit: (limit[key] || 0) / by, unit }));
      return { slug: t.slug, cells, full: Math.max(...cells.map((c) => (c.limit ? c.used / c.limit : 0))) };
    }).sort((a, b) => b.full - a.full || a.slug.localeCompare(b.slug));
    const n = (x) => String(+x.toFixed(1));
    const body = h("tbody", rows.map((r) => h("tr", sortable(r.slug), h("td", r.slug), r.cells.map((c, i) => {
      const part = c.limit ? c.used / c.limit : 0;
      return h(i > 1 ? "td.num.hide-phone" : "td.num", t("{used} of {limit}{unit}", { used: n(c.used), limit: n(c.limit), unit: c.unit }), bar(part * 100, `${r.slug} ${p.bars[i][0]}`));
    }))));
    return filterable(body, { sort: false, content: h("div.table.usage", h("table", h("thead", h("tr", h("th", "Tenant"), p.bars.map(([name], i) => h(i > 1 ? "th.hide-phone" : "th", name)))), body)) });
  }

  // brief is a page's first rows as a section of another page, with a link to
  // the rest. It is null when the account has no tool for it.
  function brief(path, { keep, most = 5, none, after } = {}) {
    const p = page(path);
    if (!available(p)) return null;
    return later(call(p.list.tool, p.args), (result) => {
      const rows = things(p, result, {}, after, keep);
      return section(p.title, h("a.btn.ghost", { href: path }, "Show all"), rows.length ? h("div.rows", rows.slice(0, most)) : empty(none || nothing(p)));
    }, 3, p.title);
  }

  // machineSettings is the section of a machine's page with the rest of what
  // can be done to it.
  function machineSettings(m, after) {
    const rows = settings.filter((s) => !s.for || s.for(m)).map((s) => {
      const mine = offered(tools.all, s.actions).filter((a) => !a.when || a.when(m));
      const now = s.now(m);
      // A setting with nothing to do is shown when it says something (info).
      return mine.length || (s.info && now) ? h("div.row", h("div.grow", h("div.name", s.title), now && h("div.sub", now)),
        !mine.length ? null : mine.length > 1 ? rowMenu(s.title, entries(mine, { machine: m.name }, m.name, after, m)) : h("button.btn.ghost", { onclick: () => open(mine[0], { machine: m.name }, m.name, after, m) }, mine[0].label)) : null;
    }).filter(Boolean);
    return rows.length ? section("Settings", null, h("div.rows", rows)) : null;
  }

  return { sidebar, resource, page, machineSettings, headActions, brief, filterable, sortable };
}
