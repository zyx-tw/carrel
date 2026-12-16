package carrel

import (
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/zyx-tw/carrel/internal/pluginpb"
)

// Every action against the 4 ways in: the pages, the API, MCP and the
// command line (#1754). The actions are the registry's own: the contract's
// tools and the operations the plugins describe. What the pages do is read
// from their script, so nobody keeps this table by hand.

// Surface says how much of an action one way in offers: "full", "partial",
// "missing" or "exempt", and for a partial one what is left out.
type Surface struct {
	State string `json:"state"`
	// Reason is why an exempt action is not offered.
	Reason string `json:"reason,omitempty"`
	// Arguments of the action the way in never sends.
	Arguments []string `json:"arguments,omitempty"`
	// Choices it never offers, as argument=value.
	Choices []string `json:"choices,omitempty"`
	// AdminPage: a member's action that only the admin page offers.
	AdminPage bool `json:"admin_page,omitempty"`
	// Listed: the overview shows the objects through plugin_object_list, not
	// through the action itself.
	Listed bool `json:"listed,omitempty"`
}

// ActionSurfaces is one action's row.
type ActionSurfaces struct {
	Name string `json:"name"`
	// Plugin is the plugin the action comes from, "" for the core.
	Plugin   string  `json:"plugin,omitempty"`
	Toolset  string  `json:"toolset"`
	Admin    bool    `json:"admin"`
	ReadOnly bool    `json:"read_only"`
	Web      Surface `json:"web"`
	API      Surface `json:"api"`
	MCP      Surface `json:"mcp"`
	CLI      Surface `json:"cli"`
}

// webExemptions are the actions the pages leave out for good, each with its
// reason. Any other action must be on every surface (cmd/carrel-actions).
var webExemptions = map[string]string{
	"skill_get":  "Instructions for an agent; people read the documentation.",
	"skill_list": "Instructions for an agent; people read the documentation.",
}

// serverPages are the reads a page shows without its script calling them: the
// server writes the answer into the page.
var serverPages = map[string]string{"status_get": "GET /status"}

// SurfacesOf is every registered action with what each way in offers of it,
// the core's first and then the given plugins' operations, each sorted by
// name.
func SurfacesOf(plugins ...*pluginpb.DescribeResponse) []ActionSurfaces {
	page := readPages()
	out := []ActionSurfaces{}
	add := func(row ActionSurfaces, schema D, lists bool) {
		// POST /v1/tools/{name} and tools/call both run App.Call on the one
		// registry, so neither can lack an action the other has.
		row.API, row.MCP = Surface{State: "full"}, Surface{State: "full"}
		row.Web = page.offers(row.Name, schema, row.Admin, row.ReadOnly)
		if serverPages[row.Name] != "" {
			row.Web = Surface{State: "full"}
		}
		if reason := webExemptions[row.Name]; reason != "" && row.Web.State != "full" {
			row.Web = Surface{State: "exempt", Reason: reason}
		}
		if row.Web.State == "missing" && lists {
			row.Web = Surface{State: "partial", Listed: true}
		}
		// `carrel tool` is an admin on the host. A member has no command.
		// carrelctl makes its commands from GET /v1/tools, so it has every tool
		// with every argument (cmd/carrelctl TestEveryArgumentIsAFlag).
		row.CLI = Surface{State: "full"}
		out = append(out, row)
	}
	toolset := map[string]string{}
	for name, tools := range obj(Contract["toolsets"]) {
		for _, t := range arr(tools) {
			toolset[str(t)] = name
		}
	}
	for _, d := range dicts(Contract["tools"]) {
		name := str(d["name"])
		admin := named("admin_tools", name)
		set := toolset[name]
		if admin {
			set = "admin"
		}
		add(ActionSurfaces{Name: name, Toolset: set, Admin: admin,
			ReadOnly: boolean(obj(d["annotations"])["readOnlyHint"])}, obj(d["inputSchema"]), false)
	}
	core := len(out)
	for _, p := range plugins {
		if p.Name == frozenPlugin { // machine_freeze and machine_thaw run it
			continue
		}
		for _, op := range p.Operations {
			var schema D
			must(json.Unmarshal([]byte(op.ParamsSchema), &schema))
			add(ActionSurfaces{Name: pluginToolName(p.Name, op.Name), Plugin: p.Name, Toolset: "plugins", Admin: !op.Member,
				ReadOnly: op.ReadOnly}, schema, op.ObjectEffect == "list")
		}
	}
	byName := func(rows []ActionSurfaces) {
		sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
	}
	byName(out[:core])
	byName(out[core:])
	return out
}

// ---- What the pages call ----

// pageCall is one place in a page's script that names a tool.
type pageCall struct {
	args  []string
	admin bool // on the admin page
	// form: the page makes the form from the action's own schema
	// (console.js), so it sends every argument and every choice.
	form bool
}

type pageCalls struct {
	calls    map[string][]pageCall
	literals map[string]bool
}

