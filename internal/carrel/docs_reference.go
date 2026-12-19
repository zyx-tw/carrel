package carrel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The parts of the documentation that come from the code. A page names one
// on a line of its own, such as {{config-keys}}, and {{version}} anywhere;
// the page is filled in when it is rendered, so it cannot drift from this
// binary. docs_site_test.go refuses a page that names an unknown part.

var docParts = map[string]func(arg string) string{
	"config-keys":   func(string) string { return configReference() },
	"theme-keys":    func(string) string { return themeReference() },
	"theme-fonts":   func(string) string { return themeFontTable() },
	"theme-builtin": func(name string) string { return themeSource(name) },
	"tool-index":    func(string) string { return toolIndex() },
	"tools":         toolReference,
	"http-routes":   func(string) string { return routeReference() },
	"images":        func(string) string { return imageTable() },
	"sizes":         func(string) string { return sizeTable() },
	"error-codes":   func(string) string { return errorReference() },
}

var docPart = regexp.MustCompile(`(?m)^\{\{([a-z-]+)(?: ([a-z]+))?\}\}$`)

func fillReference(src string) (string, error) {
	var failed error
	out := docPart.ReplaceAllStringFunc(src, func(line string) string {
		m := docPart.FindStringSubmatch(line)
		part := docParts[m[1]]
		if part == nil {
			failed = fmt.Errorf("no generated part is named %q", m[1])
			return ""
		}
		return strings.TrimSpace(part(m[2]))
	})
	out = strings.ReplaceAll(out, "{{version}}", "v"+Version)
	if failed == nil && strings.Contains(out, "{{") {
		failed = fmt.Errorf("a generated part must be alone on its line: %s", out[strings.Index(out, "{{"):][:20])
	}
	return out, failed
}

