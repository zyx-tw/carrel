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
	small, large := seedMachine(p, "small", 10100), seedMachine(p, "large", 10101)
	small["node"], large["node"], large["memory_mb"] = "carrel02", "carrel02", 4096
	p.Store.Put("machines", 10100, 1, small)
	p.Store.Put("machines", 10101, 1, large)
	one := call(D{"node": "carrel02"})
	if one["name"] != "carrel02" || one["capacity"] != nil || one["remaining"] == nil || one["nodes"] != nil {
		t.Fatalf("one node: %s", encoded(one))
	}
	if guests := dicts(one["guests"]); len(guests) != 2 || guests[0]["name"] != "large" || num(guests[0]["memory_mb"]) != 4096 || guests[0]["tenant"] == nil {
		t.Fatalf("its machines, the largest first: %s", encoded(one))
	}
	if guests := dicts(call(D{"node": "carrel03"})["guests"]); len(guests) != 0 {
		t.Fatalf("another node's machines: %v", guests)
	}
	if full := call(D{"node": "carrel02", "detail": "full"}); full["inventory"] == nil || full["capacity"] == nil {
		t.Fatalf("one node, full: %s", encoded(full))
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

// Every default result goes to a model (#1751): the lists stay rows, and what
// they leave out is in detail=full.
func TestDefaultResultsAreShort(t *testing.T) {
	p, _ := fixture(t)
	readyMachine(p, "web", 10100)
	for i := range 60 {
		id := fmt.Sprintf("done-%02d", i)
		p.Store.Put("operations", id, 1, D{"id": id, "tenant_n": 1, "tool": "machine_power", "args": D{"machine": "web"}, "state": "succeeded", "created_at": 100.0 + float64(i), "updated_at": 100.0 + float64(i), "result": D{"machine": p.Store.Get("machines", "10100")}})
	}
	p.Store.Put("operations", "bad", 1, D{"id": "bad", "tenant_n": 1, "tool": "machine_create", "args": D{"name": "db"}, "state": "cleanup_failed", "created_at": 1.0, "updated_at": 2.0, "error": D{"code": "backend_unavailable", "message": "x"}})
	app := NewApp(p, nil)
	call := func(tool string, a D) D {
		t.Helper()
		r := app.Call(context.Background(), tool, a, person("alice", true))
		assertOK(t, r)
		return r
	}
	ops := call("operation_list", D{})
	rows := dicts(ops["operations"])
	if len(rows) != 1+finishedOperationsShown || ops["more"] == nil || rows[0]["target"] != "db" || obj(rows[0]["error"])["code"] != "backend_unavailable" || rows[0]["next_action"] != "operation_retry" || rows[1]["result"] != nil || rows[1]["target"] != "web" {
		t.Errorf("operation_list: %s", encoded(ops))
	}
	for _, tool := range []string{"whoami", "quota_get", "tenant_list", "usage_get", "audit_list", "operation_list"} {
		short, full := encoded(call(tool, D{})), encoded(call(tool, D{"detail": "full"}))
		if len(short) >= len(full) || len(short) > 5000 {
			t.Errorf("%s: %d characters, %d with detail=full", tool, len(short), len(full))
		}
	}
	// A machine in order shows how to reach it and no check.
	m := dicts(call("machine_get", D{"machine": "web"})["machines"])[0]
	for _, k := range []string{"access", "lab_ca", "netbox", "network_verification", "runtime", "ssh_jump", "ssh_short_requires"} {
		if m[k] != nil {
			t.Errorf("machine_get shows %s: %s", k, encoded(m))
		}
	}
	full := dicts(call("machine_get", D{"machine": "web", "detail": "full"})["machines"])[0]
	if full["access"] == nil || full["runtime"] == nil {
		t.Errorf("detail=full: %s", encoded(full))
	}
}

// What needs attention is never left out of a short result.
func TestShortResultsKeepWhatNeedsAttention(t *testing.T) {
	m := machineSummary(D{"name": "web", "access": D{"inbound": "restricted", "allowed_connections": []any{}}, "network_verification": "pending_guest_start", "lab_ca": D{"applied": "pending", "grants": []any{}}, "netbox": D{"last_error": "refused"}, "resize": D{"next_action": "verify", "owner_action": "long"}, "readiness": D{"freshness": "stale", "failed_step": "packages", "ssh_status": "unavailable"}})
	if obj(m["access"])["inbound"] != "restricted" || m["network_verification"] == nil || m["lab_ca"] == nil || m["netbox"] == nil || obj(m["resize"])["next_action"] != "verify" || obj(m["readiness"])["failed_step"] != "packages" || obj(m["readiness"])["freshness"] != "stale" || obj(m["readiness"])["ssh_status"] != "unavailable" {
		t.Errorf("machine: %s", encoded(m))
	}
	if u := changedMachine("machine_update", D{"resize": D{"owner_action": "growpart"}}); obj(u["resize"])["owner_action"] != "growpart" {
		t.Errorf("machine_update: %s", encoded(u))
	}
	c := capacitySummary(D{"policy": D{"storage_watermark": "blocked", "storage_admission_blocked": true, "cpu_overcommit": 4.0}})
	if c["storage_watermark"] != "blocked" || c["storage_admission_blocked"] != true || c["policy"] != nil {
		t.Errorf("capacity: %s", encoded(c))
	}
	q := quotaSummary(D{"quota": D{"used": D{"vcpu": 3}, "limit": D{"vcpu": 8}, "remaining": D{"vcpu": 5}}, "sites": D{
		"a": D{"used": D{"vcpu": 3}, "limit": D{"vcpu": 8}, "remaining": D{"vcpu": 5}},
		"b": D{"used": D{"vcpu": 1}, "limit": D{"vcpu": 8}, "remaining": D{"vcpu": 7}}}})
	if got := string(encoded(D{"sites": q["sites"], "same": q["sites_same_as_quota"]})); got != `{"same":["a"],"sites":{"b":{"remaining":{"vcpu":7},"used":{"vcpu":1}}}}` {
		t.Errorf("sites: %s", got)
	}
	metrics := metricsSummary([]D{{"time": 60.0, "cpu": 0.1, "maxmem": 1024.0}, {"time": 120.0, "cpu": 0.3, "maxmem": 1024.0}})
	if got := string(encoded(metrics)); got != `{"cpu":{"avg":0.2,"last":0.3,"max":0.3},"from":60,"maxmem":1024,"samples":2,"to":120}` {
		t.Errorf("metrics: %s", got)
	}
	s := serviceSummary(D{"current": "v1", "memory_mb": 512, "versions": []any{D{"version": "v5"}, D{"version": "v4", "state": "failed", "error": "pull", "run_url": "u"}, D{"version": "v3", "memory_mb": 1024}, D{"version": "v2"}, D{"version": "v1"}}})
	if vs := dicts(s["versions"]); len(vs) != 4 || vs[3]["version"] != "v1" || vs[1]["run_url"] != "u" || vs[2]["memory_mb"] == nil {
		t.Errorf("service: %s", encoded(s))
	}
}
