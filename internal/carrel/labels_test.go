package carrel

import (
	"context"
	"testing"
)

// A caller marks its machines with labels, finds them with machine_list and
// changes them with machine_labels_update (#1476).
func TestMachineLabels(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	ctx := context.Background()
	who := person("alice", false)
	assertOK(t, app.Call(ctx, "whoami", D{}, who))
	n := integer(p.Store.Tenant("user:alice")["n"])
	p.Store.Put("machines", "10100", n, D{"vmid": 10100, "tenant_n": n, "name": "web", "ip": "10.200.1.10", "kind": "vm", "state": "ready", "labels": D{"hive.project": "dpu"}})
	p.Store.Put("machines", "10101", n, D{"vmid": 10101, "tenant_n": n, "name": "db", "ip": "10.200.1.11", "kind": "vm", "state": "ready"})

	names := func(r D) []string {
		out := []string{}
		for _, m := range dicts(r["machines"]) {
			out = append(out, str(m["name"]))
		}
		return out
	}
	r := app.Call(ctx, "machine_list", D{"labels": D{"hive.project": "dpu"}}, who)
	assertOK(t, r)
	if got := names(r); len(got) != 1 || got[0] != "web" || !equal(obj(dicts(r["machines"])[0]["labels"]), D{"hive.project": "dpu"}) {
		t.Fatalf("filtered list: %s", encoded(r))
	}
	if got := names(app.Call(ctx, "machine_list", D{}, who)); len(got) != 2 {
		t.Fatalf("unfiltered list: %v", got)
	}

	assertOK(t, app.Call(ctx, "machine_labels_update", D{"machine": "db", "labels": D{"hive.project": "dpu", "role": "db"}}, who))
	if got := names(app.Call(ctx, "machine_list", D{"labels": D{"hive.project": "dpu"}}, who)); len(got) != 2 {
		t.Fatalf("after labelling db: %v", got)
	}
	assertOK(t, app.Call(ctx, "machine_labels_update", D{"machine": "web", "labels": D{}}, who))
	if got := names(app.Call(ctx, "machine_list", D{"labels": D{"hive.project": "dpu"}}, who)); len(got) != 1 || got[0] != "db" {
		t.Fatalf("after clearing web: %v", got)
	}

	for _, bad := range []D{{"Upper": "x"}, {"k": 1}, {"k": string(make([]byte, 129))}} {
		assertCode(t, app.Call(ctx, "machine_labels_update", D{"machine": "db", "labels": bad}, who), "invalid")
		assertCode(t, app.Call(ctx, "machine_create", D{"name": "x", "labels": bad, "dry_run": true}, who), "invalid")
	}
	r = app.Call(ctx, "machine_create", D{"name": "planned", "labels": D{"a": "b"}, "dry_run": true}, who)
	assertOK(t, r)
	if !equal(obj(obj(r["machine"])["labels"]), D{"a": "b"}) {
		t.Fatalf("planned machine: %s", encoded(r))
	}

	p.Store.Put("operations", "op1", n, D{"id": "op1", "tenant_n": n, "state": "running", "tool": "machine_power", "machine_target": D{"vmid": 10101}})
	assertCode(t, app.Call(ctx, "machine_labels_update", D{"machine": "db", "labels": D{}}, who), "conflict")
}
