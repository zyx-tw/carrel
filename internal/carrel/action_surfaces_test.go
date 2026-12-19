package carrel

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
)

func surfaces(t *testing.T) map[string]ActionSurfaces {
	t.Helper()
	out := map[string]ActionSurfaces{}
	for _, r := range SurfacesOf(&pluginpb.DescribeResponse{Name: "snapshot", Operations: []*pluginpb.OperationType{
		{Name: "list", ParamsSchema: `{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`, Member: true, ReadOnly: true, ObjectEffect: "list"}}},
		&pluginpb.DescribeResponse{Name: "gone", Operations: []*pluginpb.OperationType{{Name: "list", ParamsSchema: `{"type":"object"}`, ObjectEffect: "list"}}},
		&pluginpb.DescribeResponse{Name: frozenPlugin, Operations: []*pluginpb.OperationType{{Name: "freeze", ParamsSchema: `{"type":"object"}`}}}) {
		out[r.Name] = r
	}
	return out
}

func TestEveryRegisteredActionHasItsSurfaces(t *testing.T) {
	rows := surfaces(t)
	for name := range coreTools {
		if rows[name].Toolset == "" {
			t.Errorf("%s has no row or no toolset", name)
		}
	}
	if len(rows) != len(coreTools)+2 {
		t.Errorf("%d rows for %d core tools and 2 plugin operations", len(rows), len(coreTools))
	}
	if r := rows["gone_list"]; r.Web.State != "full" || !r.Admin {
		t.Errorf("a plugin's operation is on the plugin's page: %+v", r)
	}
	if rows["snapshot_list"].Web.State != "full" {
		t.Errorf("snapshot_list: %+v", rows["snapshot_list"].Web)
	}
}

func TestThePagesAreReadAsTheyCall(t *testing.T) {
	rows := surfaces(t)
	for name, want := range map[string]Surface{
		"machine_rename": {State: "full"},
		"machine_list":   {State: "full"},
		"tenant_suspend": {State: "full"}, // named in a conditional
		"node_undrain":   {State: "full"},
		"network_create": {State: "full"}, // a form made from its schema
		"zone_create":    {State: "full"},
		"machine_power":  {State: "full"}, // every choice is somewhere on the page
		"audit_list":     {State: "full"}, // a member's own, on Activity
		"skill_get":      {State: "exempt"},
	} {
		got := rows[name].Web
		if got.State != want.State || got.AdminPage != want.AdminPage || !slices.Equal(got.Arguments, want.Arguments) || !slices.Equal(got.Choices, want.Choices) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	if a := rows["quota_update"].Web.Arguments; slices.Contains(a, "amount") || slices.Contains(a, "dry_run") {
		t.Errorf("quota_update leaves out %v", a)
	}
}

// A tool a script names outside a readable call would be counted as missing.
func TestNoPageCallIsUnread(t *testing.T) {
	page := readPages()
	for name := range page.literals {
		if (coreTools[name] || strings.HasPrefix(name, "snapshot_")) && len(page.calls[name]) == 0 {
			t.Errorf("a page names %s, but its call is not readable", name)
		}
	}

	for name, calls := range page.calls {
		if !coreTools[name] && !strings.HasPrefix(name, "snapshot_") {
			t.Errorf("a page calls %s, which is no action (%d places)", name, len(calls))
		}
	}
	body, _ := webAssets.ReadFile("web/app.js")
	if strings.Count(string(body), adminPageMark) != 1 {
		t.Errorf("app.js must have one %q line", adminPageMark)
	}
}

func TestServerPagesExist(t *testing.T) {
	for name, route := range serverPages {
		if _, path, _ := strings.Cut(route, " "); !coreTools[name] || !strings.Contains(string(openAPI), `"`+path+`"`) {
			t.Errorf("%s is shown by %s: one of them is gone", name, route)
		}
	}
}

// The sidebar's table names arguments and lists that a tool must have.
func TestTheSidebarNamesWhatToolsHave(t *testing.T) {
	src, err := webAssets.ReadFile("web/console.js")
	must(err)
	tools := map[string]D{}
	for _, d := range dicts(Contract["tools"]) {
		tools[str(d["name"])] = d
	}
	has := func(tool, arg string) bool { return obj(obj(tools[tool]["inputSchema"])["properties"])[arg] != nil }
	for _, m := range regexp.MustCompile(`action\("([a-z0-9_]+)", "[^"]+"(?:, \{ show: \[([^\]]*)\])?`).FindAllStringSubmatch(string(src), -1) {
		if tools[m[1]] == nil {
			t.Errorf("no tool %s", m[1])
		}
		for _, arg := range jsLiteral.FindAllStringSubmatch(m[2], -1) {
			if !has(m[1], arg[1]) {
				t.Errorf("%s has no argument %s", m[1], arg[1])
			}
		}
	}
	pages := regexp.MustCompile(`(?s)list: action\("([a-z0-9_]+)"\),(?: args: \{[^}]*\},)? arg: "([a-z_]+)", field: "([a-z_]+)",(?: issuer: true,)?\s+row: \((\w)\) => (.*?)\],\n.*?actions: \[(.*?)\] \},\n`).FindAllStringSubmatch(string(src), -1)
	if len(pages) < 24 {
		t.Fatalf("read %d pages", len(pages))
	}
	// An action outside these is named and shown nowhere.
	for _, line := range strings.Split(string(src), "\n") {
		for _, at := range jsAction.FindAllStringIndex(line, -1) {
			if before := line[:at[0]]; !strings.Contains(before, "list: ") && !strings.Contains(before, "head: [") && !strings.Contains(before, "actions: [") {
				t.Errorf("not in a page's list, head or actions: %s", strings.TrimSpace(line))
			}
		}
	}
	// What a list gives only to some of its things, so it is not a column.
	sometimes := map[string][]any{"port_list": {"vip"}, "domain_list": {"vip", "service"},
		"account_list": {"name", "root", "invite_expires_at"}, "group_list": {"builtin"}, "error_list": {"route"},
		// An app that sleeps when idle has a state and no machine.
		"app_list": {"runs_on", "state"},
		// Asked with detail=full, and a rejection's reason.
		"request_list": {"tenant_slug", "node", "key_sha256", "rejection_reason"}}
	for _, p := range pages {
		columns := append(arr(obj(tools[p[1]]["output"])["columns"]), sometimes[p[1]]...)
		read := []string{p[3]}
		for _, m := range regexp.MustCompile(`\b`+p[4]+`\.([a-z_0-9]+)`).FindAllStringSubmatch(p[5], -1) {
			read = append(read, m[1])
		}
		for _, name := range read {
			if !contains(columns, name) {
				t.Errorf("a row reads %s, which %s does not give", name, p[1])
			}
		}
		for _, a := range jsAction.FindAllStringSubmatch(p[0], -1) {
			if named("admin_tools", p[1]) && !named("admin_tools", a[1]) {
				t.Errorf("%s is on a page only an admin has", a[1])
			}
		}
		if str(obj(tools[p[1]]["output"])["list"]) == "" {
			t.Errorf("%s declares no list", p[1])
		}
		for _, a := range jsAction.FindAllStringSubmatch(p[6], -1) {
			if !has(a[1], p[2]) {
				t.Errorf("%s cannot be told its %s", a[1], p[2])
			}
		}
	}
}
