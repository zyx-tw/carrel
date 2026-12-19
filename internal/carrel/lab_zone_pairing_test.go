package carrel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"strconv"
	"testing"
)

// #1648: an admin pairs a remote lab site. The zone and its name come from the
// admin's code; approval writes a trusted access row below 10.64, closed;
// its agent signs in, independent of the pairing admin's tenant, records
// its key and can be revoked with every tenant's machines counted.
func TestAnAdminPairsALabZone(t *testing.T) {
	p, _ := fixture(t)
	withPairing(t, p)
	withPrivateCA(t, p)
	srv, client := pairingServer(t, p, unlimited())
	ctx := context.Background()
	root := person("root", true)

	// A member cannot mint a remote lab site's code.
	if r := p.Execute(ctx, "site_pair", D{"remote_lab_site": "anvil"}, person("alice", false)); obj(r["error"])["code"] != "forbidden" {
		t.Fatal("a member minted a remote lab site", r)
	}
	// A name site_revoke could not take is refused.
	if r := p.Execute(ctx, "site_pair", D{"remote_lab_site": "7anvil"}, root); r["ok"] == true {
		t.Fatal("a name starting with a digit", r)
	}
	// A name a lab site has is refused.
	if r := p.Execute(ctx, "site_pair", D{"remote_lab_site": p.configSites()[0].Name}, root); obj(r["error"])["code"] != "conflict" {
		t.Fatal("a lab site's name", r)
	}
	// The admin's own private site code and the zone's do not replace
	// each other.
	private := p.Execute(ctx, "site_pair", D{}, root)
	minted := p.Execute(ctx, "site_pair", D{"remote_lab_site": "anvil"}, root)
	// Another admin's code for the same name.
	stale := p.Execute(ctx, "site_pair", D{"remote_lab_site": "anvil"}, person("alice", true))
	if private["ok"] != true || minted["ok"] != true || minted["replaced_codes"] != 0 {
		t.Fatal("mint", private, minted)
	}
	// Another tenant's network in the next octet keeps the zone off it.
	bob := int(num(find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "bob" })["n"]))
	next := p.Store.peekZoneOctet(p.Store.pairedSites(), p.execution(ctx).readSiteMarks())
	p.Store.Put("networks", "netbob", bob, D{"id": "netbob", "cidr": "10." + strconv.Itoa(next) + ".3.0/24", "mode": "managed"})
	want := next + 1
	if want == skippedOctet {
		want++
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	token := str(minted["token"])
	code, out := redeem(t, client, srv.URL, D{"token": token, "csr": testCSR(t, key), "node": "pve"})
	if code != 202 {
		t.Fatalf("redeem: %d %s", code, out)
	}
	var filed D
	must(json.Unmarshal(out, &filed))
	req := find(p.Store.Objects("requests"), func(r D) bool { return r["id"] == filed["request"] })
	if req["kind"] != labZoneRequest || req["lab_zone"] != "anvil" {
		t.Fatal("request", req)
	}
	// The admin's private code still pairs: a zone request is not a private
	// site's.
	code, out = redeem(t, client, srv.URL, D{"token": str(private["token"]), "csr": testCSR(t, key), "node": "pve2"})
	if code != 202 {
		t.Fatalf("the admin's private redeem: %d %s", code, out)
	}
	var privateFiled D
	must(json.Unmarshal(out, &privateFiled))

	// A rule left from an earlier site of that name must not open the zone.
	p.Store.SitePut(siteAccessKind, "anvil", D{"site": "anvil", "mode": siteOpen, "tenants": []any{bob}})
	plan := p.Execute(ctx, "request_approve", D{"request_id": filed["request"], "dry_run": true}, root)
	if s := obj(plan["site"]); s["trust"] != trustTrusted || s["kind"] != "lab_zone" || s["key_sha256"] == "" || s["prefix"] != privatePrefix(want) {
		t.Fatal("plan", plan)
	}
	approved := p.Execute(ctx, "request_approve", D{"request_id": filed["request"]}, root)
	if approved["ok"] != true {
		t.Fatal("approve", approved)
	}
	var zone site
	for _, s := range p.storedSites() {
		if s.Name == "anvil" {
			zone = s
		}
	}
	if zone.ownerPlaced() || !zone.onStar() || zone.untrusted() || zone.State != siteActive || zone.Prefix != privatePrefix(want) {
		t.Fatal("zone row", zone)
	}
	e := p.execution(ctx)
	if a := e.siteAccessOf("anvil"); a.Mode != siteLimited || len(a.Tenants)+len(a.Groups) != 0 {
		t.Fatal("not closed", a)
	}
	// The marks file and the pool moved past the zone's id and octet, so
	// neither is handed out again.
	marks := e.readSiteMarks()
	if marks.NextSiteID != zone.ID+1 || marks.NextOctet != want+1 || integer(p.Store.SiteGet(privatePoolKind, privatePoolID)["next"]) != want+1 {
		t.Fatal("marks", marks, p.Store.SiteGet(privatePoolKind, privatePoolID))
	}
	// The admin's own private site, approved too, for the exit node below.
	ps := p.Execute(ctx, "request_approve", D{"request_id": privateFiled["request"]}, root)
	if ps["ok"] != true {
		t.Fatal("the admin's private site", ps)
	}
	// An admin opens it to a tenant.
	if r := p.Execute(ctx, "site_access_update", D{"site": "anvil", "mode": "limited", "tenants": []any{"bob"}}, root); r["ok"] != true {
		t.Fatal("named a tenant", r)
	}
	// The other admin's code for that name now pairs nothing, for good.
	if code, _ := redeem(t, client, srv.URL, D{"token": str(stale["token"]), "csr": testCSR(t, key), "node": "pve3"}); code != 403 {
		t.Fatalf("a stale zone code: %d", code)
	}
	// The name is taken now, in any state.
	if r := p.Execute(ctx, "site_pair", D{"remote_lab_site": "anvil"}, root); obj(r["error"])["code"] != "conflict" {
		t.Fatal("a taken name", r)
	}

	// The agent gets its certificate and signs in; suspending the tenant
	// of the admin who paired it changes nothing.
	code, got := fetchCert(t, client, srv.URL, token, key)
	if code != 200 || got["site"] != "anvil" {
		t.Fatalf("fetch: %d %v", code, got)
	}
	leaf, node := leafOf(t, str(got["certificate"])), str(got["node"])
	pairing := p.pairingHandler(unlimited())
	if c := claimAs(pairing, node, leaf); c != 200 {
		t.Fatalf("sign-in: %d", c)
	}
	p.Store.Exec("UPDATE tenants SET status='suspended' WHERE n=?", zone.Owner)
	if c := claimAs(pairing, node, leaf); c != 200 {
		t.Fatalf("sign-in after the admin's tenant was suspended: %d", c)
	}

	// Its key is recorded.
	wg := "QUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUE="
	p.recordSiteKey(node, wg)
	if str(p.Store.SiteGet(siteKeysKind, strconv.Itoa(zone.ID))["key"]) != wg {
		t.Fatal("key not recorded")
	}

	// Revocation counts every tenant's machines on it.
	alice := int(num(find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "alice" })["n"]))
	for i, n := range []int{alice, bob} {
		p.Store.Put("machines", 10300+i, n, D{"vmid": 10300 + i, "tenant_n": n, "node": node})
	}
	// The exit node gets the zone's peer under zone_peers, with the
	// tenants it serves, and site_peers stays the private sites'.
	privateKey := "QkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkJCQkI="
	p.recordSiteKey(str(obj(ps["site"])["node"]), privateKey)
	state := D{}
	p.execution(ctx).addStarPeers(state)
	zp := dicts(state["zone_peers"])
	if len(zp) != 1 || zp[0]["public_key"] != wg || zp[0]["prefix"] != zone.Prefix || !equal(zp[0]["tenants"], []int{min(alice, bob), max(alice, bob)}) {
		t.Fatal("zone_peers", state["zone_peers"])
	}
	// The private site's owner is suspended above, so it has no peer at
	// all; it must not turn up as a zone either (len(zp) above).
	for _, sp := range dicts(state["site_peers"]) {
		if sp["public_key"] == wg {
			t.Fatal("the zone in site_peers", sp)
		}
	}
	r := p.Execute(ctx, "site_revoke", D{"site": "anvil", "confirm": "anvil"}, root)
	if r["state"] != siteRevoked || r["machines_kept"] != 2 {
		t.Fatal("revoke", r)
	}
	if c := claimAs(pairing, node, leaf); c != 403 {
		t.Fatalf("revoked sign-in: %d", c)
	}
	if p.Store.SiteGet(siteKeysKind, strconv.Itoa(zone.ID)) != nil {
		t.Fatal("the key stayed")
	}
	if state := (D{}); attempt(func() { p.execution(ctx).addStarPeers(state) }) != nil || state["zone_peers"] != nil {
		t.Fatal("a revoked zone kept its peer", state["zone_peers"])
	}
}

// #1648: a remote lab site's octet stays below 10.64, where the tenants' default
// networks start.
func TestALabZoneOctetStaysBelowTheDefaultNetworks(t *testing.T) {
	p, _ := fixture(t)
	p.Store.SitePut(privatePoolKind, privatePoolID, D{"next": lastZoneOctet})
	if o := p.Store.peekZoneOctet(nil, siteMarks{}); o != lastZoneOctet {
		t.Fatal("octet", o)
	}
	p.Store.SitePut(privatePoolKind, privatePoolID, D{"next": lastZoneOctet + 1})
	r := failureResult(attempt(func() { p.Store.peekZoneOctet(nil, siteMarks{}) }))
	if obj(r["error"])["code"] != "capacity_exhausted" {
		t.Fatal("past 63", r)
	}
	// A private site still takes 64 and up.
	if o := p.Store.peekPrivateOctet(nil, siteMarks{}, 1); o < 64 {
		t.Fatal("private", o)
	}
}
