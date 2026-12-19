package carrel

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The operator webhook (#2060): when a member files a request that an admin
// decides, the site posts it to the URL its config names, signed as tenant
// webhooks are (Standard Webhooks). The operator's own agent can then tell
// them who asks for what, why, what the tenant uses now and what the site
// has left, without anyone watching the Requests page.
//
// The events live in the site's own log, tenant 0 of the events table: a
// tenant starts at 1, so no tenant webhook or event stream reads them.

// OperatorWebhook is where the site tells its operator about requests.
type OperatorWebhook struct {
	// URL receives a POST per event. http is allowed: the operator names
	// it, unlike a member's webhook, so it may be a private address.
	URL string `json:"url"`
	// Secret signs each delivery: whsec_ and at least 24 bytes in standard
	// base64, as webhook_create hands out.
	Secret string `json:"secret"`
}

const (
	// operatorLog is the tenant number of the site's own events.
	operatorLog       = 0
	operatorStateKind = "operator_webhook"
)

func (o *OperatorWebhook) check() error {
	u, err := url.Parse(o.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("operator_webhook: url must be an http or https URL with no user")
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(o.Secret, "whsec_"))
	if !strings.HasPrefix(o.Secret, "whsec_") || err != nil || len(key) < 24 {
		return fmt.Errorf("operator_webhook: secret must be whsec_ and at least 24 bytes in standard base64")
	}
	return nil
}

// tellOperator records that request r waits for an admin. Only a request
// that is still pending once filed is told: a dry run, a reused idempotency
// key and an automatic approval are not.
func (e *Execution) tellOperator(r, w D) {
	if e.P.Config.OperatorWebhook == nil || r["status"] != "pending" {
		return
	}
	name := str(w["username"])
	if a := accountGet(e.S, str(w["sub"])); name == "" && a != nil {
		name = str(a["username"])
	}
	e.emit(operatorLog, "request.pending", D{"request": r["id"], "actor_username": firstNonEmpty(name, str(w["sub"]))})
	// Inside a transaction the delivery may wake before the commit; its
	// 15 second round sends it then.
	e.P.events.notify()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

var operatorClient = &http.Client{Timeout: webhookTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// deliverOperator sends the operator the site's waiting events in order, one
// at a time, retried with webhookBackoff. Its cursor lives in the site
// table, so a restart neither repeats nor loses one.
func (p *Platform) deliverOperator(ctx context.Context) {
	hook := p.Config.OperatorWebhook
	if hook == nil {
		return
	}
	st := p.Store.SiteGet(operatorStateKind, "state")
	if st == nil {
		st = D{"cursor": 0}
	}
	if num(st["next_attempt_at"]) > now() {
		return
	}
	save := func(fields D) {
		for k, v := range fields {
			st[k] = v
		}
		p.writer.Lock()
		defer p.writer.Unlock()
		p.Store.SitePut(operatorStateKind, "state", st)
	}
	for range webhookBatch {
		rows := p.Store.eventsAfter(operatorLog, int64(integer(st["cursor"])), 1)
		if len(rows) == 0 || ctx.Err() != nil {
			return
		}
		row := rows[0]
		eid := integer(row["id"])
		event := p.operatorEvent(ctx, row)
		if event == nil {
			// Decided, withdrawn or gone before it was sent: nothing to tell.
			save(D{"cursor": eid, "attempts": 0, "next_attempt_at": 0})
			continue
		}
		status, err := post(ctx, operatorClient, hook.URL, []string{hook.Secret}, event)
		delivery := D{"event": event["id"], "status": status, "at": now()}
		if err == nil && status >= 200 && status < 300 {
			save(D{"cursor": eid, "attempts": 0, "next_attempt_at": 0, "last_delivery": delivery})
			continue
		}
		if err != nil {
			delivery["error"] = "the endpoint could not be reached"
		}
		attempts := integer(st["attempts"]) + 1
		if attempts >= len(webhookBackoff) {
			slog.Warn("operator_webhook_gave_up", "event", event["id"], "status", status)
			save(D{"cursor": eid, "attempts": 0, "next_attempt_at": 0, "last_delivery": delivery})
			continue
		}
		save(D{"attempts": attempts, "next_attempt_at": now() + webhookBackoff[attempts].Seconds(), "last_delivery": delivery})
		return
	}
}

// operatorEvent is what the operator gets for one event of the site's log,
// read when it is sent: the request as it stands, the tenant's quota now and
// the site's room. Nil when the request no longer waits.
func (p *Platform) operatorEvent(ctx context.Context, row D) D {
	var data D
	_ = json.Unmarshal([]byte(str(row["data"])), &data)
	e := p.execution(ctx)
	r := p.Store.Get("requests", str(data["request"]))
	if r == nil || r["status"] != "pending" {
		return nil
	}
	t := p.Store.TenantN(integer(r["tenant_n"]))
	if t == nil {
		return nil
	}
	out := D{
		"request":        without(publicRequests([]D{r})[0], "tenant_n", "actor"),
		"tenant":         t["slug"],
		"actor_username": data["actor_username"],
		"url":            strings.TrimRight(p.Config.Origin, "/") + "/admin",
	}
	var q D
	// A quota request for one site is about that site's limit.
	if attempt(func() { q = e.Quota(t, str(r["site"])) }) == nil {
		out["quota"] = D{"used": q["used"], "limit": q["limit"], "units": q["units"]}
	}
	var room D
	if attempt(func() { room = e.labCapacity() }) == nil {
		left := D{}
		for k, v := range obj(room["allocatable"]) {
			left[k] = obj(v)["remaining"]
		}
		out["site_remaining"] = left
		// A quota is a ceiling, not a reservation: this is what the site
		// has left if the tenant uses all of the new limit.
		if r["kind"] == "quota" && q != nil {
			dim := str(r["dimension"])
			if key, per := siteRoomOf(dim); key != "" && left[key] != nil {
				more := (num(r["amount"]) - num(obj(q["used"])[dim])) / per
				out["site_remaining_if_used"] = D{key: num(left[key]) - max(0, more)}
			}
		}
	}
	out["summary"] = operatorSummary(r, out)
	// The id names the request, not the row: a store restored from a backup
	// numbers its events again, and a receiver that drops a repeated id must
	// not drop a new request.
	return D{"id": "evt_" + str(row["type"]) + "_" + str(r["id"]), "type": row["type"], "timestamp": eventTime(row["at"]), "data": out}
}

// siteRoomOf maps a quota dimension to the site's allocatable key and the
// divisor from the quota's unit to the site's.
func siteRoomOf(dim string) (string, float64) {
	switch dim {
	case "vcpu":
		return "vcpu", 1
	case "memory_mb":
		return "memory_gib", 1024
	case "disk_gb":
		return "disk_gib", 1
	}
	return "", 1
}

// operatorSummary is one line for a person: who asks for what.
func operatorSummary(r, out D) string {
	who := str(out["actor_username"])
	if out["tenant"] != who {
		who += " (" + str(out["tenant"]) + ")"
	}
	what := str(r["kind"])
	switch r["kind"] {
	case "quota":
		what = fmt.Sprintf("quota %s up to %v", str(r["dimension"]), r["amount"])
		if q := obj(out["quota"]); q != nil {
			what = fmt.Sprintf("quota %s from %v to %v (uses %v)", str(r["dimension"]), obj(q["limit"])[str(r["dimension"])], r["amount"], obj(q["used"])[str(r["dimension"])])
		}
	case "domain":
		what = "the domain " + str(r["name"])
	case "port":
		what = "a public port"
		if r["public_port"] != nil {
			what = fmt.Sprintf("public port %v", r["public_port"])
		}
	case "public_ip":
		what = "a public IP address"
	case "site":
		what = "the site " + str(r["site"])
	case privateSiteRequest, labZoneRequest:
		what = "a paired site on node " + str(r["node"])
	}
	// The tenant's use of what it asks for, where a quota counts it.
	if dim := map[string]string{"domain": "domains", "port": "public_ports", "public_ip": "ips"}[str(r["kind"])]; dim != "" {
		if q := obj(out["quota"]); q != nil {
			what += fmt.Sprintf(" (uses %v of %v %s)", obj(q["used"])[dim], obj(q["limit"])[dim], dim)
		}
	}
	line := fmt.Sprintf("%s asks for %s: %s", who, what, str(r["reason"]))
	if key, _ := siteRoomOf(str(r["dimension"])); r["kind"] == "quota" && key != "" {
		if left, ok := obj(out["site_remaining"])[key]; ok {
			line += fmt.Sprintf(". The site has %v %s left", round2(num(left)), key)
			if after, ok := obj(out["site_remaining_if_used"])[key]; ok {
				line += fmt.Sprintf(", %v if all of the new limit is used", round2(num(after)))
			}
		}
	}
	return line
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// post sends one event to url, signed with each secret, and returns the
// HTTP status.
func post(ctx context.Context, client *http.Client, target string, secrets []string, event D) (int, error) {
	body := encoded(D{"type": event["type"], "timestamp": event["timestamp"], "data": event["data"]})
	id, ts := str(event["id"]), time.Now().Unix()
	signatures := []string{}
	for _, secret := range secrets {
		signatures = append(signatures, webhookSignature(secret, id, ts, body))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "carrel-webhooks")
	req.Header.Set("webhook-id", id)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("webhook-signature", strings.Join(signatures, " "))
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.StatusCode, nil
}
