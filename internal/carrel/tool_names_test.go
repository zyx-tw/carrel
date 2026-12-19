package carrel

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// A tool is <noun>_<verb> with a verb of the vocabulary, and the vocabulary
// lists no verb that no tool uses.
func TestEveryToolNameUsesTheVocabulary(t *testing.T) {
	used := map[string]bool{}
	for name := range coreTools {
		if name == "whoami" {
			continue
		}
		i := strings.LastIndex(name, "_")
		if i < 1 || !slices.Contains(toolVerbs, name[i+1:]) {
			t.Errorf("%s does not end with a verb of toolVerbs (tool_names.go): name it <noun>_<verb>", name)
			continue
		}
		used[name[i+1:]] = true
	}
	for _, verb := range toolVerbs {
		if !used[verb] {
			t.Errorf("no tool ends with %s: drop it from toolVerbs", verb)
		}
	}
	for old, now := range renamedTools {
		if coreTools[old] {
			t.Errorf("%s is a tool again, and renamedTools still sends it to %s", old, now)
		}
	}
}

// An argument that selects a thing is named after the thing. name gives a
// new name, so only the tools that take one have it; id and set say nothing.
func TestSelectorArgumentsAreNamedAfterTheThing(t *testing.T) {
	naming := []string{"create", "import", "request", "rename"}
	for _, tool := range dicts(Contract["tools"]) {
		name := str(tool["name"])
		verb := name[strings.LastIndex(name, "_")+1:]
		for arg := range obj(obj(tool["inputSchema"])["properties"]) {
			switch {
			case arg == "id" || arg == "set":
				t.Errorf("%s takes %s: name the argument after the thing, such as port_id or env", name, arg)
			case arg == "name" && !slices.Contains(naming, verb):
				t.Errorf("%s takes name: only a tool that gives a new name does; name the argument after the thing", name)
			}
		}
	}
}

// The names from before the vocabulary are gone from everything a reader or
// an agent learns from: code, descriptions, documents and skills. History
// keeps them: the changelog, past evaluations and the schema migrations.
func TestNoRenamedToolNameIsLeft(t *testing.T) {
	history := []string{
		"CHANGELOG.md", "docs/evaluations/", "skills/rescue/evals/results/",
		"internal/carrel/tool_names.go", "internal/carrel/store_schema.go", "internal/carrel/store_schema_names.go", "internal/carrel/store_schema_test.go",
	}
	old := make([]string, 0, len(renamedTools))
	for name := range renamedTools {
		old = append(old, name)
	}
	// Longest first, so a name is not read as a shorter one it starts with.
	sort.Slice(old, func(i, j int) bool { return len(old[i]) > len(old[j]) })
	find := regexp.MustCompile(`(^|[^A-Za-z0-9_])(` + strings.Join(old, "|") + `)($|[^A-Za-z0-9_])`)
	dated := regexp.MustCompile(`^\| 20\d\d-\d\d-\d\d \|`)
	root := filepath.Join("..", "..")
	must(filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		must(err)
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != root || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		for _, h := range history {
			if rel == h || strings.HasSuffix(h, "/") && strings.HasPrefix(rel, h) {
				return nil
			}
		}
		if !slices.Contains([]string{".go", ".md", ".json", ".py", ".sh", ".yml", ".yaml", ".txt", ".proto", ".html"}, filepath.Ext(rel)) {
			return nil
		}
		body, err := os.ReadFile(path)
		must(err)
		for i, line := range strings.Split(string(body), "\n") {
			// PLAN's decision log is dated history.
			if rel == "PLAN.md" && dated.MatchString(line) {
				continue
			}
			for _, m := range find.FindAllStringSubmatchIndex(line, -1) {
				name := line[m[4]:m[5]]
				// A file name, such as app_logs.go, is not the tool.
				if strings.HasPrefix(line[m[5]:], ".go") {
					continue
				}
				t.Errorf("%s:%d names %s, which was renamed: use %s", rel, i+1, name, renamedTools[name])
			}
		}
		return nil
	}))
}

