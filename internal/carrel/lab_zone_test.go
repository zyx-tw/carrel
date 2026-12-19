package carrel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// labZoneFixture has a remote lab site "zone" (a private row with the remote lab site's
// attributes, octet 5, paired by alice) in state, with a machine of alice
// and one of bob on its node, beside alice's lab machine.
func labZoneFixture(t *testing.T, state string) (*Platform, *fakeBackend, site, int, int) {
	t.Helper()
	p, b := fixture(t)
	n := func(slug string) int {
		return int(num(find(p.Store.Tenants(), func(t D) bool { return t["slug"] == slug })["n"]))
	}
	alice, bob := n("alice"), n("bob")
	id, err := p.Store.PairedSiteAdd(siteKindPrivate, alice, "zone", privatePrefix(5), []NodeConfig{{Name: "pve1"}})
	must(err)
	setAttributes(t, p.Store, id, labZoneAttributes)
	if state != sitePending {
		must(p.Store.PairedSiteState(id, state))
	}
	var zone site
	for _, s := range p.storedSites() {
		if s.ID == id {
			zone = s
		}
	}
	if zone.ownerPlaced() || !zone.onStar() || zone.untrusted() {
		t.Fatal("not a remote lab site", zone.siteAttributes)
	}
	node := pairedNodeName(id, "pve1")
	put := func(name string, vmid, tn int, extra D) {
		m := merge(seedMachine(p, name, vmid), merge(D{"tenant_n": tn}, extra))
		// seedMachine stores it under tenant 1; Put keeps the first tenant.
		p.Store.Exec("DELETE FROM objects WHERE kind='machines' AND id=?", strconv.Itoa(vmid))
		p.Store.Put("machines", vmid, tn, m)
	}
	put("za", 10150, alice, D{"runcmd": []any{"echo bootstrap"}, "ssh_keys": []any{"k"}, "node": node, "ip": "10.5." + strconv.Itoa(alice) + ".50", "host": 50})
	put("zb", 10250, bob, D{"node": node, "ip": "10.5." + strconv.Itoa(bob) + ".50", "host": 50})
	put("lab", 10151, alice, D{"ip": "10.200." + strconv.Itoa(alice) + ".51", "host": 51})
	return p, b, zone, alice, bob
}

