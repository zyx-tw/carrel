package carrel

import (
	"context"
	"testing"
)

// A site with no public address publishes nothing (#1252): ports, public
// addresses and published deployments are refused as unsupported, before
// anything is planned or allocated.
func TestNoPublicAddressRefusesPublicEntry(t *testing.T) {
	p, _ := serviceFixture(t)
	p.Config.PublicAddress = ""
	seedMachine(p, "web", 1001)
	runQueue(p)
	app := NewApp(p, nil)
	ctx, alice := context.Background(), person("alice", false)
	tcp := D{"publications": []any{D{"machine": "web", "protocol": "tcp", "port": 22}}}
	for what, r := range map[string]D{
		"port_create":              app.Call(ctx, "port_create", D{"machine": "web", "port": 22, "proto": "tcp"}, alice),
		"request_create public_ip": app.Call(ctx, "request_create", D{"kind": "public_ip", "reason": "a talk"}, alice),
		"request_create port":      app.Call(ctx, "request_create", D{"kind": "port", "public_port": 25565, "reason": "a game"}, alice),
		"deployment_plan":          app.Call(ctx, "deployment_plan", obj(copyValue(tcp)), alice),
		"deployment_apply":         app.Call(ctx, "deployment_apply", obj(copyValue(tcp)), alice),
	} {
		failure := obj(r["error"])
		if queued := obj(obj(r["operation"])["error"]); len(queued) > 0 {
			failure = queued
		}
		if failure["code"] != "unsupported" || failure["feature"] != "public_entry" {
			t.Fatalf("%s: %s", what, encoded(r))
		}
	}
	// The site's lack of an address does not stop a request for something
	// else (#2009): the gate is the kind's, not the tool's.
	assertOK(t, app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "more builds"}, alice))
	if ports := e(p).ports(1); len(ports) != 0 {
		t.Fatalf("allocated %s", encoded(ports))
	}
	// A NetBox range saved before is neither offered nor free (#1284).
	p.Store.SitePut("public_pool", "netbox", D{"ranges": []any{D{"start": "203.0.113.10/24", "end": "203.0.113.12/24"}}})
	pool := obj(obj(app.Call(ctx, "catalog_get", D{}, alice)["capabilities"])["public_ips"])
	if pool["offered"] != false || integer(pool["free"]) != 0 {
		t.Fatalf("public_ips %s", encoded(pool))
	}
}

func e(p *Platform) *Execution { return p.execution(context.Background()) }
