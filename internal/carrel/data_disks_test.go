package carrel

import (
	"context"
	"testing"
)

var installDisks = []any{D{"size_gb": 4, "serial": "7VQ08G3S"}, D{"size_gb": 90, "serial": "ZK30MJVP"}}

// An install test site (#1937): a VM with data disks in order from scsi1,
// each with its serial, counted in the disk quota.
func TestAMachineGetsDataDisksWithSerials(t *testing.T) {
	p, _ := fixture(t)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIATestAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA test"
	r := member(p, "machine_create", D{"name": "i1", "disk_gb": 10, "data_disks": installDisks, "ssh_keys": []any{key}, "dry_run": true})
	m := obj(r["machine"])
	disks := dicts(m["data_disks"])
	if r["ok"] != true || len(disks) != 2 || disks[0]["slot"] != "scsi1" || disks[1]["slot"] != "scsi2" || disks[1]["serial"] != "ZK30MJVP" {
		t.Fatalf("plan: %s", encoded(r))
	}
	if diskGB(m) != 104 || num(machineDelta(m)["disk_gb"]) != 104 {
		t.Fatalf("disk quota: %v", diskGB(m))
	}
	for _, bad := range []D{
		{"kind": "ct", "data_disks": installDisks},
		{"database": D{}, "data_disks": installDisks},
		{"data_disks": []any{D{"size_gb": 4, "serial": "A,cache=unsafe"}}},
		{"data_disks": []any{D{"size_gb": 4, "serial": "S"}, D{"size_gb": 4, "serial": "S"}}},
		{"data_disks": []any{D{"size_gb": 0}}},
		{"data_disks": []any{D{"size_gb": 1}, D{"size_gb": 1}, D{"size_gb": 1}, D{"size_gb": 1}, D{"size_gb": 1}}},
		{"data_disks": []any{D{"size_gb": 1, "slot": "scsi5"}}},
	} {
		bad["name"], bad["ssh_keys"], bad["dry_run"] = "c", []any{key}, true
		if f := failure(member(p, "machine_create", bad)); f["code"] != "invalid" {
			t.Fatalf("%v: %v", bad, f)
		}
	}
}

// machine_update takes the whole list: the disks there, then new ones. A
// disk grows, never shrinks, changes serial or goes; the node must say it
// attached them all.
func TestMachineUpdateAddsDataDisks(t *testing.T) {
	p, b := fixture(t)
	m := seedMachine(p, "web", 10100)
	m["data_disks"] = []D{{"slot": "scsi1", "size_gb": 4, "serial": "7VQ08G3S"}}
	p.Store.Put("machines", 10100, 1, m)
	runQueue(p)
	update := func(a D) D {
		return NewApp(p, nil).Call(context.Background(), "machine_update", merge(D{"machine": "web"}, a), person("alice", false))
	}
	var sent []D
	counts := true
	b.call = func(r D, _ string) (any, error) {
		switch {
		case r["action"] == "resize" && counts:
			sent = append(sent, r)
			return D{"state": "done", "data_disks": len(arr(r["data_disks"]))}, nil
		case r["action"] == "resize":
			return D{"state": "done"}, nil
		case r["op"] == "inventory":
			return baseInventory(), nil
		case r["op"] == "storage_usage":
			return []D{}, nil
		}
		return D{"status": "running"}, nil
	}
	for _, bad := range [][]any{
		{},
		{D{"size_gb": 4, "serial": "OTHER"}},
		{D{"size_gb": 2, "serial": "7VQ08G3S"}},
	} {
		if f := failure(update(D{"data_disks": bad})); f["code"] != "invalid" {
			t.Fatalf("%v: %v", bad, f)
		}
	}
	if len(sent) != 0 {
		t.Fatal("a refused update reached the node")
	}
	r := update(D{"data_disks": installDisks})
	if failure(r)["code"] != nil || len(sent) != 1 || len(arr(sent[0]["data_disks"])) != 2 {
		t.Fatalf("update: %s", encoded(r))
	}
	got := p.Store.Get("machines", "10100")
	if diskGB(got) != 114 || len(dicts(got["data_disks"])) != 2 || got["resize_from"] != nil {
		t.Fatalf("record: %s", encoded(got))
	}
	// The same list again changes nothing and calls no node for disks.
	update(D{"data_disks": installDisks})
	if len(sent) != 2 || sent[1]["data_disks"] != nil {
		t.Fatalf("an unchanged list was sent: %s", encoded(sent))
	}
	// Node programs older than the control plane do not count the disks.
	counts = false
	grown := []any{installDisks[0], installDisks[1], D{"size_gb": 1}}
	if f := failure(update(D{"data_disks": grown})); f["code"] != "internal" {
		t.Fatalf("an old node was trusted: %v", f)
	}
}

func TestProvisionChecksTheDataDisksTheNodeAttached(t *testing.T) {
	p, b := fixture(t)
	m := seedMachine(p, "web", 10100)
	m["data_disks"] = []D{{"slot": "scsi1", "size_gb": 4}}
	b.call = func(D, string) (any, error) { return D{"state": "running"}, nil }
	if attempt(func() { p.execution(t.Context()).Provision(m, true) }) == nil {
		t.Fatal("a create without the data disk count was accepted")
	}
	b.call = func(D, string) (any, error) { return D{"state": "running", "data_disks": 1}, nil }
	m["state"] = "provisioning"
	if problem := attempt(func() { p.execution(t.Context()).Provision(m, true) }); problem != nil {
		t.Fatal(problem)
	}
}