// Item 1 of #1651: a remote lab site gets its own machines, every tenant's, with
// its prefix and its peer at the exit node; the lab state and a private
// site's state stay as they were.
func TestALabZoneGetsItsOwnState(t *testing.T) {
	p, _, zone, alice, bob := labZoneFixture(t, siteActive)
	p.Store.SitePut("site_hub", "exit", D{"public_key": "BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "port": sitePort})
	e := p.execution(context.Background())
	lab := e.withoutPrivateMachines(p.Store.Desired())
	for _, m := range dicts(lab["machines"]) {
		if m["name"] == "za" || m["name"] == "zb" {
			t.Fatal("a remote lab site's machine in the lab state", m["name"])
		}
	}
	if got := e.siteState(lab, p.home()); string(encoded(got)) != string(encoded(lab)) {
		t.Fatal("the home site's state changed")
	}
	got := e.siteState(lab, zone)
	names := []string{}
	for _, m := range dicts(got["machines"]) {
		names = append(names, str(m["name"]))
		if m["readiness_token"] == nil {
			t.Fatal("a trusted site lost a machine field", m["name"])
		}
		for _, k := range labMachineDrops {
			if _, ok := m[k]; ok {
				t.Fatal("a remote lab site's state holds", k)
			}
		}
	}
	if strings.Join(names, ",") != "za,zb" {
		t.Fatal("machines", names)
	}
	if got["site_prefix"] != zone.Prefix || got["public_ips"] != nil {
		t.Fatal("prefix or public addresses", got["site_prefix"], got["public_ips"])
	}
	tenants := []int{}
	for _, tn := range dicts(got["tenants"]) {
		tenants = append(tenants, integer(tn["n"]))
	}
	if len(tenants) != 2 || tenants[0] != alice || tenants[1] != bob {
		t.Fatal("tenants", tenants)
	}
	peer := obj(got["lab_peer"])
	allowed := arr(peer["allowed_ips"])
	for _, want := range []string{"10.200." + strconv.Itoa(alice) + ".0/24", "10.200." + strconv.Itoa(bob) + ".0/24", siteJumpAddress + "/32"} {
		if !contains(allowed, want) {
			t.Fatal("lab peer misses", want, allowed)
		}
	}
	// No port leads into the zone yet, so no entry address goes.
	if contains(allowed, siteEntryAddress+"/32") || contains(allowed, gatewayAddress+"/32") {
		t.Fatal("a remote lab site with no port carries the entry addresses", allowed)
	}
}

// A remote lab site's machine takes ports and names with no approval; a virtual
// or public address and another tenant's peer are refused, each with its
// reason (PLAN 8.4, #1851).
func TestALabZoneMachineTakesPortsAndNames(t *testing.T) {
	p, _, _, alice, _ := labZoneFixture(t, siteActive)
	ctx, a := context.Background(), person("alice", false)
	runQueue(p)
	app := NewApp(p, nil)
	for tool, c := range map[string]struct {
		args D
		says string
	}{
		"vip_create":  {D{"name": "v", "machines": []any{"za"}}, "virtual address"},
		"peer_create": {D{"machine": "za", "from_tenant": "bob", "port": 22}, "no peer from another tenant"},
		// A remote lab site's machine takes a name as a lab machine does.
		"request_create": {D{"kind": "domain", "name": "za.example.winlab.tw", "machine": "za", "target_port": 80, "reason": "a website"}, "a lab machine takes a name with domain_create"},
	} {
		out := app.Call(ctx, tool, c.args, a)
		if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), c.says) {
			t.Fatal(tool, string(encoded(out)))
		}
	}
	e := p.execution(ctx)
	za := find(p.Store.Objects("machines", alice), func(m D) bool { return m["name"] == "za" })
	// The reason comes before the tenant's missing address.
	out := app.Call(ctx, "public_ip_attach", D{"machine": "za"}, a)
	if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "uplink") {
		t.Fatal("public_ip_attach", string(encoded(out)))
	}
	if len(p.Store.Objects("vips")) != 0 || len(p.Store.Objects("peers")) != 0 {
		t.Fatal("a refused entry was saved")
	}
	// A remote lab site's machine opens its ports itself, as a lab machine does.
	out = app.Call(ctx, "request_create", D{"kind": "port", "machine": "za", "port": 22, "proto": "tcp", "reason": "ssh access"}, a)
	if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "port_create") {
		t.Fatal("port request", string(encoded(out)))
	}
	out = app.Call(ctx, "port_create", D{"machine": "za", "port": 8080, "proto": "tcp"}, a)
	if failure(out)["code"] != nil {
		t.Fatal("port_create", string(encoded(out)))
	}
	port := find(p.Store.Objects("ports"), func(g D) bool { return integer(g["port"]) == 8080 })
	if port == nil || port["site"] != "zone" || !strings.HasPrefix(str(port["ip"]), "10.5.") {
		t.Fatal("the zone port", string(encoded(p.Store.Objects("ports"))))
	}
	dns := &statefulDNS{records: map[string][]D{}}
	p.Config.CloudflareAPI = dns.serve(t).URL
	p.Config.CloudflareToken, p.Config.CloudflareZone = "test", "test"
	p.Config.CertificateDir = t.TempDir()
	crt, key := testPair(t, "*.alice.winlab.tw")
	e.storeCertificate("alice", crt, key)
	p.Store.Put("certificates", strconv.Itoa(alice), alice, D{"id": strconv.Itoa(alice), "tenant_n": alice, "slug": "alice"})
	out = app.Call(ctx, "domain_create", D{"machine": "za", "sub": "web", "target_port": 80}, a)
	if failure(out)["code"] != nil {
		t.Fatal("domain_create", string(encoded(out)))
	}
	d := find(p.Store.Objects("domains"), func(d D) bool { return integer(d["vmid"]) == integer(za["vmid"]) })
	if d == nil || integer(d["target_port"]) != 80 {
		t.Fatal("the zone name", string(encoded(p.Store.Objects("domains"))))
	}
	// The catalog says so: the zone offers names through the home gateway.
	listed := false
	for _, st := range p.sites() {
		if st["name"] == "zone" {
			listed = true
			if obj(obj(st["features"])["domains"])["available"] != true {
				t.Fatal("the zone's names feature", string(encoded(st["features"])))
			}
		}
	}
	if !listed {
		t.Fatal("the zone is not in the catalog")
	}
}

