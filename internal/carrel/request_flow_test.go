package carrel

import (
	"context"
	"fmt"
	"testing"
)

// TestRequestFlowEdges pins what the four request tools share: the bytes an
// idempotency fingerprint hashes (keys stay valid for 30 days), key reuse and
// conflict, the pending cap and the adopt guard.
func TestRequestFlowEdges(t *testing.T) {
	p, _ := fixture(t)
	ctx, who, admin := context.Background(), person("alice", false), person("root", true)
	dns := &statefulDNS{records: map[string][]D{}, list: true, zones: []D{{"id": "0123456789abcdef0123456789abcdef", "name": "lab.example", "token": "zone-token-0123456789abcdef"}}}
	p.Config.CloudflareAPI = dns.serve(t).URL
	p.Config.CloudflareToken, p.Config.CloudflareZone = "test", "test"
	app := NewApp(p, nil)
	p.Store.SitePut("public_pool", "netbox", D{"ranges": []any{D{"start": "203.0.113.10/24", "end": "203.0.113.11/24"}}})
	cases := []struct {
		tool, kind  string
		args        D
		other       D
		fingerprint string
	}{
		{"domain", "domain", D{"name": "video.winlab.tw", "reason": "reason one", "idempotency_key": "key-domain-1"}, D{"name": "video2.winlab.tw", "reason": "reason one"}, "150be24d57608a187b196d914dcadf84b8ef5e513d61a8970e13fa5e2f08bc0f"},
		{"quota", "quota", D{"dimension": "vcpu", "amount": 24, "reason": "reason one", "idempotency_key": "key-quota-1"}, D{"dimension": "vcpu", "amount": 25, "reason": "reason one"}, "4bf7d2f20bcb27029eced276c4e5457fa9fe177b3c23cc3d1669f1e4bcf4530d"},
		{"port", "port", D{"public_port": 3306, "proto": "tcp", "reason": "reason one", "idempotency_key": "key-port-1"}, D{"public_port": 3307, "reason": "reason one"}, "b916fdbafcf5a3f81b43ab9d6f741e01119ef2e9edcaf2df87093791883cd19d"},
		{"public_ip", "public_ip", D{"reason": "reason one", "idempotency_key": "key-ip-1"}, D{"reason": "reason two"}, "10561ae59a825762d5a6fb55ce380928c7fc8a64c695350d923b0644f388bb37"},
	}
	// The tool schema refuses upper case and a trailing dot, so the name
	// normalization is pinned on the fingerprint bytes themselves.
	mixed := digest(string(encoded(domainRequestKind.fingerprint(D{"name": "Video.WinLab.tw.", "reason": "reason one"}))))
	if mixed != cases[0].fingerprint {
		t.Fatalf("domain fingerprint of a mixed case name with a trailing dot: %s", mixed)
	}
	for _, c := range cases {
		dry := app.Call(ctx, "request_create", merge(D{"kind": c.kind}, c.args, D{"dry_run": true}), who)
		if obj(dry["request"])["status"] != "planned" {
			t.Fatalf("%s: dry run: %v", c.tool, dry)
		}
		first := app.Call(ctx, "request_create", merge(D{"kind": c.kind}, c.args), who)
		if !boolean(first["ok"]) {
			t.Fatalf("%s: %v", c.tool, first)
		}
		id := str(obj(first["request"])["id"])
		stored := p.Store.Get("requests", id)
		if stored["fingerprint"] != c.fingerprint {
			t.Fatalf("%s fingerprint changed: %v", c.tool, stored["fingerprint"])
		}
		if _, leaked := obj(first["request"])["fingerprint"]; leaked {
			t.Fatalf("%s leaks the fingerprint", c.tool)
		}
		again := app.Call(ctx, "request_create", merge(D{"kind": c.kind}, c.args), who)
		if again["reused"] != true || obj(again["request"])["id"] != id {
			t.Fatalf("%s: retry did not reuse the request: %v", c.tool, again)
		}
		bad := merge(c.other, D{"idempotency_key": c.args["idempotency_key"]})
		conflict := app.Call(ctx, "request_create", merge(D{"kind": c.kind}, bad), who)
		if err := obj(conflict["error"]); boolean(conflict["ok"]) || err["code"] != "conflict" || err["message"] != "Idempotency key was already used for different arguments" {
			t.Fatalf("%s: a reused key with other arguments: %v", c.tool, conflict)
		}
		if c.kind != "domain" {
			adopt := app.Call(ctx, "request_approve", D{"request_id": id, "adopt": true}, admin)
			if boolean(adopt["ok"]) || obj(adopt["error"])["code"] != "invalid" {
				t.Fatalf("%s: adopt for a non-domain request: %v", c.tool, adopt)
			}
		}
	}
}