// indirectCalls are the tools a page calls through a helper that takes the
// tool's name or an argument's name as a value, with the arguments it sends.
// A test fails when a script names a tool whose arguments are unknown.
var indirectCalls = map[string][]string{
	"account_approve": {"username"},
	"account_reject":  {"username"},
	"account_revoke":  {"username"},
	"group_update":    {"group", "add", "remove"},
}

// adminPageMark starts the part of app.js that only the admin page runs.
const adminPageMark = "// ---- Admin:"

var (
	jsLiteral = regexp.MustCompile(`"([A-Za-z0-9_-]+)"`)
	jsCall    = regexp.MustCompile(`\bcall\(`)
	jsAction  = regexp.MustCompile(`\baction\("([a-z0-9_-]+)"`)
)

func readPages() pageCalls {
	out := pageCalls{calls: map[string][]pageCall{}, literals: map[string]bool{}}
	files, err := webAssets.ReadDir("web")
	must(err)
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".js") {
			continue
		}
		body, err := webAssets.ReadFile("web/" + f.Name())
		must(err)
		out.read(string(body))
	}
	return out
}

func (p pageCalls) read(src string) {
	for _, m := range jsLiteral.FindAllStringSubmatch(src, -1) {
		p.literals[m[1]] = true
	}
	admin := strings.Index(src, adminPageMark)
	for _, at := range jsCall.FindAllStringIndex(src, -1) {
		args := jsArguments(src[at[1]:])
		if len(args) == 0 {
			continue
		}
		sent := []string{}
		if len(args) > 1 {
			sent = jsKeys(args[1])
		}
		for _, m := range jsLiteral.FindAllStringSubmatch(args[0], -1) {
			p.calls[m[1]] = append(p.calls[m[1]], pageCall{args: sent, admin: admin >= 0 && at[0] > admin})
		}
	}
	for _, m := range jsAction.FindAllStringSubmatchIndex(src, -1) {
		name := src[m[2]:m[3]]
		p.calls[name] = append(p.calls[name], pageCall{form: true, admin: admin >= 0 && m[0] > admin})
	}
	for name, sent := range indirectCalls {
		if at := strings.Index(src, `"`+name+`"`); at >= 0 {
			p.calls[name] = append(p.calls[name], pageCall{args: sent, admin: admin >= 0 && at > admin})
		}
	}
}

// jsSplit cuts src at its top-level commas, up to the bracket that closes
// it. Brackets inside a string do not count.
func jsSplit(src string) []string {
	out, depth, start := []string{}, 0, 0
	var quote byte
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'' || c == '`':
			quote = c
		case c == '(' || c == '{' || c == '[':
			depth++
		case c == ')' || c == '}' || c == ']':
			if depth == 0 {
				return append(out, strings.TrimSpace(src[start:i]))
			}
			depth--
		case c == ',' && depth == 0:
			out = append(out, strings.TrimSpace(src[start:i]))
			start = i + 1
		}
	}
	return out
}

func jsArguments(src string) []string { return jsSplit(src) }

// jsKeys are the keys of an object literal, shorthand ones included.
func jsKeys(src string) []string {
	out := []string{}
	if !strings.HasPrefix(src, "{") {
		return out
	}
	for _, part := range jsSplit(src[1:]) {
		key, _, _ := strings.Cut(part, ":")
		if key = strings.TrimSpace(key); key != "" && !strings.HasPrefix(key, "[") && !strings.HasPrefix(key, ".") {
			out = append(out, key)
		}
	}
	return out
}

// offers compares what the pages send with the action's schema. A read is
// full when a page asks for it with what it requires; how much of the answer
// the page shows is not measured. A change is full when the pages can send
// every argument of its own and every choice of those.
func (p pageCalls) offers(name string, schema D, admin, readOnly bool) Surface {
	calls := p.calls[name]
	if len(calls) == 0 {
		return Surface{State: "missing"}
	}
	s := Surface{AdminPage: !admin}
	sent := map[string]bool{}
	for _, c := range calls {
		if c.form && (admin || !c.admin) {
			return Surface{State: "full"}
		}
		s.AdminPage = s.AdminPage && c.admin
		for _, a := range c.args {
			sent[a] = true
		}
	}
	required := arr(schema["required"])
	for arg, v := range obj(schema["properties"]) {
		must := contains(required, arg)
		if !must && (readOnly || slices.Contains(pluginEnvelope, arg)) {
			continue
		}
		if !sent[arg] {
			s.Arguments = append(s.Arguments, arg)
			continue
		}
		for _, choice := range arr(obj(v)["enum"]) {
			if !p.literals[str(choice)] {
				s.Choices = append(s.Choices, arg+"="+str(choice))
			}
		}
	}
	slices.Sort(s.Arguments)
	slices.Sort(s.Choices)
	s.State = "full"
	if len(s.Arguments)+len(s.Choices) > 0 || s.AdminPage {
		s.State = "partial"
	}
	return s
}