// A machine on a star site is no peer source for another tenant: the star
// carries its own tenant's traffic only (#1851).
func TestALabZoneMachineIsNoPeerSource(t *testing.T) {
	p, _, _, _, _ := labZoneFixture(t, siteActive)
	ctx := context.Background()
	runQueue(p)
	app := NewApp(p, nil)
	out := app.Call(ctx, "peer_create", D{"machine": "lab", "from_tenant": "bob", "from_machine": "zb", "port": 22}, person("alice", false))
	if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "star carries no traffic") {
		t.Fatal(string(encoded(out)))
	}
	if len(p.Store.Objects("peers")) != 0 {
		t.Fatal("a refused peer was saved")
	}
}

// A remote lab site's port goes through the exit node only while the zone's agent
// has reported its key, marked site_entry, and the zone's tunnel then
// carries the entry address (#1648). Other tenants' rows stay as they are.
func TestALabZonePortGoesThroughTheExitNode(t *testing.T) {
	p, _, zone, alice, _ := labZoneFixture(t, siteActive)
	e := p.execution(context.Background())
	za := find(p.Store.Objects("machines", alice), func(m D) bool { return m["name"] == "za" })
	grant := portGrant{ID: fmt.Sprintf("%d-%d-tcp", alice, 20000+alice*10), TenantN: alice, VMID: integer(za["vmid"]), IP: str(za["ip"]),
		PublicPort: 20000 + alice*10, Port: 22, Proto: "tcp", Site: zone.Name}
	p.Store.Put("ports", grant.ID, alice, grant.D())
	if got := e.labPorts(p.Store.Objects("ports")); len(got) != 0 {
		t.Fatal("a zone with no key got its port", got)
	}
	p.Store.SitePut(siteKeysKind, strconv.Itoa(zone.ID), D{"key": strings.Repeat("Z", 42) + "Y="})
	got := e.labPorts(p.Store.Objects("ports"))
	if len(got) != 1 || got[0]["site_entry"] != true || got[0]["ip"] != za["ip"] {
		t.Fatal("the zone's port", got)
	}
	p.Store.SitePut("site_hub", "exit", D{"public_key": strings.Repeat("H", 42) + "Y=", "port": sitePort})
	allowed := arr(e.labPeer(zone)["allowed_ips"])
	if !contains(allowed, siteEntryAddress+"/32") || contains(allowed, gatewayAddress+"/32") {
		t.Fatal("the zone's tunnel", allowed)
	}
	// The zone's node admits the port from the entry address: it gets the
	// grant in its state.
	state := e.siteState(D{}, zone)
	if find(dicts(state["ports"]), func(g D) bool { return g["id"] == grant.ID }) == nil {
		t.Fatal("the zone's node lacks the grant", state["ports"])
	}
}