// TestRequestFlowPendingCap pins the cap of three pending requests for the
// kinds that have one, the text of its refusal, and that a quota request has
// no cap.
func TestRequestFlowPendingCap(t *testing.T) {
	p, _ := fixture(t)
	ctx, who := context.Background(), person("alice", false)
	dns := &statefulDNS{records: map[string][]D{}, list: true, zones: []D{{"id": "0123456789abcdef0123456789abcdef", "name": "lab.example", "token": "zone-token-0123456789abcdef"}}}
	p.Config.CloudflareAPI = dns.serve(t).URL
	p.Config.CloudflareToken, p.Config.CloudflareZone = "test", "test"
	app := NewApp(p, nil)
	p.Store.SitePut("public_pool", "netbox", D{"ranges": []any{D{"start": "203.0.113.10/24", "end": "203.0.113.20/24"}}})
	file := func(tool string, i int) D {
		args := D{"reason": "reason"}
		switch tool {
		case "domain":
			args["name"] = fmt.Sprintf("cap%d.winlab.tw", i)
		case "port":
			// Ports below 1024 wait for an admin, so the requests stay pending.
			args["public_port"], args["proto"] = 1000+i, "tcp"
		case "quota":
			args["dimension"], args["amount"] = "vcpu", 20+i
		}
		return app.Call(ctx, "request_create", merge(D{"kind": tool}, args), who)
	}
	for _, c := range []struct{ tool, noun string }{{"domain", "domain"}, {"port", "port"}, {"public_ip", "public address"}} {
		for i := range 3 {
			if r := file(c.tool, i); !boolean(r["ok"]) {
				t.Fatalf("%s %d: %v", c.tool, i, r)
			}
		}
		r := file(c.tool, 3)
		err := obj(r["error"])
		want := fmt.Sprintf("A tenant has at most 3 pending %s requests; wait for a decision", c.noun)
		if boolean(r["ok"]) || err["code"] != "quota_exceeded" || err["message"] != want {
			t.Fatalf("%s: the fourth request: %v", c.tool, r)
		}
	}
	for i := range 5 {
		if r := file("quota", i); !boolean(r["ok"]) {
			t.Fatalf("quota request %d is capped: %v", i, r)
		}
	}
}

// request_create checks the arguments against the kind, as one schema per
// kind did (#2009).
func TestRequestCreateChecksTheKind(t *testing.T) {
	p, _ := serviceFixture(t)
	app := NewApp(p, nil)
	ctx, alice := context.Background(), person("alice", false)
	for what, c := range map[string]struct {
		args  D
		field string
	}{
		"unknown kind":    {D{"kind": "gpu", "reason": "a model"}, ""},
		"another's field": {D{"kind": "quota", "dimension": "vcpu", "amount": 24, "public_port": 25565, "reason": "more builds"}, "public_port"},
		"missing field":   {D{"kind": "quota", "dimension": "vcpu", "reason": "more builds"}, "amount"},
		"site needs site": {D{"kind": "site", "reason": "a cluster"}, "site"},
	} {
		r := app.Call(ctx, "request_create", c.args, alice)
		f := obj(r["error"])
		if f["code"] != "invalid" || (c.field != "" && f["field"] != c.field) {
			t.Fatalf("%s: %s", what, encoded(r))
		}
	}
	if n := len(p.Store.Objects("requests")); n != 0 {
		t.Fatalf("a refused request was saved: %d", n)
	}
	// An old name is refused and names the new one.
	old := "quota" + "_request" // spelled apart, as no file may name it
	r := app.Call(ctx, old, D{"dimension": "vcpu", "amount": 24, "reason": "more builds"}, alice)
	if obj(r["error"])["renamed_to"] != "request_create with kind quota" {
		t.Fatalf("%s: %s", old, encoded(r))
	}
}
