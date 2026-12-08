package carrel

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
)

// The main site (#1479) is a control plane with no nodes: the config needs
// no_machines and no_gateway, and nodes stays empty.
func TestNoMachinesConfig(t *testing.T) {
	base := func() Config {
		return Config{Origin: "https://carrel.zyx.tw", Domain: "zyx.tw", Database: "x.db",
			Issuer: "https://auth.carrel.zyx.tw/realms/carrel", OIDC: OIDCConfig{AdminGroups: []string{"carrel-admins"}, MemberGroups: []string{"carrel-members"}}}
	}
	ok := base()
	ok.NoMachines, ok.NoGateway = true, true
	if err := ok.Validate(); err != nil {
		t.Fatalf("no machines: %v", err)
	}
	if err := base().Validate(); err == nil {
		t.Fatal("no nodes without no_machines was accepted")
	}
	gateway := base()
	gateway.NoMachines = true
	if err := gateway.Validate(); err == nil {
		t.Fatal("no_machines without no_gateway was accepted")
	}
	nodes := ok
	nodes.Nodes = []NodeConfig{{Name: "carrel01", Target: "carrel-node"}}
	if err := nodes.Validate(); err == nil {
		t.Fatal("no_machines with nodes was accepted")
	}
	sites := base()
	sites.NoMachines = true
	sites.Sites = []SiteConfig{{Name: "main", Nodes: []NodeConfig{{Name: "a", Target: "b"}}}}
	if err := sites.Validate(); err == nil {
		t.Fatal("no_machines with sites was accepted")
	}
}

// noMachinesApp is the main site's control plane, with an admin signed in.
func noMachinesApp(t *testing.T) (*App, *fakeBackend) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	b := &fakeBackend{inventory: D{}}
	// NewPlatform sets the package-wide zone; later tests expect the default.
	zone := specialZone
	t.Cleanup(func() { specialZone = zone })
	p := NewPlatform(s, b, Config{Origin: "https://carrel.test", Domain: "test", Issuer: "https://issuer.test", OIDC: testOIDC,
		NoGateway: true, NoMachines: true}.WithDefaults())
	// No test reaches the internet: every name is unknown.
	p.orgProbe = orgProbe{lookup: func(context.Context, string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
	}}
	t.Cleanup(func() { p.Close(); s.DB.Close() })
	return NewApp(p, testVerifier{who: person("carol", true)}), b
}

// callTool calls a tool over /mcp and fails the test on any error.
func callTool(t *testing.T, app *App, name string) {
	t.Helper()
	headers := map[string]string{"Authorization": "Bearer test", "Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Host": "carrel.test"}
	w := requestApp(app, "POST", "/mcp", string(encoded(D{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": D{"name": name, "arguments": D{}}})), headers)
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", name, w.Code, w.Body)
	}
	var result D
	must(json.Unmarshal(w.Body.Bytes(), &result))
	if result["error"] != nil || boolean(obj(result["result"])["isError"]) {
		t.Fatalf("%s: %s", name, w.Body)
	}
}

// A person signs in for the first time and calls whoami: the new tenant's
// reconcile has no node to reach and must not fail.
func TestNoMachinesWhoami(t *testing.T) {
	app, b := noMachinesApp(t)
	callTool(t, app, "whoami")
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) > 0 {
		t.Fatalf("the backend was called with no nodes: %v", b.calls)
	}
}

// Capacity, the node list and the public status sum no nodes: empty, not a
// panic or a 503.
func TestNoMachinesCapacityAndStatus(t *testing.T) {
	app, _ := noMachinesApp(t)
	callTool(t, app, "capacity_get")
	callTool(t, app, "node_list")
	if w := requestApp(app, "GET", "/status", "", map[string]string{"Host": "carrel.test"}); w.Code != 200 {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
}

// The main site lists only the tools that need no node, on /mcp and on
// GET /v1/tools; a machine tool stays callable by name (#1527).
func TestNoMachinesListsSiteTools(t *testing.T) {
	app, _ := noMachinesApp(t)
	tools, _ := listedTools(t, app, "/mcp", map[string]string{"Host": "carrel.test"})
	names := map[string]bool{}
	for _, d := range tools {
		names[str(d["name"])] = true
		if !siteTools[str(d["name"])] {
			t.Errorf("tools/list shows %s", d["name"])
		}
	}
	for _, want := range []string{"whoami", "org_create", "account_list"} {
		if !names[want] {
			t.Errorf("tools/list misses %s", want)
		}
	}
	w := requestApp(app, "GET", "/v1/tools", "", map[string]string{"Authorization": "Bearer test", "Host": "carrel.test"})
	var list struct{ Tools []D }
	must(json.Unmarshal(w.Body.Bytes(), &list))
	if len(list.Tools) != len(tools) {
		t.Errorf("GET /v1/tools has %d tools, tools/list has %d", len(list.Tools), len(tools))
	}
	callTool(t, app, "capacity_get")
}