// A machine created on a remote lab site gets its SSH port on the home site's
// address, as a lab machine does (#1648); public_ssh false opts out.
func TestALabZoneMachineGetsItsSSHPort(t *testing.T) {
	p, _, zone, alice, _ := labZoneFixture(t, siteActive)
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	if p.entryAddress(zone) == "" || p.entryAddress(zone) != p.home().PublicAddress {
		t.Fatal("entry address", p.entryAddress(zone))
	}
	e := p.execution(context.Background())
	tn := p.Store.TenantN(alice)
	at := zone
	for _, c := range []struct {
		name string
		ssh  any
		want int
	}{{"z1", nil, 1}, {"z2", false, 0}} {
		spec := D{"name": c.name, "kind": "vm", "cpu": 1, "memory_mb": 1024, "disk_gb": 10, "node": at.Nodes[0].Name}
		if c.ssh != nil {
			spec["public_ssh"] = c.ssh
		}
		m, grant := e.AllocateMachine(tn, spec)
		if !strings.HasPrefix(str(m["ip"]), "10.5.") {
			t.Fatal("zone address", m["ip"])
		}
		if (grant.ID != "") != (c.want == 1) || grant.ID != "" && (grant.Site != zone.Name || grant.Port != 22) {
			t.Fatal(c.name, grant)
		}
	}
}

// Item 3 and the restore hold: a restore holds a remote lab site as it holds a
// private site, and its machines show the hold.
func TestTheRestoreHoldCoversALabZone(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	e := p.execution(context.Background())
	m := p.Store.Get("machines", "10250")
	if !siteListed(p.Sites(), zone.Name) || str(e.PublicMachine(m, nil)["site_state"]) != siteActive {
		t.Fatal("an active remote lab site is not live")
	}
	p.privateSitesHeld.Store(true)
	if siteListed(p.Sites(), zone.Name) {
		t.Fatal("a held remote lab site stayed in Sites")
	}
	if got := str(e.PublicMachine(m, nil)["site_state"]); got != siteHeld {
		t.Fatal("site_state", got)
	}
	if _, ok := p.lookupNode(m); ok {
		t.Fatal("a held remote lab site's machine has a node")
	}
	if f := failOf(func() { p.nodeOf(m) }); f["site_state"] != siteHeld || !strings.Contains(str(f["message"]), "remote lab site") {
		t.Fatal("nodeOf", f)
	}
	if siteListed(p.Sites(), p.home().Name) == false {
		t.Fatal("the hold dropped the home site")
	}
}

// Item 5: a pending or revoked remote lab site's machines belong to it, any
// tenant's, never to the home site.
func TestAPendingLabZoneKeepsItsMachines(t *testing.T) {
	for _, state := range []string{sitePending, siteRevoked} {
		p, _, zone, _, _ := labZoneFixture(t, state)
		m := p.Store.Get("machines", "10250")
		if got := p.siteOf(m); got.Name != zone.Name {
			t.Fatal(state, "machine of bob reads as", got.Name)
		}
		f := failOf(func() { p.nodeOf(m) })
		if f["site"] != zone.Name || !strings.Contains(str(f["message"]), "remote lab site") {
			t.Fatal(state, "nodeOf", f)
		}
		if _, ok := p.revokedSiteOf(m); ok != (state == siteRevoked) {
			t.Fatal(state, "revokedSiteOf", ok)
		}
	}
}

// Item 4: suspending a tenant goes on when a remote lab site's host does not stop
// its machine.
func TestASuspensionStandsWhenALabZoneHostIsDown(t *testing.T) {
	p, b, _, _, bob := labZoneFixture(t, siteActive)
	b.call = func(r D, _ string) (any, error) {
		if r["op"] == "action" {
			return nil, errors.New("host unreachable")
		}
		return D{}, nil
	}
	err := attempt(func() { p.execution(context.Background()).suspendTenant(p.Store.TenantN(bob)) })
	if err != nil || p.Store.Get("machines", "10250")["state"] != "stopped" {
		t.Fatal("the suspension stopped at the remote lab site:", err, p.Store.Get("machines", "10250")["state"])
	}
}

