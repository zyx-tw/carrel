package carrel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// labZoneFixture has a lab zone "zone" (a private row with the lab zone's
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
		t.Fatal("not a lab zone", zone.siteAttributes)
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

// Item 1 of #1651: a lab zone gets its own machines, every tenant's, with
// its prefix and its peer at the exit node; the lab state and a private
// site's state stay as they were.
func TestALabZoneGetsItsOwnState(t *testing.T) {
	p, _, zone, alice, bob := labZoneFixture(t, siteActive)
	p.Store.SitePut("site_hub", "exit", D{"public_key": "BAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", "port": sitePort})
	e := p.execution(context.Background())
	lab := e.withoutPrivateMachines(p.Store.Desired())
	for _, m := range dicts(lab["machines"]) {
		if m["name"] == "za" || m["name"] == "zb" {
			t.Fatal("a lab zone's machine in the lab state", m["name"])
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
				t.Fatal("a lab zone's state holds", k)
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
	if contains(allowed, siteEntryAddress+"/32") || contains(allowed, siteGatewayAddress+"/32") {
		t.Fatal("a lab zone has no public entry yet", allowed)
	}
}

// Item 2: a lab zone's machine is refused every public entry, naming the
// issue that adds it, and never leaves a saved grant behind.
func TestALabZoneMachineIsRefusedPublicEntry(t *testing.T) {
	p, _, _, _, _ := labZoneFixture(t, siteActive)
	ctx, alice := context.Background(), person("alice", false)
	runQueue(p)
	app := NewApp(p, nil)
	for tool, a := range map[string]D{
		"port_create":    {"machine": "za", "port": 22, "proto": "tcp"},
		"domain_create":  {"machine": "za", "sub": "web", "target_port": 80},
		"port_request":   {"machine": "za", "port": 22, "proto": "tcp", "reason": "ssh access"},
		"domain_request": {"name": "za.example.winlab.tw", "machine": "za", "target_port": 80, "reason": "a website"},
	} {
		out := app.Call(ctx, tool, a, alice)
		if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "#1648") {
			t.Fatal(tool, string(encoded(out)))
		}
	}
	if len(p.Store.Objects("ports")) != 0 || len(p.Store.Objects("domains")) != 0 {
		t.Fatal("a refused entry was saved")
	}
}

// Item 3 and the restore hold: a restore holds a lab zone as it holds a
// private site, and its machines show the hold.
func TestTheRestoreHoldCoversALabZone(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	e := p.execution(context.Background())
	m := p.Store.Get("machines", "10250")
	if !siteListed(p.Sites(), zone.Name) || str(e.PublicMachine(m, nil)["site_state"]) != siteActive {
		t.Fatal("an active lab zone is not live")
	}
	p.privateSitesHeld.Store(true)
	if siteListed(p.Sites(), zone.Name) {
		t.Fatal("a held lab zone stayed in Sites")
	}
	if got := str(e.PublicMachine(m, nil)["site_state"]); got != siteHeld {
		t.Fatal("site_state", got)
	}
	if _, ok := p.lookupNode(m); ok {
		t.Fatal("a held lab zone's machine has a node")
	}
	if f := failOf(func() { p.nodeOf(m) }); f["site_state"] != siteHeld || !strings.Contains(str(f["message"]), "lab zone") {
		t.Fatal("nodeOf", f)
	}
	if siteListed(p.Sites(), p.home().Name) == false {
		t.Fatal("the hold dropped the home site")
	}
}

// Item 5: a pending or revoked lab zone's machines belong to it, any
// tenant's, never to the home site.
func TestAPendingLabZoneKeepsItsMachines(t *testing.T) {
	for _, state := range []string{sitePending, siteRevoked} {
		p, _, zone, _, _ := labZoneFixture(t, state)
		m := p.Store.Get("machines", "10250")
		if got := p.siteOf(m); got.Name != zone.Name {
			t.Fatal(state, "machine of bob reads as", got.Name)
		}
		f := failOf(func() { p.nodeOf(m) })
		if f["site"] != zone.Name || !strings.Contains(str(f["message"]), "lab zone") {
			t.Fatal(state, "nodeOf", f)
		}
		if _, ok := p.revokedSiteOf(m); ok != (state == siteRevoked) {
			t.Fatal(state, "revokedSiteOf", ok)
		}
	}
}

// Item 4: suspending a tenant goes on when a lab zone's host does not stop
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
		t.Fatal("the suspension stopped at the lab zone:", err, p.Store.Get("machines", "10250")["state"])
	}
}

// Item 6: a lab zone's pool is refused to every tenant's network, not only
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

// Item 7: a job for a lab zone's node that nobody takes fails as a private
// site's does; its reply is not held to a private site's checks.
func TestALabZoneCallIsBoundedNotChecked(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	boundPrivateCalls(t, 50*time.Millisecond, time.Second)
	target := zone.first().Target
	routed := &RoutedBackend{Hub: NewAgentHub(), Nodes: p.routedNodes, StoredSite: p.storedSite,
		OwnVMIDs: func(string) map[int]bool { t.Fatal("a lab zone's reply was checked"); return nil }}
	// Nobody claims the job: a private site's claim bound fails it, where
	// a lab node's call would wait for its full timeout.
	started := time.Now()
	_, err := routed.Call(context.Background(), D{"op": "inventory"}, target)
	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatal("unbounded:", err, time.Since(started))
	}
}

// The closed default (#1648): a lab zone with no access row is no tenant's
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
		t.Fatal("an opened lab zone stayed closed")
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

// #1728: a lab zone node answers node_files under its Proxmox name; the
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