// A call with a name from before the vocabulary is refused, and the refusal
// says what the tool is called now. Nothing runs under the old name.
func TestARenamedToolNameIsRefusedWithTheNewName(t *testing.T) {
	p, _ := fixture(t)
	a := NewApp(p, nil)
	for old, now := range renamedTools {
		r := a.Call(context.Background(), old, D{}, person("alice", false))
		failure := obj(r["error"])
		if r["ok"] != false || failure["code"] != "invalid" || failure["renamed_to"] != now || !strings.Contains(str(failure["message"]), now) {
			t.Fatalf("%s: %s", old, encoded(r))
		}
	}
	if r := a.Call(context.Background(), "no_such_tool", D{}, person("alice", false)); obj(r["error"])["renamed_to"] != nil {
		t.Fatalf("an unknown name: %s", encoded(r))
	}
	if n := len(p.Store.Rows("SELECT id FROM audit")); n != 0 {
		t.Fatalf("a refused name wrote %d audit rows", n)
	}
	// The same over MCP, where a name no tool has would otherwise get the
	// SDK's own unknown-tool answer, and on the read-only endpoint.
	for _, sel := range []selection{{}, {readOnly: true}, {sets: []string{"core"}}} {
		cs := skillSession(t, p, sel)
		for old, now := range renamedTools {
			if out, bad := callText(t, cs, old, nil); !bad || !strings.Contains(out, `"renamed_to":"`+now+`"`) {
				t.Fatalf("%s over MCP %+v: %s", old, sel, out)
			}
		}
	}
}

// An admin who asks for the admin toolset alone still finds the list of
// every tenant's requests, as the admin tool it replaced was found there.
func TestTheAdminToolsetListsRequestList(t *testing.T) {
	if !contains(obj(Contract["toolsets"])["admin"], "request_list") || !contains(obj(Contract["toolsets"])["core"], "request_list") {
		t.Fatal("request_list must be in the core and the admin toolsets")
	}
	definition := find(dicts(Contract["tools"]), func(d D) bool { return d["name"] == "request_list" })
	admin, core := selection{sets: []string{"admin"}}, selection{sets: []string{"core"}}
	if !admin.lists(definition, true) || !core.lists(definition, false) {
		t.Fatal("an admin with the admin toolset, and a member with core, find request_list")
	}
	// A member who names the admin toolset gets nothing from it, as before.
	if admin.lists(definition, false) {
		t.Fatal("the admin toolset listed a tool for a member")
	}
}

// request_list with all is the admin's list of every tenant's requests: the
// check that used to come from the admin tool table is in the handler now.
func TestRequestListAllIsForAdmins(t *testing.T) {
	p, _ := fixture(t)
	a := NewApp(p, nil)
	ctx := context.Background()
	alice, bob, root := person("alice", false), person("bob", false), person("root", true)
	assertOK(t, a.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 20, "reason": "more builds"}, alice))
	assertOK(t, a.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "a cluster"}, bob))
	count := func(r D) int {
		t.Helper()
		assertOK(t, r)
		return len(dicts(r["requests"]))
	}
	if n := count(a.Call(ctx, "request_list", D{}, alice)); n != 1 {
		t.Fatalf("alice sees %d requests", n)
	}
	if n := count(a.Call(ctx, "request_list", D{"all": false}, alice)); n != 1 {
		t.Fatalf("alice with all false sees %d requests", n)
	}
	assertCode(t, a.Call(ctx, "request_list", D{"all": true}, alice), "forbidden")
	if n := count(a.Call(ctx, "request_list", D{"all": true}, root)); n != 2 {
		t.Fatalf("an admin with all sees %d requests", n)
	}
	// An admin's own list is their tenant's, as a member's is.
	if n := count(a.Call(ctx, "request_list", D{}, root)); n != 0 {
		t.Fatalf("an admin without all sees %d requests", n)
	}
	assertCode(t, a.Call(ctx, "request_list", D{"all": true, "tenant": "alice"}, root), "invalid")
	// The same refusal on the read-only endpoint, where no one is registered.
	readOnly := context.WithValue(ctx, selectionKey{}, selection{readOnly: true})
	assertCode(t, a.Call(readOnly, "request_list", D{"all": true}, person("carol", false)), "forbidden")
	if n := count(a.Call(readOnly, "request_list", D{"all": true}, person("dave", true))); n != 2 {
		t.Fatalf("an unregistered admin with all sees %d requests", n)
	}
}