// Item 6: a remote lab site's pool is refused to every tenant's network, not only
// the tenant that paired it.
func TestALabZonePoolIsRefusedToEveryTenant(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	cidr := strings.Replace(zone.Prefix, ".0.0/16", ".9.0/24", 1)
	for _, who := range []string{"alice", "bob"} {
		r := p.Execute(context.Background(), "network_create", D{"name": "clash", "cidr": cidr, "dry_run": true}, person(who, false))
		if f := failure(r); !strings.Contains(str(f["message"]), "address pool") {
			t.Fatal(who, string(encoded(r)))
		}
	}
}

// Item 7: a job for a remote lab site's node that nobody takes fails as a private
// site's does; its reply is not held to a private site's checks.
func TestALabZoneCallIsBoundedNotChecked(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	boundPrivateCalls(t, 50*time.Millisecond, time.Second)
	target := zone.first().Target
	routed := &RoutedBackend{Hub: NewAgentHub(), Nodes: p.routedNodes, StoredSite: p.storedSite,
		OwnVMIDs: func(string) map[int]bool { t.Fatal("a remote lab site's reply was checked"); return nil }}
	// Nobody claims the job: a private site's claim bound fails it, where
	// a lab node's call would wait for its full timeout.
	started := time.Now()
	_, err := routed.Call(context.Background(), D{"op": "inventory"}, target)
	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatal("unbounded:", err, time.Since(started))
	}
}

// The closed default (#1648): a remote lab site with no access row is no tenant's
// until an admin opens it; the config sites keep their open default.
func TestALabZoneIsClosedByDefault(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	e := p.execution(context.Background())
	bob := p.Store.TenantN(2)
	if siteListed(e.usableSites(bob), zone.Name) || !siteListed(e.usableSites(bob), p.home().Name) {
		t.Fatal("default access", e.usableSites(bob))
	}
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	if !siteListed(e.usableSites(bob), zone.Name) {
		t.Fatal("an opened remote lab site stayed closed")
	}
}

func siteListed(sites []site, name string) bool {
	for _, s := range sites {
		if s.Name == name {
			return true
		}
	}
	return false
}

// failOf is the error a failing call raises, or nil.
func failOf(f func()) D {
	if fl, ok := attempt(f).(Failure); ok {
		return obj(fl.Result["error"])
	}
	return nil
}

// #1728: a remote lab site node answers node_files under its Proxmox name; the
// backup keeps its files under the carrel name and counts as complete.
func TestTheBackupKeepsALabZoneNode(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	root := t.TempDir()
	p.Config.Database = filepath.Join(root, "state.db")
	config := filepath.Join(root, "etc")
	must(os.MkdirAll(config, 0700))
	for _, name := range []string{"config.json", "ssh_config", "known_hosts"} {
		must(os.WriteFile(filepath.Join(config, name), []byte("fixture"), 0600))
	}
	carrelName := zone.Nodes[0].Name
	files := map[string]bool{}
	b.call = func(r D, target string) (any, error) {
		switch r["op"] {
		case "node_files":
			reported := "carrel01"
			if target == zone.Nodes[0].Target {
				reported = "pve1"
			}
			return D{"node": reported, "files": D{"node.json": "{}"}}, nil
		case "backup":
			raw, err := base64.StdEncoding.DecodeString(str(r["archive"]))
			must(err)
			gz, err := gzip.NewReader(bytes.NewReader(raw))
			must(err)
			archive := tar.NewReader(gz)
			for {
				h, err := archive.Next()
				if err == io.EOF {
					break
				}
				must(err)
				files[h.Name] = true
			}
			return D{"stored": true}, nil
		}
		return D{}, nil
	}
	result, err := p.Backup(context.Background(), config)
	if err != nil || result["missing_nodes"] != nil {
		t.Fatalf("%v %v", err, encoded(result))
	}
	if !files["nodes/"+carrelName+"/node.json"] || !files["nodes/carrel01/node.json"] {
		t.Fatal("node files missing", files)
	}
	if num(p.Store.SiteGet(backupKind, backupLastID)["at"]) == 0 {
		t.Fatal("a complete backup left no time")
	}
	// Another name still fails: two nodes never share a directory.
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "node_files" {
			return D{"node": "other", "files": D{}}, nil
		}
		return D{"stored": true}, nil
	}
	result, err = p.Backup(context.Background(), config)
	if err != nil || result["missing_nodes"] == nil {
		t.Fatalf("%v %v", err, encoded(result))
	}
}

