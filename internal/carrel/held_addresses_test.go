package carrel

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Item 8 of #2009: Carrel makes no new virtual or public address, but a
// tenant keeps the ones it has. Tests that need one seed it as a site that
// handed it out before would have it.

// tenantOfSlug is the tenant number of a slug, such as a person's name.
func tenantOfSlug(p *Platform, slug string) int {
	for _, t := range p.Store.Tenants() {
		if t["slug"] == slug {
			return integer(t["n"])
		}
	}
	panic("no tenant " + slug)
}

// heldVIP gives tenant n a virtual address with no holder yet; vip_create
// then sets its machines, as on a site that made it before.
func heldVIP(p *Platform, n int, name string) {
	used := len(p.Store.Objects("vips", n))
	p.Store.Put("vips", "vip-"+name, n, vipRecord{ID: "vip-" + name, TenantN: n, Name: name, Address: fmt.Sprintf("10.200.%d.%d", n, 251+used), State: "ready", VMIDs: []int{}}.D())
}

// heldPublicIP gives tenant n a public address of the pool, unbound.
func heldPublicIP(p *Platform, n int, address string) {
	id := "ip-" + address
	p.Store.Put("public_ips", id, n, publicIP{ID: id, TenantN: n, Address: address, RequestID: "before", GrantedAt: time.Unix(1, 0).Unix()}.D())
}

// A public address request filed before #2009 can only be rejected: an
// approval would make a new address.
func TestALeftoverPublicIPRequestCanOnlyBeRejected(t *testing.T) {
	p, _ := fixture(t)
	p.Store.SitePut("public_pool", "netbox", D{"ranges": []any{D{"start": "203.0.113.10/24", "end": "203.0.113.11/24"}}})
	ctx, admin := context.Background(), person("root", true)
	p.Execute(ctx, "whoami", D{}, person("alice", false))
	p.Store.Put("requests", "old", 1, D{"id": "old", "kind": "public_ip", "status": "pending", "tenant_n": 1, "actor": "alice", "reason": "before", "created_at": 1})
	if r := p.Execute(ctx, "request_approve", D{"request_id": "old"}, admin); obj(r["error"])["code"] != "unsupported" {
		t.Fatalf("approve: %s", encoded(r))
	}
	if len(p.Store.Objects("public_ips", 1)) != 0 {
		t.Fatal("an approval made an address")
	}
	if r := p.Execute(ctx, "request_reject", D{"request_id": "old", "reason": "no longer offered"}, admin); obj(r["request"])["status"] != "rejected" {
		t.Fatalf("reject: %s", encoded(r))
	}
}
