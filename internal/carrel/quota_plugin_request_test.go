package carrel

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// A member asks for more of a plugin's dimension (#2082): the request
// counts from the plugin's default, only an admin decides it, and an end
// date gives the default back.
func TestAPluginQuotaIsRequested(t *testing.T) {
	p, _, _ := withJobsPlugin(t, 2)
	app := NewApp(p, nil)
	ctx, alice, root := context.Background(), person("alice", false), person("root", true)
	soon := time.Now().AddDate(0, 0, 10).Format("2006-01-02")

	// The default (10 h) is the limit to beat, not nothing.
	low := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 5, "reason": "a training run"}, alice)
	if e := failure(low); e["code"] != "invalid" || e["current_limit"] != float64(10) {
		t.Fatalf("below the default: %s", encoded(low))
	}
	dry := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 20, "reason": "a training run", "dry_run": true}, alice)
	if dry["current_limit"] != float64(10) {
		t.Fatalf("dry run: %s", encoded(dry))
	}
	// A dimension no plugin and not carrel declares names the ones there are.
	bad := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "warp_drive", "amount": 5, "reason": "a training run"}, alice)
	allowed := []string{}
	_ = json.Unmarshal(encoded(failure(bad)["allowed"]), &allowed)
	if e := failure(bad); e["field"] != "dimension" || e["rule"] != "enum" || !slices.Contains(allowed, "gpu_hours") || !slices.Contains(allowed, "vcpu") {
		t.Fatalf("unknown dimension: %s", encoded(bad))
	}
	if r := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "GPU", "amount": 5, "reason": "a training run"}, alice); failure(r)["rule"] != "pattern" {
		t.Fatalf("not a dimension's name: %s", encoded(r))
	}
	if r := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 20, "reason": "a training run", "site": p.home().Name}, alice); failure(r)["field"] != "site" {
		t.Fatalf("a site: %s", encoded(r))
	}

	// Even small and with a date, an admin decides a plugin's dimension.
	asked := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 12, "reason": "a training run", "until": soon}, alice)
	if r := obj(asked["request"]); r["status"] != "pending" || !strings.Contains(str(r["review"]), "only by an admin") {
		t.Fatalf("pending: %s", encoded(asked))
	}
	assertOK(t, app.Call(ctx, "request_approve", D{"request_id": obj(asked["request"])["id"]}, root))
	if limit := obj(obj(member(p, "quota_get", D{})["quota"])["limit"])["gpu_hours"]; limit != float64(12) {
		t.Fatalf("approved limit %v", limit)
	}
	more := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 40, "reason": "a bigger run"}, alice)
	assertOK(t, app.Call(ctx, "request_reject", D{"request_id": obj(more["request"])["id"], "reason": "not this month"}, root))
	if limit := obj(obj(member(p, "quota_get", D{})["quota"])["limit"])["gpu_hours"]; limit != float64(12) {
		t.Fatalf("rejected changed the limit to %v", limit)
	}

	// At the end date the tenant follows the plugin's default again.
	r := p.Store.Get("requests", str(obj(asked["request"])["id"]))
	r["until"] = time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	p.Store.Put("requests", r["id"], integer(r["tenant_n"]), r)
	p.execution(ctx).ExpireGrants()
	if limit := obj(obj(member(p, "quota_get", D{})["quota"])["limit"])["gpu_hours"]; limit != float64(10) {
		t.Fatalf("after the end date: %v", limit)
	}
}

// The operator hears of a plugin quota request as of any other (#2060).
func TestOperatorWebhookTellsAPluginQuotaRequest(t *testing.T) {
	p, _, _ := withJobsPlugin(t, 2)
	op := &receiver{status: 204}
	srv := httptest.NewServer(op)
	defer srv.Close()
	p.Config.OperatorWebhook = &OperatorWebhook{URL: srv.URL, Secret: "whsec_" + strings.Repeat("QUJD", 8)}
	app := NewApp(p, nil)
	ctx := context.Background()
	assertOK(t, app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "gpu_hours", "amount": 30, "reason": "thesis experiments"}, person("alice", false)))
	p.deliverOperator(ctx)
	if op.count() != 1 || !strings.Contains(op.bodies[0], "quota gpu_hours from 10 to 30 (uses 0)") || !strings.Contains(op.bodies[0], "thesis experiments") {
		t.Fatalf("operator: %v", op.bodies)
	}
}
