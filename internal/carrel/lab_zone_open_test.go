package carrel

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// #1924: a tenant that may use a remote lab site sees each site's capacity, the
// home first; one that may not sees the home alone, as before.
func TestAnOpenLabZoneShowsItsOwnCapacity(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	// The fake answers every node with one inventory: without its name,
	// each node takes it as its own.
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			b.mu.Lock()
			defer b.mu.Unlock()
			inv := clone(b.inventory)
			delete(inv, "node")
			return inv, nil
		}
		return D{"status": "running"}, nil
	}
	ctx, bob := context.Background(), person("bob", false)
	app := NewApp(p, nil)
	sites := func() []string {
		out := app.Call(ctx, "capacity_get", D{}, bob)
		if failure(out)["code"] != nil {
			t.Fatal(string(encoded(out)))
		}
		names := []string{}
		for _, s := range dicts(obj(out["capacity"])["sites"]) {
			names = append(names, str(s["site"]))
		}
		return names
	}
	if got := sites(); len(got) != 0 {
		t.Fatal("a closed zone is listed", got)
	}
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	if got := sites(); strings.Join(got, ",") != p.home().Name+","+zone.Name {
		t.Fatal("each site", got)
	}
}

// #1924: a remote lab site whose node runs no snapshot plugin offers no snapshots:
// the catalog says so, and snapshot_create is refused at once rather than
// waiting for a plugin that never comes.
func TestALabZoneWithoutTheSnapshotPluginHasNoSnapshots(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	withSnapshotPlugin(t, p, b, nil)
	ctx, alice := context.Background(), person("alice", false)
	app := NewApp(p, nil)
	feature := func(name string) D {
		for _, st := range p.sites() {
			if st["name"] == name {
				return obj(obj(st["features"])["snapshot"])
			}
		}
		t.Fatal("not in the catalog", name)
		return nil
	}
	// Until the zone's agent reports, nothing is known and nothing closes.
	if feature(zone.Name)["available"] != true {
		t.Fatal("closed before the zone reported", feature(zone.Name))
	}
	node := pairedNodeName(zone.ID, "pve1")
	p.Hub.Hello(node, "s", AgentProtocol, "test", nil)
	p.Hub.Heartbeat(node, "s", uint64(time.Now().UnixNano()), nil)
	if f := feature(zone.Name); f["available"] != false || !strings.Contains(str(f["reason"]), "snapshot plugin") {
		t.Fatal("the zone's snapshots", f)
	}
	if feature(p.home().Name)["available"] != true {
		t.Fatal("the home lost its snapshots", feature(p.home().Name))
	}
	out := app.Call(ctx, "snapshot_create", D{"machine": "za", "name": "s1"}, alice)
	if f := failure(out); f["code"] != "unsupported" || !strings.Contains(str(f["message"]), zone.Name) {
		t.Fatal("snapshot_create on the zone", string(encoded(out)))
	}
	if isFault(out) {
		t.Fatal("a site's make-up counted as a fault", string(encoded(out)))
	}
	if ops := dicts(app.Call(ctx, "operation_list", D{}, alice)["operations"]); len(ops) != 0 {
		t.Fatal("a refused snapshot was queued", string(encoded(ops)))
	}
}

// #1923: the status page draws the resources of each site a member may use,
// under the site's name; with one site it names none.
func TestTheStatusPageShowsEachSiteTheMemberMayUse(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			b.mu.Lock()
			defer b.mu.Unlock()
			inv := clone(b.inventory)
			delete(inv, "node")
			return inv, nil
		}
		return D{"status": "running"}, nil
	}
	bob := person("bob", false)
	page := statusPageAs(t, p, bob, "text/html").Body.String()
	if strings.Contains(page, `class="sub site-name"`) {
		t.Fatal("one site is named")
	}
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	page = statusPageAs(t, p, bob, "text/html").Body.String()
	for _, name := range []string{p.home().Name, zone.Name} {
		if !strings.Contains(page, `<h3 class="sub site-name">`+name+`</h3>`) {
			t.Errorf("no group for %s", name)
		}
	}
	if n := strings.Count(page, `aria-label="vCPU"`); n != 2 {
		t.Errorf("%d vCPU meters, want 2", n)
	}
}

