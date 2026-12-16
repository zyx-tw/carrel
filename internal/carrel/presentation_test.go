package carrel

import (
	"context"
	"fmt"
	"testing"
)

// Every list row is sent to a model on each call: machine_list stays under
// 200 characters per machine, and the rest is in machine_get (#1744).
func TestMachineListRowsAreShort(t *testing.T) {
	p, _ := fixture(t)
	p.Config.SSHJump = true
	p.sshProbe = func(context.Context, D) bool { return true }
	for i := range 8 {
		vmid := 10100 + i
		readyMachine(p, fmt.Sprintf("winlab-agents%d", i), vmid)
		p.Store.Put("machines", vmid, 1, merge(p.Store.Get("machines", fmt.Sprint(vmid)), D{"cpu": 4, "memory_mb": 16384, "disk_gb": 100}))
	}
	p.execution(context.Background()).probeGuests()
	app := NewApp(p, nil)
	call := func(tool string, a D) D { return app.Call(context.Background(), tool, a, person("alice", false)) }
	r := call("machine_list", D{})
	assertOK(t, r)
	rows := dicts(r["machines"])
	if size := len(encoded(r)); len(rows) != 8 || size > 8*200 {
		t.Fatalf("%d machines in %d characters: %s", len(rows), size, encoded(r))
	}
	for _, k := range []string{"name", "kind", "state", "power_state", "ip", "cpu", "memory_mb", "disk_gb", "site", "ssh_short"} {
		if rows[0][k] == nil {
			t.Errorf("a row has no %s: %s", k, encoded(rows[0]))
		}
	}
	if full := dicts(call("machine_list", D{"detail": "full"})["machines"])[0]; full["access"] == nil || full["ssh_jump"] == nil {
		t.Fatalf("detail=full: %s", encoded(full))
	}
}

// node_list names each node and what it has left; the inventory comes for
// one node or with detail=full.
func TestNodeListSummary(t *testing.T) {
	p, _, _ := nodeFixture(t)
	app := NewApp(p, nil)
	call := func(a D) D { return app.Call(context.Background(), "node_list", a, person("admin", true)) }
	r := call(D{})
	assertOK(t, r)
	nodes := dicts(r["nodes"])
	if len(nodes) != 3 || r["inventory"] != nil || nodes[0]["inventory"] != nil || nodes[0]["drained"] != false || obj(nodes[0]["remaining"])["vcpu"] == nil {
		t.Fatalf("summary: %s", encoded(r))
	}
	one := call(D{"node": "carrel02"})
	if one["name"] != "carrel02" || one["inventory"] == nil || one["capacity"] == nil || one["nodes"] != nil {
		t.Fatalf("one node: %s", encoded(one))
	}
	if short := call(D{"node": "carrel02", "detail": "summary"}); short["name"] != "carrel02" || short["capacity"] != nil || short["remaining"] == nil {
		t.Fatalf("one node, summary: %s", encoded(short))
	}
	if full := call(D{"detail": "full"}); dicts(full["nodes"])[2]["inventory"] == nil {
		t.Fatalf("full: %s", encoded(full))
	}
	assertCode(t, call(D{"node": "nowhere"}), "not_found")
}

// The catalog names each plugin's tools once and explains only what a site
// lacks; detail=full keeps the tools of each feature and how to turn it on.
func TestCatalogSummary(t *testing.T) {
	p, b, _ := nodeFixture(t)
	withPlugin(t, p, b)
	app := NewApp(p, nil)
	call := func(a D) D { return app.Call(context.Background(), "catalog_get", a, person("alice", false)) }
	r := call(D{})
	assertOK(t, r)
	site, full := dicts(r["sites"])[0], dicts(call(D{"detail": "full"})["sites"])[0]
	plugins := obj(site["plugins"])
	listed := len(arr(obj(plugins["tools"])["backup"])) + len(arr(obj(plugins["admin_tools"])["backup"]))
	if want := len(dicts(obj(full["plugins"])["tools"])); want == 0 || listed != want {
		t.Fatalf("%d of %d plugin tools: %s", listed, want, encoded(site["plugins"]))
	}
	features := obj(site["features"])
	known := len(arr(features["available"])) + len(obj(features["unavailable"]))
	if known != len(obj(full["features"])) || known == 0 {
		t.Fatalf("features: %s", encoded(features))
	}
	if a, b := len(encoded(r)), len(encoded(call(D{"detail": "full"}))); a >= b {
		t.Fatalf("summary %d, full %d", a, b)
	}
}
