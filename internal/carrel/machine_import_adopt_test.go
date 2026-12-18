package carrel

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// adoptSiteFixture is a platform whose tenant alice has an active private
// site with node pve1, holding VM 118 that the node reads as refusal says.
// It returns the platform, the calls each target got, and a way to run
// machine_import with site.
func adoptSiteFixture(t *testing.T, refusal string) (*Platform, func() map[string][]D, func(D) D, site) {
	t.Helper()
	p, b := fixture(t)
	ctx := context.Background()
	alice := int(num(find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "alice" })["n"]))
	id, err := p.Store.PairedSiteAdd(siteKindPrivate, alice, "alice", privatePrefix(1), []NodeConfig{{Name: "pve1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Store.PairedSiteState(id, siteActive); err != nil {
		t.Fatal(err)
	}
	st := p.privateSites(siteActive)[0]
	p.Hub.Claim(ctx, st.first().Name, "s", 1, nil, 0)
	importVerifyPoll, importVerifySeconds = time.Millisecond, 1
	p.sshProbe = func(context.Context, D) bool { return true }
	var mu sync.Mutex
	sent := map[string][]D{}
	b.call = func(r D, target string) (any, error) {
		mu.Lock()
		sent[target] = append(sent[target], clone(r))
		mu.Unlock()
		switch r["op"] {
		case "inventory":
			if target == st.first().Target {
				return merge(baseInventory(), D{"node": "pve1", "storage_id": "local-lvm", "storage_type": "lvmthin"}), nil
			}
			return baseInventory(), nil
		case "storage_usage":
			return []D{}, nil
		case "adopt_read":
			if integer(r["guest"]) != 118 {
				return D{"found": false, "ct": integer(r["guest"]) == 205}, nil
			}
			var why any
			if refusal != "" {
				why = refusal
			}
			return D{"found": true, "status": "stopped", "ha": false, "storage_id": "local-lvm", "storage_types": D{"local-lvm": "lvmthin"}, "refusal": why,
				"config": D{"name": "dev-demo", "cores": 4, "memory": 6144, "scsi0": "local-lvm:vm-118-disk-0,size=100G", "ide2": "local-lvm:vm-118-cloudinit,media=cdrom,size=4M",
					"net0": "virtio=BC:24:11:C6:85:CC,bridge=vnet10,firewall=1", "ipconfig0": "ip=10.10.10.118/24,gw=10.10.10.1", "tags": "carrel-adopt"}}, nil
		case "import_verify":
			return D{"state": "done", "addresses": []any{obj(r["machine"])["ip"]}, "guest_info": D{"version": "9.0", "enabled": []any{"guest-ping"}}}, nil
		}
		return D{"state": "done"}, nil
	}
	p.wg.Add(1)
	go p.Operations.Loop()
	admin := person("root", true)
	run := func(a D) D {
		r := p.Execute(ctx, "machine_import", merge(D{"tenant": "alice", "site": st.Name, "guest": 118}, a), admin)
		if r["ok"] != true || a["dry_run"] == true {
			return r
		}
		op := p.Operations.Wait(ctx, p.Store.TenantN(alice), str(obj(r["operation"])["id"]), 20)
		for i := 0; i < 400 && !boolean(op["done"]); i++ {
			time.Sleep(10 * time.Millisecond)
			op = publicOperation(p.Store.Get("operations", str(op["id"])))
		}
		return op
	}
	calls := func() map[string][]D {
		mu.Lock()
		defer mu.Unlock()
		out := map[string][]D{}
		for k, v := range sent {
			out[k] = append([]D{}, v...)
		}
		return out
	}
	return p, calls, run, st
}

// A stopped VM on the tenant's private site is adopted in place (#1970):
// the plan names no copy, the node renumbers it, and the import's own
// normalization and checks follow on the same node. The quota counts on the
// private site, and no import target is needed.
func TestMachineImportAdoptsAGuestOfAPrivateSiteInPlace(t *testing.T) {
	p, calls, run, st := adoptSiteFixture(t, "")
	plan := run(D{"dry_run": true})
	if plan["ok"] != true {
		t.Fatal("plan", string(encoded(plan)))
	}
	pl := obj(plan["plan"])
	target := obj(pl["target"])
	if pl["path"] != "in_place" || pl["site"] != st.Name || pl["source"] != nil || target["node"] != st.first().Name || !strings.HasPrefix(str(target["ip"]), "10.1.") {
		t.Fatal("plan", string(encoded(pl)))
	}
	if !strings.Contains(string(encoded(pl["changes"])), `"vmid"`) || strings.Contains(string(encoded(pl["warnings"])), "directory storage") {
		t.Fatal("changes", string(encoded(pl)))
	}
	for target, list := range calls() {
		for _, r := range list {
			if r["op"] == "adopt_guest" || target != st.first().Target && r["op"] == "adopt_read" {
				t.Fatal("the plan changed something or asked a lab node", target, r)
			}
		}
	}
	op := run(D{"confirm": true})
	if op["state"] != "succeeded" {
		t.Fatal("operation", string(encoded(op)))
	}
	vmid := integer(target["vmid"])
	order := []string{}
	for _, r := range calls()[st.first().Target] {
		switch r["op"] {
		case "adopt_guest":
			if integer(r["guest"]) != 118 || integer(r["vmid"]) != vmid {
				t.Fatal("adopt_guest", r)
			}
			fallthrough
		case "import_finish", "import_network", "import_verify":
			if r["op"] == "import_finish" && r["hop_storage"] != "" {
				t.Fatal("an adoption moves no volume", r)
			}
			order = append(order, str(r["op"]))
		}
	}
	if strings.Join(order, ",") != "adopt_guest,import_finish,import_network,import_verify" {
		t.Fatal("steps", order)
	}
	m := p.Store.Get("machines", str(vmid))
	if m == nil || m["node"] != st.first().Name || m["state"] != "ready" || m["imported"] != true || obj(m["import"])["site"] != st.Name {
		t.Fatal("machine", m)
	}
	source := obj(obj(op["result"])["source"])
	if source["state"] != "adopted" || !strings.HasSuffix(str(source["kept"]), "118-to-"+str(vmid)+".conf") {
		t.Fatal("result", string(encoded(op["result"])))
	}
	e := &Execution{P: p, S: p.Store, Ctx: context.Background()}
	tenant := find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "alice" })
	if num(e.Usage(tenant, st.Name)["vcpu"]) != 4 {
		t.Fatal("the private site was not charged", e.Usage(tenant, st.Name))
	}
}