// docText is text from the code as Markdown: nothing in it is markup.
var docEscape = strings.NewReplacer(`\`, `\\`, `<`, `\<`, `*`, `\*`, `[`, `\[`, `|`, `\|`, "`", "\\`", `_`, `\_`, "winlab.tw", "example.org", "\n", " ")

func docText(s string) string { return docEscape.Replace(strings.TrimSpace(s)) }

func docCode(s string) string { return "`" + strings.ReplaceAll(s, "|", `\|`) + "`" }

// ---- config.json ----

// configKey documents one key of config.json. The type and the default come
// from Config; the rest is written here, beside the code, and a test fails
// when a key has no entry or an entry has no key.
type configKey struct {
	path, text string
	since      string // empty: v0.11.0 or older
}

type configGroup struct {
	title string
	keys  []configKey
}

var configGroups = []configGroup{
	{"The site", []configKey{
		{"origin", "The address people and their agents reach carrel at. Its host must be under `domain`, and not `domain` itself.", ""},
		{"domain", "Required. The DNS zone carrel names hosts under: a tenant gets `*.<tenant>.<domain>`. A lower-case DNS name.", "v0.19.0"},
		{"domain_is_public_suffix", "Set it when `domain` is on the Public Suffix List. Each tenant's name is then its own registered domain at Let's Encrypt, with its own certificate limits.", "v0.34.0"},
		{"public_host", "The name people reach SSH ports and the jump host at. A lower-case DNS name.", "v0.19.0"},
		{"site", "A short name for this site, one DNS label of at most 32 characters. It tags the DNS records carrel owns. Use the same name in the site file. Two sites that share a DNS zone need different names. Do not change it later: carrel would not know its own records any more.", "v0.12.0"},
		{"site_aliases", "Names this site had before. Carrel rewrites stored records that carry one of them when it starts. None may name a configured site.", "v0.64.0"},
		{"organization", "Whose accounts sign in, as the pages say it. Left out, it is `WinLab`. An empty string shows Carrel alone.", "v0.47.0"},
		{"theme", "The look of the pages: `zyx`, `winlab`, the absolute path of a theme file, or the theme itself as an object. See [Themes](../operate/themes.md).", "v0.68.0"},
		{"database", "Required. The SQLite file that holds carrel's state.", ""},
		{"site_marks_file", "Keeps the next private site number outside the database, so a restored older database never gives a number out twice. Left out, it is `site-marks.json` beside the database.", "v0.24.0"},
	}},
	{"Sign-in", []configKey{
		{"issuer", "The OpenID Connect issuer people sign in with: an https address with no query. Left out, carrel signs people in itself with Carrel accounts.", ""},
		{"oidc", "The issuer's claims and groups.", "v0.19.0"},
		{"oidc.audience", "The `aud` every access token must carry.", "v0.19.0"},
		{"oidc.client_id", "The client carrel signs people in with. A token names it in `azp`, or in `client_id` when it has no `azp`.", "v0.19.0"},
		{"oidc.client_secret_file", "A file with the secret of a confidential client. Left out, the client is public and sends no secret.", "v0.19.0"},
		{"oidc.username_claim", "The claim that holds the username.", "v0.19.0"},
		{"oidc.groups_claim", "The claim that holds the groups.", "v0.19.0"},
		{"oidc.admin_groups", "Required with `issuer`. Patterns over group names without the leading `/`. Members of a matching group are admins. `*` does not cross a `/`.", "v0.19.0"},
		{"oidc.member_groups", "Required with `issuer`. Patterns as above. A token in none of the admin or member groups is refused.", "v0.19.0"},
		{"oidc.project_group_prefix", "A group `<prefix><name>` makes its members members of the project tenant `<name>`. Left out, there are no project tenants.", "v0.19.0"},
		{"hosted_redirects", "More OAuth callback addresses of hosted clients that may register.", ""},
		{"keycloak_url", "The Keycloak base address, for the check that ends the access of people who left. Set all 4 `keycloak_` keys or none. With `keycloak_realm` it must form `issuer`.", ""},
		{"keycloak_realm", "The realm: one path segment.", ""},
		{"keycloak_client_id", "A confidential client that has the `view-users` role.", ""},
		{"keycloak_client_secret_file", "A file with that client's secret.", ""},
		{"alumni_group", "The group that ends a membership, as a path under a parent. It must match no admin or member group. Left out, it is `lab-member/alumni`.", "v0.32.0"},
		{"alumni_grace_days", "Days that the machines of someone who left keep running before carrel stops them.", "v0.19.0"},
	}},
	{"Nodes", []configKey{
		{"nodes", "Required unless `no_machines` is set. The Proxmox VE nodes.", ""},
		{"nodes[].name", "The node's name in Proxmox VE. No two nodes share one.", ""},
		{"nodes[].target", "The SSH target that reaches the node. No two nodes share one.", ""},
		{"nodes[].transport", "How carrel reaches the node: `ssh`, or `agent` when the node's carrel-agent connects out to `agent_listen`. Left out, it is `ssh`.", "v0.12.0"},
		{"nodes[].agent_token_sha256", "The SHA-256 of the agent's token: 64 lower-case hex characters. Required with `agent`, unless `agent_certificate` is set.", "v0.12.0"},
		{"nodes[].agent_source", "The IP address the agent connects from. Required with `agent`.", "v0.12.0"},
		{"nodes[].agent_certificate", "The name the agent's client certificate must carry. When it is set, the agent's token is refused. It needs `agent_client_ca_file` and `agent_provisioner`.", "v0.14.0"},
		{"ssh_config", "The SSH client configuration carrel uses to reach the nodes.", ""},
		{"infrastructure_subnets", "The site's own networks, such as its management and VPN networks, that no managed private network may overlap. carrel's `10.200.0.0/16` is always refused. Left out, it is B09's: `10.254.0.0/16`, `192.168.13.0/24` and `172.31.255.0/24`.", ""},
		{"agent_listen", "The address and port node agents connect to, such as `10.200.0.3:8443`. Required when a node uses `agent`.", "v0.12.0"},
		{"agent_cert_file", "The certificate that listener serves. Agents pin its CA.", "v0.12.0"},
		{"agent_key_file", "The key of that certificate.", "v0.12.0"},
		{"agent_client_ca_file", "The root that agents' client certificates chain to.", "v0.14.0"},
		{"agent_provisioner", "The key id of the step-ca provisioner that issues those certificates.", "v0.14.0"},
		{"no_machines", "A control plane with no nodes, such as a main site. It needs `no_gateway` and no `nodes`.", "v0.46.0"},
		{"sites", "The sites by name, in place of the flat keys `site`, `public_address`, `nodes`, `fetch`, `no_gateway`, `service_hosts` and `ipv6_prefix`. This release runs 1 site.", "v0.23.0"},
		{"sites[].name", "As `site`.", "v0.23.0"},
		{"sites[].public_address", "As `public_address`.", "v0.23.0"},
		{"sites[].nodes", "As `nodes`, with the same keys in each node.", "v0.23.0"},
		{"sites[].fetch", "As `fetch`.", "v0.23.0"},
		{"sites[].no_gateway", "As `no_gateway`.", "v0.23.0"},
		{"sites[].service_hosts", "As `service_hosts`.", "v0.23.0"},
		{"sites[].ipv6_prefix", "As `ipv6_prefix`.", "v0.23.0"},
	}},
	{"Public entry", []configKey{
		{"public_address", "The public IPv4 address of the first exit node. Left out, nothing is reached from the internet, and `ssh_jump` is required.", ""},
		{"no_gateway", "The site has no HTTPS gateway, so no tool publishes a name.", "v0.23.0"},
		{"ssh_jump", "People reach machines through the SSH jump host.", ""},
		{"jump_access_token_file", "A file with the token the jump host sends when it asks who may log in. Left out, that endpoint refuses every call.", "v0.34.0"},
		{"trusted_proxy", "The one IP address whose `X-Forwarded-For` names the client.", "v0.46.0"},
		{"ipv6_prefix", "The site's routed IPv6 prefix for machines. Left out, machines have IPv4 only.", ""},
		{"webhook_blocked_ranges", "CIDR ranges that webhooks must not reach, on top of the private and reserved ones.", "v0.19.0"},
	}},
	{"DNS and certificates", []configKey{
		{"cloudflare_zone", "The Cloudflare zone that holds `domain`. Set it with `cloudflare_token`, or set neither.", ""},
		{"cloudflare_token", "A token that edits that zone's DNS.", ""},
		{"cloudflare_api", "The address of Cloudflare's API. Only a test changes it.", ""},
		{"certificate_dir", "Where carrel keeps certificates.", ""},
		{"certificate_budget", "Carrel stops asking for new certificates once this many were issued in the last 7 days. From 1 to 50.", "v0.34.0"},
		{"acme_directory", "The ACME directory certificates come from.", ""},
		{"acme_email", "The contact address of the ACME account.", ""},
		{"zone_dir", "Where carrel keeps the credentials of zones an admin added with `zone_create`.", ""},
	}},
	{"Keys and certificate authorities", []configKey{
		{"ssh_user_ca", "The public key of an SSH user CA: the type and the base64, with no comment. New machines also trust certificates it signs for their creator.", ""},
		{"portal_keys_url", "A service that answers with a person's SSH keys: an https address with no query. It needs `portal_keys_token_file`.", ""},
		{"portal_keys_token_file", "A file with the read key of that service.", ""},
		{"database_ca_cert_file", "The CA that signs the certificates of database machines and their clients.", "v0.28.0"},
		{"database_ca_key_file", "The key of that CA.", "v0.28.0"},
		{"shared_database", "The database machine that holds members' shared databases (`database_create`): an object with `tenant` and `machine`, a machine made with `machine_create` `database` in that tenant. Left out, `database_create` answers unsupported.", "v0.83.0"},
		{"shared_database.tenant", "The tenant of the shared database machine, such as the admin's own.", "v0.83.0"},
		{"shared_database.machine", "The name of the shared database machine.", "v0.83.0"},
	}},
	{"Apps and services", []configKey{
		{"apps_dir", "Where carrel keeps the releases of apps.", ""},
		{"apps_disk_headroom_bytes", "The free disk space that store keeps. Left out, it is 2 GiB.", ""},
		{"deployd_binary", "The carrel-deployd program a machine downloads.", ""},
		{"gitlab_issuers", "The GitLab instances whose CI tokens can deploy an app, as lower-case https origins with no trailing slash. An empty list turns GitLab off.", ""},
		{"service_hosts", "The machines that run services.", "v0.19.0"},
		{"service_hosts[].name", "The host's name: lower-case letters, digits and dashes, at most 32 characters.", "v0.19.0"},
		{"service_hosts[].router", "The IPv4 address and port of its router.", "v0.19.0"},
		{"service_hosts[].token_sha256", "The SHA-256 of the host's token: 64 lower-case hex characters.", "v0.19.0"},
		{"service_env_key", "Encrypts the environment values of services in the database: 32 bytes in standard base64. Without it, services take no environment.", "v0.19.0"},
		{"service_env_old_keys", "Earlier values of `service_env_key`. They only open old values. Keep one until nothing sealed with it is left.", "v0.19.0"},
	}},
	{"Integrations", []configKey{
		{"telemetry_url", "An OTLP/HTTP collector for logs, metrics and traces. Left out, nothing leaves the control plane.", ""},
		{"telemetry_token_file", "A file with a bearer token for the collector. `telemetry_url` must then be https.", ""},
		{"netbox", "The NetBox sync, an object. It is off until it has `\"enabled\": true`. See [NetBox sync](../operate/netbox.md).", ""},
		{"report_to", "The main site this site reports its health to: an https origin, or `off`. Left out, it is the main site when `issuer` is the main site's own.", "v0.56.0"},
		{"report_claim", "The claim code from the main site that names the organization in those reports.", "v0.64.0"},
		{"orgs", "On a main site, an empty object turns on the register of organizations.", "v0.49.0"},
	}},
	{"Private sites", []configKey{
		{"pairing_listen", "The public listener where the agent of a private site redeems its pairing code. Set all 5 `pairing_` keys or none.", "v0.24.0"},
		{"pairing_url", "The address that agent dials.", "v0.24.0"},
		{"pairing_cert_file", "The certificate the listener serves. It must name the host of `pairing_url`.", "v0.24.0"},
		{"pairing_key_file", "The key of that certificate.", "v0.24.0"},
		{"pairing_ca_file", "The CA that certificate chains to. The pairing code pins it.", "v0.24.0"},
		{"private_site_ca_cert_file", "The CA that signs the client certificates of private sites' agents. Set it with its key.", "v0.25.0"},
		{"private_site_ca_key_file", "The key of that CA.", "v0.25.0"},
	}},
	{"Importing machines and images", []configKey{
		{"fetch", "The site has an image fetcher, so `image_import` and `iso_import` work.", ""},
		{"source_dir", "Where carrel keeps the credentials of import sources.", "v0.19.0"},
		{"import_target_endpoint", "The API address of the node that receives imported machines: a host, or a host and port.", "v0.19.0"},
		{"import_target_node", "The configured node behind that address.", "v0.19.0"},
		{"import_target_token_id", "The API token on that node. Its secret is the file `_target.secret` in `source_dir`.", "v0.19.0"},
		{"import_target_fingerprint", "The fingerprint of that node's certificate.", "v0.19.0"},
		{"import_hop_storage", "The directory storage that disks of stopped machines land on first.", "v0.19.0"},
	}},
	{"Waits and limits", []configKey{
		{"guest_ready_timeout", "Seconds to wait for a new machine to finish its first boot.", ""},
		{"application_ready_timeout", "Seconds to wait for a machine's applications after that.", ""},
		{"guest_poll_interval", "Seconds between 2 looks at a machine that is starting.", ""},
		{"migration_slot_retry_seconds", "Seconds before a migration asks for a free slot again.", ""},
		{"migration_bwlimit_kib", "The bandwidth of one migration, in KiB a second.", ""},
		{"max_pending_operations", "Operations that may wait at the same time on the site.", ""},
		{"max_tenant_pending_operations", "Operations that may wait at the same time in one tenant.", ""},
		{"frozen_total_gb", "The most disk space all frozen machines may hold together, in GiB. Left out, there is no limit.", ""},
		{"freeze_release", "The quota dimensions that freezing a machine gives back. Left out, carrel uses its own list.", ""},
	}},
	{"Other", []configKey{
		{"vm_environment", "What `catalog_get` says about the software in the site's images.", ""},
		{"skills_hidden", "Skills that `skill_list` and `skill_get` do not show.", "v0.19.0"},
	}},
}

