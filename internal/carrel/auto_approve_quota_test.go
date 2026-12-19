package carrel

// TestAutoApproveQuota pins which quota requests carrel approves by itself
// (PLAN 5.2, 5.3): from at least the default limit, at most half the default limit more, for at most 30 days,
// in a dimension the site can measure, with room left and storage at the ok
// watermark. The grant ends like an admin's: the previous limit comes back.

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAutoApproveQuota(t *testing.T) {
	p, _ := fixture(t)
	ctx, alice, bob, admin := context.Background(), person("alice", false), person("bob", false), person("root", true)
	app := NewApp(p, nil)
	days := func(n int) string { return time.Now().AddDate(0, 0, n).UTC().Format(time.RFC3339) }
	ask := func(who D, args D) D {
		r := app.Call(ctx, "request_create", merge(D{"kind": "quota"}, D{"reason": "a course project"}, args), who)
		if r["ok"] != true {
			t.Fatalf("quota request %v: %v", args, r)
		}
		return r
	}
	for _, c := range []struct {
		args   D
		want   string
		review string
	}{
		{D{"dimension": "vcpu", "amount": 25, "until": days(7)}, "pending", "at most 8"},
		{D{"dimension": "vcpu", "amount": 24}, "pending", "Give until"},
		{D{"dimension": "vcpu", "amount": 24, "until": days(31)}, "pending", "more than 30 days"},
		{D{"dimension": "domains", "amount": 12, "until": days(7)}, "pending", "only by an admin"},
		{D{"dimension": "ips", "amount": 12, "until": days(7)}, "pending", "only by an admin"},
		{D{"dimension": "vcpu", "amount": 24, "until": days(7)}, "approved", ""},
		// The grant above controls vCPU until it ends.
		{D{"dimension": "vcpu", "amount": 26, "until": days(7)}, "pending", "already controls"},
		{D{"dimension": "memory_mb", "amount": 32768 + 16384, "until": days(30)}, "approved", ""},
	} {
		r := ask(alice, c.args)
		req := obj(r["request"])
		if req["status"] != c.want || !strings.Contains(str(req["review"]), c.review) {
			t.Errorf("%v: status %v review %q, want %s %q", c.args, req["status"], req["review"], c.want, c.review)
		}
		if c.want == "pending" {
			app.Call(ctx, "request_reject", D{"request_id": req["id"]}, admin)
			continue
		}
		if req["decided_by"] != autoApprover || num(obj(obj(r["quota_after"])["limit"])[str(c.args["dimension"])]) != num(c.args["amount"]) {
			t.Errorf("%v: approved without the limit: %v", c.args, r)
		}
	}
	if q := obj(p.Store.TenantN(1)["quota"]); num(q["vcpu"]) != 24 || num(q["memory_mb"]) != 32768+16384 {
		t.Fatalf("limits after approval: %v", q)
	}
	// The end date restores the previous limit, as for an admin's grant.
	for _, r := range p.Store.Objects("requests", 1) {
		if r["status"] == "approved" {
			r["until"] = days(-1)
			p.Store.Put("requests", r["id"], 1, r)
		}
	}
	p.execution(ctx).ExpireGrants()
	if q := obj(p.Store.TenantN(1)["quota"]); num(q["vcpu"]) != 16 || num(q["memory_mb"]) != 32768 {
		t.Fatalf("limits after the end date: %v", q)
	}
	// A raise carrel gave cannot be renewed by itself at once.
	again := obj(ask(alice, D{"dimension": "vcpu", "amount": 24, "until": days(7)})["request"])
	if again["status"] != "pending" || !strings.Contains(str(again["review"]), "last 60 days") {
		t.Errorf("renewal right after the end date: %v", again)
	}
	app.Call(ctx, "request_reject", D{"request_id": again["id"]}, admin)
	// A limit an admin set below the default stays with an admin.
	bobT := p.Store.Tenant("user:bob")
	limits := obj(bobT["quota"])
	limits["machines"] = 4
	p.Store.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(limits)), bobT["n"])
	low := obj(ask(bob, D{"dimension": "machines", "amount": 8, "until": days(3)})["request"])
	if low["status"] != "pending" || !strings.Contains(str(low["review"]), "below the default") {
		t.Errorf("raise over a lowered limit: %v", low)
	}
	app.Call(ctx, "request_reject", D{"request_id": low["id"]}, admin)
	// An admin's limit ends a grant carrel gave: nothing is restored later.
	raised := obj(ask(bob, D{"dimension": "vcpu", "amount": 20, "until": days(7)})["request"])
	if raised["status"] != "approved" {
		t.Fatalf("bob's raise: %v", raised)
	}
	if r := app.Call(ctx, "quota_update", D{"tenant": "bob", "dimension": "vcpu", "amount": 2}, admin); r["ok"] != true {
		t.Fatalf("quota_update over an automatic grant: %v", r)
	}
	if got := p.Store.Get("requests", str(raised["id"])); got["status"] != "superseded" {
		t.Errorf("the automatic grant after quota_update: %v", got)
	}
	p.execution(ctx).ExpireGrants()
	if q := obj(p.Store.Tenant("user:bob")["quota"]); num(q["vcpu"]) != 2 {
		t.Errorf("bob's vCPU after quota_update: %v", q["vcpu"])
	}
	// An admin's own grant with an end date still blocks quota_update.
	asked := obj(ask(bob, D{"dimension": "memory_mb", "amount": 65536, "until": days(7)})["request"])
	app.Call(ctx, "request_approve", D{"request_id": asked["id"]}, admin)
	if r := app.Call(ctx, "quota_update", D{"tenant": "bob", "dimension": "memory_mb", "amount": 1024}, admin); r["ok"] == true {
		t.Errorf("quota_update over an admin's grant: %v", r)
	}
	// A dry run says what would happen.
	dry := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "disk_gb", "amount": 250, "until": days(3), "reason": "a course project", "dry_run": true}, bob)
	if dry["approval"] != "automatic" {
		t.Errorf("dry run: %v", dry)
	}
}

// TestAutoApproveQuotaFullStorage: storage past the ok watermark sends every
// quota request to an admin.
func TestAutoApproveQuotaFullStorage(t *testing.T) {
	p, b := fixture(t)
	b.inventory["storage"] = D{"total": 100 * GiB, "used": 75 * GiB}
	app := NewApp(p, nil)
	r := app.Call(context.Background(), "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 20, "until": time.Now().AddDate(0, 0, 3).UTC().Format(time.RFC3339), "reason": "a course project"}, person("alice", false))
	req := obj(r["request"])
	if req["status"] != "pending" || !strings.Contains(str(req["review"]), "watermark") {
		t.Fatalf("quota request with storage at the warning watermark: %v", r)
	}
}
