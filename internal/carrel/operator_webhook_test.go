package carrel

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestOperatorWebhookTellsPendingRequestsOnce pins #2060: a request an admin
// decides reaches the operator's URL once, signed, with who, what, why, the
// tenant's quota and the site's room; an automatic approval, a dry run and a
// request decided before delivery are not told; and no tenant webhook sees
// it.
func TestOperatorWebhookTellsPendingRequestsOnce(t *testing.T) {
	p, _ := fixture(t)
	p.Config.ServiceEnvKey = testEnvKey
	op := &receiver{status: 204}
	opSrv := httptest.NewServer(op)
	defer opSrv.Close()
	tenantHook := &receiver{status: 204}
	tenantSrv := httptest.NewTLSServer(tenantHook)
	defer tenantSrv.Close()
	allowLoopback(t, tenantSrv)
	secret := "whsec_" + strings.Repeat("QUJD", 8)
	p.Config.OperatorWebhook = &OperatorWebhook{URL: opSrv.URL + "/carrel", Secret: secret}
	app := NewApp(p, nil)
	ctx, alice, admin := context.Background(), person("alice", false), person("root", true)
	// alice listens to every event of her tenant.
	assertOK(t, app.Call(ctx, "webhook_create", D{"url": tenantSrv.URL + "/hook"}, alice))

	// A dry run and an automatic approval (a small increase with a date)
	// need nobody.
	app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "a dry run", "dry_run": true}, alice)
	auto := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "machines", "amount": 9, "reason": "one more box", "until": time.Now().AddDate(0, 0, 10).Format("2006-01-02")}, alice)
	if obj(auto["request"])["status"] != "approved" {
		t.Fatalf("automatic: %s", encoded(auto))
	}
	// One request an admin decides, and one decided before delivery.
	pending := app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "training runs"}, alice)
	if obj(pending["request"])["status"] != "pending" {
		t.Fatalf("pending: %s", encoded(pending))
	}
	gone := app.Call(ctx, "request_create", D{"kind": "public_ip", "reason": "a public game server"}, alice)
	app.Call(ctx, "request_reject", D{"request_id": obj(gone["request"])["id"], "reason": "not now"}, admin)

	p.deliverOperator(ctx)
	p.deliverPass(ctx)
	if op.count() != 1 {
		t.Fatalf("operator deliveries: %d: %v", op.count(), op.bodies)
	}
	req, body := op.got[0], op.bodies[0]
	var sec int64
	_ = json.Unmarshal([]byte(req.Header.Get("webhook-timestamp")), &sec)
	if want := webhookSignature(secret, req.Header.Get("webhook-id"), sec, []byte(body)); req.Header.Get("webhook-signature") != want {
		t.Fatalf("signature %q, want %q", req.Header.Get("webhook-signature"), want)
	}
	var event D
	_ = json.Unmarshal([]byte(body), &event)
	data := obj(event["data"])
	r := obj(data["request"])
	if event["type"] != "request.pending" || r["id"] != obj(pending["request"])["id"] || r["reason"] != "training runs" || data["tenant"] != "alice" || data["actor_username"] == "" {
		t.Fatalf("event: %s", body)
	}
	if obj(obj(data["quota"])["limit"])["vcpu"] == nil || obj(obj(data["quota"])["used"])["vcpu"] == nil {
		t.Fatalf("quota: %s", body)
	}
	if obj(data["site_remaining"])["vcpu"] == nil || obj(data["site_remaining_if_used"])["vcpu"] == nil {
		t.Fatalf("site room: %s", body)
	}
	if s := str(data["summary"]); !strings.Contains(s, "quota vcpu from") || !strings.Contains(s, "training runs") || !strings.Contains(s, "vcpu left") {
		t.Fatalf("summary: %q", s)
	}
	// Told once: another pass and a decision send nothing more.
	app.Call(ctx, "request_approve", D{"request_id": r["id"]}, admin)
	p.deliverOperator(ctx)
	if op.count() != 1 {
		t.Fatalf("told again: %v", op.bodies)
	}
	// The site's events stay in its own log: no tenant's log, so no tenant
	// webhook or stream, holds one.
	rows := p.Store.Rows("SELECT tenant FROM events WHERE type LIKE 'request.%'")
	if len(rows) == 0 {
		t.Fatal("no request event")
	}
	for _, row := range rows {
		if integer(row["tenant"]) != operatorLog {
			t.Fatalf("a request event in a tenant's log: %s", encoded(rows))
		}
	}
	for _, b := range tenantHook.bodies {
		if strings.Contains(b, "request") {
			t.Fatalf("a tenant webhook got a site event: %s", b)
		}
	}
}

// TestOperatorWebhookRetriesThenMovesOn pins the order and the retries: a
// failing endpoint gets the same event again, the cursor survives in the
// site table, and nothing is told when no URL is set.
func TestOperatorWebhookRetriesThenMovesOn(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	ctx, alice := context.Background(), person("alice", false)
	// No operator webhook: no site event either.
	app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 24, "reason": "nobody to tell"}, alice)
	if rows := p.Store.Rows("SELECT id FROM events WHERE tenant=0"); len(rows) != 0 {
		t.Fatalf("site events without a webhook: %d", len(rows))
	}
	op := &receiver{status: 500}
	srv := httptest.NewServer(op)
	defer srv.Close()
	p.Config.OperatorWebhook = &OperatorWebhook{URL: srv.URL, Secret: "whsec_" + strings.Repeat("QUJD", 8)}
	app.Call(ctx, "request_create", D{"kind": "quota", "dimension": "disk_gb", "amount": 400, "reason": "datasets"}, alice)
	p.deliverOperator(ctx)
	if op.count() != 1 {
		t.Fatalf("deliveries: %d", op.count())
	}
	// It waits out the backoff, then the same event goes again.
	st := p.Store.SiteGet(operatorStateKind, "state")
	st["next_attempt_at"] = 0
	p.Store.SitePut(operatorStateKind, "state", st)
	op.status = 204
	p.deliverOperator(ctx)
	if op.count() != 2 || op.got[0].Header.Get("webhook-id") != op.got[1].Header.Get("webhook-id") {
		t.Fatalf("retry: %d", op.count())
	}
	p.deliverOperator(ctx)
	if op.count() != 2 {
		t.Fatal("delivered twice")
	}
}

func TestOperatorWebhookConfig(t *testing.T) {
	for _, c := range []struct {
		hook OperatorWebhook
		ok   bool
	}{
		{OperatorWebhook{URL: "https://ops.example/carrel", Secret: "whsec_" + strings.Repeat("QUJD", 8)}, true},
		{OperatorWebhook{URL: "http://10.0.0.5:9000/carrel", Secret: "whsec_" + strings.Repeat("QUJD", 8)}, true},
		{OperatorWebhook{URL: "ftp://ops.example", Secret: "whsec_" + strings.Repeat("QUJD", 8)}, false},
		{OperatorWebhook{URL: "https://ops.example", Secret: "short"}, false},
		{OperatorWebhook{URL: "https://ops.example", Secret: "whsec_QUJD"}, false},
	} {
		if err := c.hook.check(); (err == nil) != c.ok {
			t.Fatalf("%+v: %v", c.hook, err)
		}
	}
}
