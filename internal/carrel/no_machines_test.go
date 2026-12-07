package carrel

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// The main site (#1479) is a control plane with no nodes: the config needs
// no_machines and no_gateway, and nodes stays empty.
func TestNoMachinesConfig(t *testing.T) {
	base := func() Config {
		return Config{Origin: "https://carrel.zyx.tw", Domain: "zyx.tw", Database: "x.db", SSHJump: true,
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

// A person signs in for the first time and calls whoami: the new tenant's
// reconcile has no node to reach and must not fail.
func TestNoMachinesWhoami(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	b := &fakeBackend{inventory: D{}}
	// NewPlatform sets the package-wide zone; later tests expect the default.
	zone := specialZone
	t.Cleanup(func() { specialZone = zone })
	p := NewPlatform(s, b, Config{Origin: "https://carrel.test", Domain: "test", Issuer: "https://issuer.test", OIDC: testOIDC,
		SSHJump: true, NoGateway: true, NoMachines: true}.WithDefaults())
	t.Cleanup(func() { p.Close(); s.DB.Close() })
	app := NewApp(p, testVerifier{who: person("carol", true)})
	headers := map[string]string{"Authorization": "Bearer test", "Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
	w := requestApp(app, "POST", "/mcp", string(encoded(D{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": D{"name": "whoami", "arguments": D{}}})), headers)
	if w.Code != 200 {
		t.Fatalf("whoami: %d %s", w.Code, w.Body)
	}
	var result D
	must(json.Unmarshal(w.Body.Bytes(), &result))
	if result["error"] != nil || boolean(obj(result["result"])["isError"]) {
		t.Fatalf("whoami: %s", w.Body)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) > 0 {
		t.Fatalf("the backend was called with no nodes: %v", b.calls)
	}
}
