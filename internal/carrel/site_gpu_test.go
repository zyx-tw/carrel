package carrel

import (
	"context"
	"strings"
	"testing"
)

// gpuZone is labZoneFixture's zone open to every tenant, offering 2 A100s.
func gpuZone(t *testing.T, gpus string) (*Platform, site) {
	t.Helper()
	p, _, zone, _, _ := labZoneFixture(t, siteActive)
	setAttributes(t, p.Store, zone.ID, `{"placement":"access","link":"star","trust":"trusted","capabilities":{"gpus":`+gpus+`}}`)
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteOpen})
	for _, s := range p.Sites() {
		if s.Name == zone.Name {
			return p, s
		}
	}
	t.Fatal("the zone is not live")
	return nil, site{}
}

// #1648: placement keeps the sites that offer the GPU a request asks for.
// None attaches a GPU yet, so every request with gpu is refused: by
// capacity when no usable site offers it, as unsupported when one does.
func TestAGPURequestIsPlacedOrRefused(t *testing.T) {
	p, zone := gpuZone(t, `[{"model":"a100","count":2,"mode":"passthrough"}]`)
	if !zone.offers(gpuNeed{"a100", 2}) || zone.offers(gpuNeed{"a100", 3}) || zone.offers(gpuNeed{"h100", 1}) {
		t.Fatal("offers", zone.Capabilities)
	}
	e := p.execution(context.Background())
	bob := p.Store.TenantN(2)
	for _, c := range []struct {
		a    D
		code string
	}{
		{D{"gpu": D{"model": "a100"}}, "unsupported"},
		{D{"gpu": D{"model": "a100", "count": 2}}, "unsupported"},
		{D{"gpu": D{"model": "a100", "count": 3}}, "capacity_exhausted"},
		{D{"gpu": D{"model": "h100"}}, "capacity_exhausted"},
		// The home site offers no GPU, whatever the zone has.
		{D{"gpu": D{"model": "a100"}, "site": p.home().Name}, "capacity_exhausted"},
	} {
		f := failOf(func() { e.refuseGPU(bob, c.a) })
		if f["code"] != c.code || f["recovery"] != "revise_request" {
			t.Fatal(c.a, f)
		}
		if c.code == "unsupported" && (len(arr(f["sites"])) != 1 || arr(f["sites"])[0] != zone.Name) {
			t.Fatal("the offering site", f)
		}
		if c.code == "capacity_exhausted" && len(dicts(f["sites"])) == 0 {
			t.Fatal("the refusal names no site", f)
		}
	}
	// A request without gpu is placed as before.
	if f := failOf(func() { e.refuseGPU(bob, D{"name": "x"}) }); f != nil {
		t.Fatal(f)
	}
	// A closed zone is not offered: bob cannot use it.
	p.Store.SitePut(siteAccessKind, zone.Name, D{"mode": siteLimited})
	if f := failOf(func() { e.refuseGPU(bob, D{"gpu": D{"model": "a100"}}) }); f["code"] != "capacity_exhausted" {
		t.Fatal("a closed zone was offered", f)
	}
}

// catalog_get shows each site's capabilities, empty lists for none.
func TestTheCatalogShowsCapabilities(t *testing.T) {
	p, zone := gpuZone(t, `[{"model":"a100","count":2}]`)
	e := p.execution(context.Background())
	for _, s := range e.catalogSites(p.Store.TenantN(2)) {
		c := obj(s["capabilities"])
		gpus, dpus := dicts(c["gpus"]), c["dpus"]
		switch s["name"] {
		case zone.Name:
			if len(gpus) != 1 || gpus[0]["model"] != "a100" || integer(gpus[0]["count"]) != 2 || gpus[0]["mode"] != "undecided" {
				t.Fatal("zone", c)
			}
		default:
			if c["gpus"] == nil || len(gpus) != 0 || dpus == nil {
				t.Fatal(s["name"], c)
			}
		}
	}
}

// machine_create takes gpu and fails with what each site offers, leaving
// no machine behind.
func TestMachineCreateWithAGPUIsRefused(t *testing.T) {
	p, _, _, _, _ := labZoneFixture(t, siteActive)
	runQueue(p)
	app := NewApp(p, nil)
	before := len(p.Store.Objects("machines"))
	out := app.Call(context.Background(), "machine_create", D{"name": "g1", "gpu": D{"model": "a100", "count": 1}}, person("bob", false))
	f := failure(out)
	if f["code"] != "capacity_exhausted" || !strings.Contains(str(f["message"]), "1 a100") {
		t.Fatal(string(encoded(out)))
	}
	if len(p.Store.Objects("machines")) != before {
		t.Fatal("a refused request left a machine")
	}
	out = app.Call(context.Background(), "machine_create", D{"name": "g2", "gpu": D{"model": "a100", "count": 0}}, person("bob", false))
	if failure(out)["code"] != "invalid" {
		t.Fatal("count 0", string(encoded(out)))
	}
}

// Through machine_create: a zone that offers the GPU is refused as
// unsupported, a site the tenant cannot use as unknown; no machine is left.
func TestMachineCreateOnAGPUZoneIsUnsupported(t *testing.T) {
	p, zone := gpuZone(t, `[{"model":"a100","count":2}]`)
	runQueue(p)
	app := NewApp(p, nil)
	before := len(p.Store.Objects("machines"))
	out := app.Call(context.Background(), "machine_create", D{"name": "g1", "gpu": D{"model": "a100"}}, person("bob", false))
	if f := failure(out); f["code"] != "unsupported" || !strings.Contains(str(f["message"]), zone.Name) {
		t.Fatal(string(encoded(out)))
	}
	out = app.Call(context.Background(), "machine_create", D{"name": "g2", "site": "nowhere", "gpu": D{"model": "a100"}, "ssh_keys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIATestAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA test"}}, person("bob", false))
	if f := failure(out); f["code"] != "invalid" || !strings.Contains(str(f["message"]), "Unknown site") {
		t.Fatal(string(encoded(out)))
	}
	if len(p.Store.Objects("machines")) != before {
		t.Fatal("a refused request left a machine")
	}
}