// The node's refusal, a container, a guest no node has, a site of another
// tenant, and source and site together all fail before anything is
// reserved or sent to change the guest.
func TestMachineImportAdoptRefusals(t *testing.T) {
	p, calls, run, st := adoptSiteFixture(t, "the guest has no carrel-adopt tag; root on the host adds it with qm set <vmid> --tags")
	for _, c := range []struct {
		args D
		want string
	}{
		{D{"dry_run": true}, "carrel-adopt"},
		{D{"confirm": true}, "carrel-adopt"},
		{D{"dry_run": true, "guest": 205}, "container"},
		{D{"dry_run": true, "guest": 300}, "No node of the private site"},
		{D{"dry_run": true, "site": "bob"}, "no active private site"},
		{D{"dry_run": true, "tenant": "bob"}, "no active private site"},
		{D{"dry_run": true, "source": "old-lab"}, "not both"},
	} {
		r := run(c.args)
		if r["ok"] == true || !strings.Contains(string(encoded(r)), c.want) {
			t.Error(c.args, string(encoded(r)))
		}
	}
	if len(p.Store.Objects("machines", integer(find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "alice" })["n"]))) != 0 {
		t.Fatal("a refused adoption reserved a machine")
	}
	for _, list := range calls() {
		for _, r := range list {
			if r["op"] == "adopt_guest" {
				t.Fatal("a refused adoption reached the guest", r)
			}
		}
	}
	_ = st
}
