package carrel

import (
	"context"
	"slices"
	"testing"
	"time"
)

// An admin sets a plugin dimension's limit with quota_update and clears it
// with a null amount, so the tenant follows the plugin's default (#2084).
func TestAdminSetsAndClearsAPluginQuota(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	app := NewApp(p, nil)
	ctx, root := context.Background(), person("root", true)
	update := func(a D) D { return app.Call(ctx, "quota_update", merge(D{"tenant": "alice"}, a), root) }
	full := func() D { return member(p, "quota_get", D{"detail": "full"}) }
	limit := func() any { return obj(obj(full()["quota"])["limit"])["gpu_hours"] }

	// Nobody changed it: quota_get names the default and that it is followed.
	q := full()
	if obj(q["defaults"])["gpu_hours"] != float64(10) || !slices.Contains(strs(q["following_default"]), "gpu_hours") {
		t.Fatalf("defaults: %s", encoded(q))
	}
	if _, core := obj(q["defaults"])["vcpu"]; core {
		t.Fatalf("a core dimension has a plugin default: %s", encoded(q))
	}

	// root is not a member of alice: tenant_list, the admin form's source,
	// still names the defaults, the titles and what alice follows.
	list := app.Call(ctx, "tenant_list", D{"detail": "full"}, root)
	row := find(dicts(list["tenants"]), func(t D) bool { return t["slug"] == "alice" })
	if obj(list["defaults"])["gpu_hours"] != float64(10) || obj(list["titles"])["gpu_hours"] != "GPU hours" || !slices.Contains(strs(row["following_default"]), "gpu_hours") {
		t.Fatalf("tenant_list: %s", encoded(list))
	}
	if short := app.Call(ctx, "tenant_list", D{}, root); short["titles"] != nil || short["defaults"] != nil {
		t.Fatalf("tenant_list summary: %s", encoded(short))
	}

	r := update(D{"dimension": "gpu_hours", "amount": 20})
	assertOK(t, r)
	list = app.Call(ctx, "tenant_list", D{"detail": "full"}, root)
	row = find(dicts(list["tenants"]), func(t D) bool { return t["slug"] == "alice" })
	if r["default_limit"] != float64(10) || limit() != float64(20) || slices.Contains(strs(full()["following_default"]), "gpu_hours") || slices.Contains(strs(row["following_default"]), "gpu_hours") {
		t.Fatalf("set: %s, limit %v", encoded(r), limit())
	}

	// Three jobs of 4 h use 12 h: neither a limit of 3 nor the default holds them.
	for _, n := range []string{"a", "b", "c"} {
		succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": n, "wait_seconds": 5}))
	}
	if r := update(D{"dimension": "gpu_hours", "amount": 3}); failure(r)["code"] != "conflict" {
		t.Fatalf("below usage: %s", encoded(r))
	}
	if r := update(D{"dimension": "gpu_hours", "amount": nil}); failure(r)["code"] != "conflict" || limit() != float64(20) {
		t.Fatalf("clear below usage: %s", encoded(r))
	}
	// The jobs end having used 1 h each: 3 h fits the default.
	for _, n := range []string{"a", "b", "c"} {
		u.set("jobs/job/10100/"+n, D{"gpu_hours": 1}, true)
	}
	refreshUsage(p)

	// A dry run shows the default and writes nothing; the real one clears it.
	dry := update(D{"dimension": "gpu_hours", "amount": nil, "dry_run": true})
	if obj(obj(dry["quota_after"])["limit"])["gpu_hours"] != float64(10) || limit() != float64(20) {
		t.Fatalf("dry run: %s, limit %v", encoded(dry), limit())
	}
	assertOK(t, update(D{"dimension": "gpu_hours", "amount": nil}))
	alice := find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "alice" })
	if _, kept := obj(alice["quota"])["gpu_hours"]; kept || limit() != float64(10) || !slices.Contains(strs(full()["following_default"]), "gpu_hours") {
		t.Fatalf("cleared: %v, %s", limit(), encoded(alice["quota"]))
	}

	// carrel's own dimensions have no default to go back to.
	if e := failure(update(D{"dimension": "vcpu", "amount": nil})); e["field"] != "amount" || e["code"] != "invalid" {
		t.Fatalf("clear vcpu: %s", encoded(e))
	}
	if e := failure(update(D{"dimension": "warp_drive", "amount": 5})); e["field"] != "dimension" || e["rule"] != "enum" {
		t.Fatalf("unknown dimension: %s", encoded(e))
	}
	if e := failure(update(D{"dimension": "gpu_hours", "amount": 5, "site": p.home().Name})); e["field"] != "site" {
		t.Fatalf("a site: %s", encoded(e))
	}

	// An admin's grant with an end date still controls the dimension.
	soon := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	asked := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 30, "reason": "a run", "until": soon}, person("alice", false))
	assertOK(t, app.Call(ctx, "request_approve", D{"request_id": obj(asked["request"])["id"]}, root))
	if r := update(D{"dimension": "gpu_hours", "amount": nil}); failure(r)["code"] != "conflict" || limit() != float64(30) {
		t.Fatalf("over an expiring grant: %s", encoded(r))
	}
}