// configTypes is the type of every key, by path, from Config itself.
func configTypes() map[string]string {
	out := map[string]string{}
	var walk func(prefix string, t reflect.Type)
	walk = func(prefix string, t reflect.Type) {
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			path, ft := prefix+name, f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			switch {
			case ft == reflect.TypeFor[json.RawMessage]():
				out[path] = "String or object"
			case ft.Kind() == reflect.Struct:
				out[path] = "Object"
				walk(path+".", ft)
			case ft.Kind() == reflect.Map:
				out[path] = "Object"
			case ft.Kind() == reflect.Slice && ft.Elem().Kind() == reflect.Struct:
				out[path] = "List of objects"
				// A site's nodes and service hosts take the keys of the flat ones.
				if prefix == "" {
					walk(path+"[].", ft.Elem())
				}
			case ft.Kind() == reflect.Slice:
				out[path] = "List of strings"
			case ft.Kind() == reflect.Bool:
				out[path] = "Boolean"
			case ft.Kind() == reflect.String:
				out[path] = "String"
			default:
				out[path] = "Number"
			}
		}
	}
	walk("", reflect.TypeFor[Config]())
	return out
}

// configDefaults are the values WithDefaults fills in on a site whose domain
// is example.org.
func configDefaults() map[string]string {
	out := map[string]string{}
	given := Config{Domain: "example.org", Database: "/var/lib/carrel/carrel.db"}
	var before, after D
	must(json.Unmarshal(encoded(given), &before))
	must(json.Unmarshal(encoded(given.WithDefaults()), &after))
	var walk func(prefix string, was, is D)
	walk = func(prefix string, was, is D) {
		for key, v := range is {
			if in, ok := v.(map[string]any); ok {
				walk(prefix+key+".", obj(was[key]), in)
				continue
			}
			if !reflect.DeepEqual(was[key], v) && v != nil {
				out[prefix+key] = string(encoded(v))
			}
		}
	}
	walk("", before, after)
	return out
}