// A remote lab site's name goes through the exit node as a private site's approved
// name does: marked site_entry with the machine's address, while the zone's
// agent has reported its key, and the zone's tunnel then carries the
// gateway's address (#1851).
func TestALabZoneNameGoesThroughTheExitNode(t *testing.T) {
	p, _, zone, alice, bob := labZoneFixture(t, siteActive)
	e := p.execution(context.Background())
	za := find(p.Store.Objects("machines", alice), func(m D) bool { return m["name"] == "za" })
	d := D{"id": "dz", "tenant_n": alice, "vmid": integer(za["vmid"]), "name": "web.alice.winlab.tw", "target_port": 80, "state": "ready"}
	p.Store.Put("domains", "dz", alice, d)
	if got := e.labDomains([]D{d}); len(got) != 0 {
		t.Fatal("a zone with no key got its name", got)
	}
	p.Store.SitePut(siteKeysKind, strconv.Itoa(zone.ID), D{"key": strings.Repeat("Z", 42) + "Y="})
	got := e.labDomains([]D{d})
	if len(got) != 1 || got[0]["site_entry"] != true || got[0]["ip"] != za["ip"] {
		t.Fatal("the zone's name", got)
	}
	p.Store.SitePut("site_hub", "exit", D{"public_key": strings.Repeat("H", 42) + "Y=", "port": sitePort})
	allowed := arr(e.labPeer(zone)["allowed_ips"])
	if !contains(allowed, gatewayAddress+"/32") || contains(allowed, siteEntryAddress+"/32") {
		t.Fatal("the zone's tunnel", allowed)
	}
	// The zone's node gets the served tenant's name, so its guest firewall
	// admits the gateway; another tenant's name stays off.
	other := D{"id": "do", "tenant_n": bob + 50, "vmid": 1, "name": "x.other.winlab.tw", "target_port": 80}
	state := e.siteState(D{"domains": []any{d, other}}, zone)
	if ds := dicts(state["domains"]); len(ds) != 1 || ds[0]["id"] != "dz" {
		t.Fatal("the zone's names", state["domains"])
	}
}

// A delegated name asks its target from the control plane, which the star
// does not carry: a remote lab site's machine is refused one (#1851).
func TestALabZoneMachineTakesNoDelegatedName(t *testing.T) {
	p, _, _, alice, _ := labZoneFixture(t, siteActive)
	ctx := context.Background()
	runQueue(p)
	dns := &statefulDNS{records: map[string][]D{}}
	p.Config.CloudflareAPI = dns.serve(t).URL
	p.Config.CloudflareToken, p.Config.CloudflareZone = "test", "test"
	grant := domainGrant{ID: "g1", Kind: "delegated", Name: "*.apps." + specialZone, Zone: specialZone, RequestID: "r1", TenantN: alice, GrantedAt: 1}
	p.Store.Put("domain_grants", grant.ID, alice, grant.D())
	out := NewApp(p, nil).Call(ctx, "domain_create", D{"machine": "za", "name": grant.Name, "target_port": 80}, person("alice", false))
	if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "does not reach a machine on zone") {
		t.Fatal(string(encoded(out)))
	}
}
