package carrel

// The decisions an admin takes on a request (PLAN 5.2, 5.3, backlog#37):
// request_approve replaces a grant carrel approved by itself, as quota_update
// does, and request_reject tells the member why.

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestApproveSupersedesAutoGrant(t *testing.T) {
	p, _ := fixture(t)
	ctx, alice, admin := context.Background(), person("alice", false), person("root", true)
	app := NewApp(p, nil)
	days := func(n int) string { return time.Now().AddDate(0, 0, n).UTC().Format(time.RFC3339) }
	ask := func(args D) D {
		r := app.Call(ctx, "request_create", merge(D{"kind": "quota"}, D{"reason": "a course project"}, args), alice)
		if r["ok"] != true {
			t.Fatalf("quota request %v: %v", args, r)
		}
		return obj(r["request"])
	}
	vcpu := func() float64 { return num(obj(p.Store.TenantN(1)["quota"])["vcpu"]) }

	auto := ask(D{"dimension": "vcpu", "amount": 24, "until": days(7)})
	if auto["status"] != "approved" || auto["decided_by"] != autoApprover {
		t.Fatalf("the small raise was not approved by carrel: %v", auto)
	}
	bigger := ask(D{"dimension": "vcpu", "amount": 30, "until": days(14)})
	if bigger["status"] != "pending" {
		t.Fatalf("the larger raise: %v", bigger)
	}

	// A dry run names the grant it would replace and changes nothing.
	dry := app.Call(ctx, "request_approve", D{"request_id": bigger["id"], "dry_run": true}, admin)
	if dry["ok"] != true || obj(dry["request"])["supersedes"] != auto["id"] || obj(dry["request"])["status"] != "planned_approval" {
		t.Fatalf("dry run: %v", dry)
	}
	if got := p.Store.Get("requests", str(auto["id"])); got["status"] != "approved" || vcpu() != 24 {
		t.Fatalf("the dry run wrote: %v, vcpu %v", got, vcpu())
	}

	r := app.Call(ctx, "request_approve", D{"request_id": bigger["id"]}, admin)
	if r["ok"] != true {
		t.Fatalf("request_approve over a grant carrel approved: %v", r)
	}
	if got := p.Store.Get("requests", str(auto["id"])); got["status"] != "superseded" || got["superseded_by"] != "root" {
		t.Errorf("the automatic grant after the approval: %v", got)
	}
	approved := p.Store.Get("requests", str(bigger["id"]))
	if approved["status"] != "approved" || approved["supersedes"] != auto["id"] || num(approved["previous_limit"]) != 16 || vcpu() != 30 {
		t.Errorf("the approved request: %v, vcpu %v", approved, vcpu())
	}

	// Its end date restores the limit from before the automatic grant, and
	// the superseded grant restores nothing.
	approved["until"] = days(-1)
	p.Store.Put("requests", approved["id"], 1, approved)
	p.execution(ctx).ExpireGrants()
	if vcpu() != 16 {
		t.Errorf("vcpu after the end date: %v, want the default 16", vcpu())
	}
	if got := p.Store.Get("requests", str(auto["id"])); got["status"] != "superseded" {
		t.Errorf("the superseded grant after expiry: %v", got)
	}
}

// TestApproveUnderAutoGrant approves a lasting limit below the automatic
// grant: it is compared with the limit before that grant, 32768.
func TestApproveUnderAutoGrant(t *testing.T) {
	p, _ := fixture(t)
	ctx, alice, admin := context.Background(), person("alice", false), person("root", true)
	app := NewApp(p, nil)
	until := time.Now().AddDate(0, 0, 7).UTC().Format(time.RFC3339)
	// The lasting raise waits for an admin; a short larger one comes after.
	lasting := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "memory_mb", "amount": 40000, "reason": "the course runs all term"}, alice)["request"])
	if lasting["status"] != "pending" {
		t.Fatalf("the lasting raise: %v", lasting)
	}
	auto := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "memory_mb", "amount": 32768 + 16384, "until": until, "reason": "a short test"}, alice)["request"])
	if auto["status"] != "approved" {
		t.Fatalf("the short raise: %v", auto)
	}
	if r := app.Call(ctx, "request_approve", D{"request_id": lasting["id"]}, admin); r["ok"] != true {
		t.Fatalf("approval below the automatic grant: %v", r)
	}
	if got := num(obj(p.Store.TenantN(1)["quota"])["memory_mb"]); got != 40000 {
		t.Errorf("memory_mb: %v", got)
	}
}

// TestApproveKeepsAdminGrant keeps the conflict for an end date an admin
// gave: only a grant carrel approved by itself gives way.
func TestApproveKeepsAdminGrant(t *testing.T) {
	p, _ := fixture(t)
	ctx, alice, admin := context.Background(), person("alice", false), person("root", true)
	app := NewApp(p, nil)
	until := time.Now().AddDate(0, 0, 7).UTC().Format(time.RFC3339)
	first := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 40, "until": until, "reason": "too large for carrel"}, alice)["request"])
	if r := app.Call(ctx, "request_approve", D{"request_id": first["id"]}, admin); r["ok"] != true {
		t.Fatalf("first approval: %v", r)
	}
	second := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 48, "reason": "more again"}, alice)["request"])
	r := app.Call(ctx, "request_approve", D{"request_id": second["id"]}, admin)
	if r["ok"] == true || !strings.Contains(str(obj(r["error"])["message"]), "expiring grant") {
		t.Errorf("approval over an admin's grant: %v", r)
	}
	if got := p.Store.Get("requests", str(first["id"])); got["status"] != "approved" {
		t.Errorf("the admin's grant: %v", got)
	}
}

func TestRejectReason(t *testing.T) {
	p, _ := fixture(t)
	ctx, alice, admin := context.Background(), person("alice", false), person("root", true)
	app := NewApp(p, nil)
	asked := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 40, "reason": "a course project"}, alice)["request"])
	why := "superseded by the 80 GB request"
	if r := app.Call(ctx, "request_reject", D{"request_id": asked["id"], "reason": why, "dry_run": true}, admin); r["ok"] != true {
		t.Fatalf("dry run: %v", r)
	}
	if got := p.Store.Get("requests", str(asked["id"])); got["status"] != "pending" || got["rejection_reason"] != nil {
		t.Fatalf("the dry run wrote: %v", got)
	}
	if r := app.Call(ctx, "request_reject", D{"request_id": asked["id"], "reason": why}, admin); r["ok"] != true {
		t.Fatalf("request_reject: %v", r)
	}
	// The member's default list keeps the reason on the decided row.
	list := app.Call(ctx, "request_list", D{}, alice)
	row := find(dicts(list["requests"]), func(r D) bool { return r["id"] == asked["id"] })
	if row["status"] != "rejected" || row["rejection_reason"] != why {
		t.Errorf("the member's row: %v", row)
	}
	// Without a reason a rejection works as before.
	other := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 41, "reason": "another try"}, alice)["request"])
	if r := app.Call(ctx, "request_reject", D{"request_id": other["id"]}, admin); r["ok"] != true || obj(r["request"])["rejection_reason"] != nil {
		t.Errorf("reject without a reason: %v", r)
	}
	// A too short reason is refused by the contract.
	third := obj(app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 42, "reason": "third try"}, alice)["request"])
	if r := app.Call(ctx, "request_reject", D{"request_id": third["id"], "reason": "no"}, admin); r["ok"] == true {
		t.Errorf("a 2 letter reason was taken: %v", r)
	}
}