func configReference() string {
	types, defaults := configTypes(), configDefaults()
	var b strings.Builder
	for _, g := range configGroups {
		fmt.Fprintf(&b, "## %s\n\n", g.title)
		for _, k := range g.keys {
			facts := []string{types[k.path]}
			if types[k.path] == "Boolean" {
				facts = append(facts, "default `false`")
			} else if d := defaults[k.path]; d != "" {
				facts = append(facts, "default "+docCode(d))
			}
			if k.since != "" {
				facts = append(facts, "since "+k.since)
			}
			fmt.Fprintf(&b, "### `%s`\n\n%s.\n\n%s\n\n", k.path, strings.Join(facts, ", "), k.text)
		}
	}
	return b.String()
}

// ---- Themes ----

// themeColorUse is where each color of themeColors shows.
var themeColorUse = map[string]string{
	"background":         "The page, menus and dialogs",
	"foreground":         "Text, and the dark part of a meter",
	"primary":            "The main button of a page",
	"primary-foreground": "Text on the main button",
	"muted":              "Code blocks, badges, the empty part of a meter and the row under the pointer",
	"muted-foreground":   "Secondary text, table headings and the links in the corners",
	"destructive":        "Delete buttons and error messages",
	"border":             "The lines between rows and around menus",
	"input":              "The frame of a text field",
	"ring":               "The frame of the field or button that has focus",
	"data-low":           "Running, healthy, low use",
	"data-mid":           "Working, filling up",
	"data-high":          "Failed, full",
}