// #1941: a remote lab site offers image import once its agent reports its own
// fetch container ready, and only from the zone's first node; a private
// site's agent saying the same is never believed.
func TestALabZoneImportsImagesOnceItsFetcherIsReady(t *testing.T) {
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	feature := func() D {
		for _, st := range p.sites() {
			if st["name"] == zone.Name {
				return obj(obj(st["features"])["image_import"])
			}
		}
		t.Fatal("not in the catalog", zone.Name)
		return nil
	}
	if f := feature(); f["available"] != false || !strings.Contains(str(f["reason"]), "site file") {
		t.Fatal("a zone with no fetcher", f)
	}
	node := pairedNodeName(zone.ID, "pve1")
	hello := func(capabilities ...string) {
		p.Hub.Hello(node, "s", AgentProtocol, "test", nil, capabilities...)
		p.Hub.Heartbeat(node, "s", uint64(time.Now().UnixNano()), nil)
	}
	hello("stream")
	if feature()["available"] != false {
		t.Fatal("open without the fetch capability")
	}
	hello("stream", "fetch")
	if f := feature(); f["available"] != true {
		t.Fatal("the zone's fetcher is ready", f)
	}
	if !p.fetches(zone) {
		t.Fatal("fetches disagrees with the catalog")
	}
	// The same word from an untrusted site's agent counts for nothing.
	private := zone
	private.siteAttributes = siteAttributesOf(siteKindPrivate)
	if p.fetches(private) {
		t.Fatal("a private site's agent opened image import")
	}
}

// #1941: an ISO imported to a remote lab site is fetched and stored by the zone's
// own first node, and recorded on the zone.
func TestAnISOImportedToALabZoneGoesToTheZonesNode(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	node := pairedNodeName(zone.ID, "pve1")
	p.Hub.Hello(node, "s", AgentProtocol, "test", nil, "stream", "fetch")
	p.Hub.Heartbeat(node, "s", uint64(time.Now().UnixNano()), nil)
	var mu sync.Mutex
	targets := map[string]string{}
	b.call = func(r D, target string) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		switch op := str(r["op"]); op {
		case "fetch_start", "fetch_status", "fetch_store":
			targets[op] = target
			if op == "fetch_store" {
				return D{"state": "stored", "volume": "local:iso/" + str(r["volume"]), "size": 3000}, nil
			}
			return D{"state": "done", "received": 3000}, nil
		}
		return D{}, nil
	}
	runQueue(p)
	ctx, alice := context.Background(), person("alice", false)
	sum := strings.Repeat("ab", 32)
	r := p.Execute(ctx, "iso_import", D{"name": "netinst", "site": zone.Name, "url": "https://example.com/netinst.iso", "sha256": sum}, alice)
	op := awaitStateWithinMs(t, p, str(obj(r["operation"])["id"]), "succeeded")
	if image := obj(obj(op["result"])["image"]); image["state"] != "ready" {
		t.Fatal(op)
	}
	want := zone.first().Target
	mu.Lock()
	defer mu.Unlock()
	for _, step := range []string{"fetch_start", "fetch_status", "fetch_store"} {
		if targets[step] != want {
			t.Fatal(step, "went to", targets[step], "not the zone's node", want)
		}
	}
	if rec, ok := e2image(p, "netinst"); !ok || rec.Site != zone.Name {
		t.Fatal("the image's site", rec)
	}
}

// #1941: an installer on a remote lab site is told the zone's resolver, its
// gateway, not the lab's CT 101.
func TestAnInstallOnALabZoneUsesTheZonesResolver(t *testing.T) {
	if got := installInfo(D{"ip": "10.7.1.16"})["dns"]; got != "10.7.1.1" {
		t.Fatal("zone", got)
	}
	if got := installInfo(D{"ip": "10.200.3.16"})["dns"]; got != "10.200.0.2" {
		t.Fatal("lab", got)
	}
}