var themeRadiusUse = map[string]string{
	"control": "Buttons, text fields and code blocks",
	"inner":   "Inline code",
	"item":    "The rows of a menu",
	"menu":    "Menus",
	"surface": "Dialogs",
}

func themeReference() string {
	zyx := themes["zyx"]
	kib := func(n int) string { return strconv.Itoa(n>>10) + " KiB" }
	fonts := make([]string, 0, len(themeFonts))
	for name := range themeFonts {
		fonts = append(fonts, "`"+name+"`")
	}
	sort.Strings(fonts)
	oneOf := strings.Join(fonts, ", ")
	var b strings.Builder
	row := func(key, kind, def, limits string) {
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", key, kind, def, limits)
	}
	b.WriteString("### Names and layout\n\n| Key | Type | Default | Limits and effect |\n| --- | --- | --- | --- |\n")
	row("name", "String", "None", "At most 40 characters, on one line. Your lab, before Carrel at the top left. On a phone in the `shell` layout, the logo stands in for it")
	row("home", "String", "None", "An https address. `name` links to it, so it needs `name`")
	row("owner", "String", "`name`", "At most 40 characters, on one line. The tip on the year at the bottom right, in the `shell` layout")
	row("logo", "String", "The zyx mark, or none when `name` is set", "An SVG, PNG, JPEG or WebP image of at most "+kib(themeLogoLimit)+": a file beside the theme file, an absolute path, or a base64 data URI. Not a web address. It shows 20px high")
	row("font", "String", "`"+zyx.Font+"`", "One of "+oneOf)
	row("font_mono", "String", "`"+zyx.FontMono+"`", "One of the same 4. Code and commands use it")
	row("layout", "String", "`"+zyx.Layout+"`", "`plain` or `shell`. See [The 2 layouts](#the-2-layouts)")
	fmt.Fprintf(&b, "\nThe whole file is at most %s.\n", kib(themeFileLimit))
	fmt.Fprintf(&b, "\n### Corner radii\n\nEach value is a length from 0 to %dpx, in `px` or `rem`.\n\n| Key | Type | Default | Used for |\n| --- | --- | --- | --- |\n", themeRadiusLimit)
	for _, key := range themeRadii {
		row("radius."+key, "Length", "`"+zyx.Radius[key]+"`", themeRadiusUse[key])
	}
	b.WriteString("\n### Colors\n\nThe same keys go under `colors.light` and under `colors.dark`. Write a color as hex (`#1a2b3c`, or `#1a2b3c80` with opacity) or as `oklch(0.5 0.1 250)`, with `/ 50%` before the bracket for opacity. The limits of `oklch` are 1 for lightness, 0.5 for chroma and 360 for hue.\n\n| Key | Type | Default in `colors.light` | Used for |\n| --- | --- | --- | --- |\n")
	for _, key := range themeColors {
		row(key, "Color", "`"+zyx.Colors.Light[key]+"`", themeColorUse[key])
	}
	fmt.Fprintf(&b, "\n`colors.dark` has no defaults. Without it the pages stay light in dark mode. With it, set all %d colors.\n", len(themeColors))
	return b.String()
}

func themeFontTable() string {
	names := make([]string, 0, len(themeFonts))
	for name := range themeFonts {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("| Value | Font stack |\n| --- | --- |\n")
	for _, name := range names {
		fmt.Fprintf(&b, "| `%s` | `%s` |\n", name, themeFonts[name].stack)
	}
	return b.String()
}

// themeSource is a built-in theme's file, as this release carries it.
func themeSource(name string) string {
	content, err := themeFiles.ReadFile("web/themes/" + name + ".json")
	must(err)
	return "```json\n" + strings.TrimSpace(string(content)) + "\n```"
}

// ---- Tools ----

// toolSets are the contract's toolsets in reading order, with the page each
// one has under reference/.
var toolSets = []string{"core", "machines", "network", "apps", "services", "admin"}

func toolsNamed(set string) []D {
	out := []D{}
	for _, t := range dicts(Contract["tools"]) {
		if contains(obj(Contract["toolsets"])[set], str(t["name"])) {
			out = append(out, t)
		}
	}
	return out
}

// firstSentence is a description's first sentence. A period inside a name,
// such as service.version, does not end one.
func firstSentence(s string) string {
	if at := strings.Index(s, ". "); at > 0 {
		return s[:at]
	}
	return strings.TrimSuffix(s, ".")
}

func toolIndex() string {
	var b strings.Builder
	for _, set := range toolSets {
		fmt.Fprintf(&b, "## %s\n\n| Tool | What it does |\n| --- | --- |\n", capitalized(set))
		for _, t := range toolsNamed(set) {
			name := str(t["name"])
			fmt.Fprintf(&b, "| [`%s`](tools-%s.md#%s) | %s |\n", name, set, strings.ReplaceAll(name, "_", "-"), docText(firstSentence(str(t["description"]))))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// toolNotes says what kind of call a tool is, from its annotations and lists.
func toolNotes(t D) string {
	name, notes := str(t["name"]), []string{}
	hints := obj(t["annotations"])
	switch {
	case name == "whoami":
		notes = append(notes, "Registers you the first time, and changes nothing after that")
	case boolean(hints["readOnlyHint"]):
		notes = append(notes, "Changes nothing")
	case boolean(hints["destructiveHint"]):
		notes = append(notes, "Can remove data")
	default:
		notes = append(notes, "Makes a change")
	}
	if named("async_tools", name) {
		notes = append(notes, "runs as an operation")
	}
	if named("admin_tools", name) {
		notes = append(notes, "admins only")
	}
	return strings.Join(notes, ", ") + "."
}

func toolReference(set string) string {
	var b strings.Builder
	for _, t := range toolsNamed(set) {
		fmt.Fprintf(&b, "## `%s`\n\n%s\n\n%s\n\n", str(t["name"]), toolNotes(t), docText(str(t["description"])))
		schema := obj(t["inputSchema"])
		properties := obj(schema["properties"])
		if len(properties) == 0 {
			b.WriteString("It takes no arguments.\n\n")
			continue
		}
		names := make([]string, 0, len(properties))
		for name := range properties {
			names = append(names, name)
		}
		// Required arguments first, then by name.
		sort.Slice(names, func(i, j int) bool {
			a, b := contains(schema["required"], names[i]), contains(schema["required"], names[j])
			if a != b {
				return a
			}
			return names[i] < names[j]
		})
		b.WriteString("| Argument | Type | Default | Limits and meaning |\n| --- | --- | --- | --- |\n")
		for _, name := range names {
			p := obj(properties[name])
			def := ""
			if v, ok := p["default"]; ok {
				def = docCode(string(encoded(v)))
			} else if contains(schema["required"], name) {
				def = "Required"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", name, schemaType(p), def, strings.Join(slices.DeleteFunc([]string{schemaLimits(p), docText(str(p["description"]))}, func(v string) bool { return v == "" }), ". "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func schemaType(p D) string {
	kinds := []string{}
	switch v := p["type"].(type) {
	case string:
		kinds = append(kinds, v)
	case []any:
		for _, k := range v {
			kinds = append(kinds, str(k))
		}
	}
	if items := obj(p["items"]); len(items) > 0 && str(items["type"]) != "" {
		return "List of " + str(items["type"]) + "s"
	}
	if len(kinds) == 0 {
		return "Any"
	}
	return capitalized(strings.Join(kinds, " or "))
}

// schemaLimits is what the schema says of a value besides its type.
func schemaLimits(p D) string {
	parts := []string{}
	if values, ok := p["enum"].([]any); ok {
		names := []string{}
		for _, v := range values {
			names = append(names, docCode(strings.Trim(string(encoded(v)), `"`)))
		}
		parts = append(parts, "One of "+strings.Join(names, ", "))
	}
	span := func(low, high, unit string) {
		a, hasLow := p[low]
		z, hasHigh := p[high]
		switch {
		case hasLow && hasHigh:
			parts = append(parts, string(encoded(a))+" to "+string(encoded(z))+unit)
		case hasHigh:
			parts = append(parts, "At most "+string(encoded(z))+unit)
		case hasLow:
			parts = append(parts, "At least "+string(encoded(a))+unit)
		}
	}
	span("minimum", "maximum", "")
	span("minLength", "maxLength", " characters")
	span("minItems", "maxItems", " items")
	if pattern := str(p["pattern"]); pattern != "" {
		parts = append(parts, "Matches "+docCode(pattern))
	}
	return strings.Join(parts, ". ")
}

// ---- HTTP routes, images and sizes ----

// routeAudiences are openapi.json's x-carrel-audience values a reader can
// use, in reading order.
var routeAudiences = []struct{ name, title string }{
	{"public", "Open to anyone"},
	{"member", "With a sign-in or an access token"},
	{"ci", "From a CI job"},
}

func routeReference() string {
	var doc struct {
		Paths map[string]map[string]D `json:"paths"`
	}
	must(json.Unmarshal(openAPI, &doc))
	paths := make([]string, 0, len(doc.Paths))
	for path := range doc.Paths {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, audience := range routeAudiences {
		fmt.Fprintf(&b, "## %s\n\n| Request | What it answers |\n| --- | --- |\n", audience.title)
		for _, path := range paths {
			for _, method := range []string{"get", "post", "put", "patch", "delete"} {
				if op := doc.Paths[path][method]; op != nil && str(op["x-carrel-audience"]) == audience.name {
					fmt.Fprintf(&b, "| `%s %s` | %s |\n", strings.ToUpper(method), path, docText(str(op["summary"])))
				}
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func imageTable() string {
	kinds := map[string]string{"vm": "VM", "ct": "Container"}
	var b strings.Builder
	b.WriteString("| Image | Kind | Software | Default size | Default swap | Updates until |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, i := range dicts(Contract["images"]) {
		note := ""
		if boolean(i["default"]) {
			note = " (default)"
		}
		fmt.Fprintf(&b, "| `%s`%s | %s | %s | `%s` | %v MiB | %s |\n", str(i["name"]), note, kinds[str(i["kind"])], str(i["environment"]), str(i["default_size"]), i["default_swap_mb"], str(i["support_until"]))
	}
	return b.String()
}

func sizeTable() string {
	sizes := obj(Contract["sizes"])
	names := make([]string, 0, len(sizes))
	for name := range sizes {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		return integer(obj(sizes[names[i]])["cpu"]) < integer(obj(sizes[names[j]])["cpu"])
	})
	var b strings.Builder
	b.WriteString("| Size | vCPU | Memory | Disk |\n| --- | --- | --- | --- |\n")
	for _, name := range names {
		s := obj(sizes[name])
		fmt.Fprintf(&b, "| `%s` | %d | %d GiB | %d GiB |\n", name, integer(s["cpu"]), integer(s["memory_mb"])/1024, integer(s["disk_gb"]))
	}
	return b.String()
}
