package carrel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Reports from inside a private network (#1609). A box behind a firewall
// that drops every connection from outside cannot be checked by the main
// site, so it reports instead: every orgReportEvery it posts its version,
// health, certificate expiry and capacity to the main site's
// POST /v1/orgs/report. Nothing is ever sent the other way.
//
// The box makes its own report key, keeps it in a 0600 file beside its
// database, and sends it as a bearer token. The main site keeps only its
// SHA-256. A key the main site does not know is held as pending on the
// organization whose origin the report names, with a fingerprint (the first
// 12 hex digits of the SHA-256) that the box logs; an admin compares the two
// and approves with org_report_approve. From then on the key alone names the
// organization: the origin in a report is never trusted again. A pending
// key changes nothing but the pending slot, so a stranger who posts first
// only makes the fingerprints differ.
//
// A box the main site cannot reach is "not reachable from outside": how
// people reach a site is its network's choice, so that is no failure. A
// fresh report says the box runs all the same; a box that stops reporting
// is only not reachable, with when it was last heard from.

// mainSiteOrigin is the main site an organization's box reports to unless
// its config says otherwise (carrel-setup's MAIN_ORIGIN).
const mainSiteOrigin = "https://carrel.zyx.tw"

var (
	// orgReportEvery is how often a box reports.
	orgReportEvery = 5 * time.Minute
	// orgReportFresh is how long the main site counts a report as current:
	// after three missed reports the box no longer counts as running.
	orgReportFresh = 3 * orgReportEvery
)

// orgReportKeyFile is the box's report key, beside its database.
const orgReportKeyFile = "org-report.key"

// reportTarget is the main site this box reports to, or "" for none:
// config report_to, "off" for none, or else the main site. How the box
// signs people in has nothing to do with it. A main site never reports.
func (c Config) reportTarget() string {
	if c.orgsOn() || c.NoMachines || c.ReportTo == "off" || strings.TrimRight(c.Origin, "/") == mainSiteOrigin {
		return ""
	}
	if c.ReportTo != "" {
		return strings.TrimRight(c.ReportTo, "/")
	}
	return mainSiteOrigin
}

// validReportTo checks config report_to: "off", or an https origin.
func validReportTo(v string) bool {
	if v == "" || v == "off" {
		return true
	}
	u, err := url.Parse(v)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}

// reportFingerprint is what the box logs and the admin compares.
func reportFingerprint(sum string) string {
	if len(sum) < 12 {
		return ""
	}
	return sum[:12]
}

// orgReportKey reads the box's report key, making it on first use. A key
// file that is there but unreadable or not a key is an error, not a reason
// to make a new key: a new key goes back to pending.
func orgReportKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		key := strings.TrimSpace(string(b))
		if _, herr := hex.DecodeString(key); len(key) != 64 || herr != nil {
			return "", errors.New(path + " holds no report key: remove it to make a new one")
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(key + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return key, os.Rename(tmp, path)
}

// certificateExpiry is when the box's origin certificate ends, or nil.
func (e *Execution) certificateExpiry() any {
	path, _, ok := e.originFiles()
	if !ok {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	return cert.NotAfter.UTC().Format(time.RFC3339)
}

// orgReport is what the box reports: nothing about people or tenants.
func (e *Execution) orgReport() D {
	out := D{"origin": strings.TrimRight(e.P.Config.Origin, "/"), "version": str(Build()["version"]), "status": "ok"}
	// The claim code binds this box's key on the main site (#1680).
	if c := e.P.Config.ReportClaim; c != "" {
		out["claim"] = c
	}
	if exp := e.certificateExpiry(); exp != nil {
		out["certificate_expires"] = exp
	}
	var status D
	if attempt(func() { status = e.PublicStatus() }) == nil {
		if c := obj(status["allocated"]); len(c) > 0 {
			out["capacity"] = c
		}
	}
	return out
}

// sendOrgReport posts one report and returns the main site's state for the
// key ("accepted" or "pending") and the fingerprint.
func sendOrgReport(ctx context.Context, client *http.Client, target, key string, report D) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", target+"/v1/orgs/report", bytes.NewReader(encoded(report)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "carrel-site")
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var body struct {
		State string `json:"state"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
	if res.StatusCode != 200 && res.StatusCode != 202 {
		return "", errors.New("the main site answered " + res.Status)
	}
	return body.State, nil
}

// startOrgReport reports to the main site while the box runs. A failure
// is logged and changes nothing on the box.
func (p *Platform) startOrgReport() {
	target := p.Config.reportTarget()
	if target == "" || p.Config.Database == "" || p.Config.Database == ":memory:" {
		return
	}
	keyPath := filepath.Join(filepath.Dir(p.Config.Database), orgReportKeyFile)
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: noRedirect}
		last := ""
		if !sleep(p.ctx, 30*time.Second) {
			return
		}
		for {
			_ = attemptLogged("org_report", func() {
				key, err := orgReportKey(keyPath)
				if err != nil {
					if last != "key_failed" {
						slog.Warn("org_report_key_failed", "error", err.Error())
						last = "key_failed"
					}
					return
				}
				state, err := sendOrgReport(p.ctx, client, target, key, p.execution(p.ctx).orgReport())
				if err != nil {
					// Logged when reports start failing, not every 5 minutes.
					if last != "failed" {
						slog.Warn("org_report_failed", "main_site", target, "error", err.Error())
						last = "failed"
					}
					return
				}
				if state != last {
					// The fingerprint is part of a digest: safe to log, and
					// what the admin compares before approving.
					slog.Info("org_report", "main_site", target, "state", state, "fingerprint", reportFingerprint(digest(key)))
					last = state
				}
			})
			if !sleep(p.ctx, orgReportEvery) {
				return
			}
		}
	}()
}

// The main site's side.

// cleanReport keeps the fields of a report the main site shows, each
// checked: anything else in the body is dropped.
func cleanReport(body D, at float64) D {
	out := D{"at": at, "status": "degraded"}
	if str(body["status"]) == "ok" {
		out["status"] = "ok"
	}
	if v := str(body["version"]); orgVersionPattern.MatchString(v) {
		out["version"] = v
	}
	if t, err := time.Parse(time.RFC3339, str(body["certificate_expires"])); err == nil && t.Year() < 2200 {
		out["certificate_expires"] = float64(t.Unix())
	}
	capacity := D{}
	for _, k := range []string{"vcpu", "memory_gib", "disk_gib"} {
		d := obj(obj(body["capacity"])[k])
		limit, ok1 := d["limit"].(float64)
		committed, ok2 := d["committed"].(float64)
		if !ok1 || !ok2 || limit <= 0 || committed < 0 || limit > 1e7 || committed > 1e7 {
			continue
		}
		capacity[k] = D{"total": math.Round(limit), "used": math.Round(committed)}
	}
	if len(capacity) > 0 {
		out["capacity"] = capacity
	}
	return out
}

// reportOrg finds the organization a report belongs to: the one whose
// approved key it carries, or else a claimed one with the report's origin,
// whose pending slot it may fill.
func reportOrg(orgs []D, sum, origin string) (org D, approved bool) {
	for _, o := range orgs {
		if held := str(o["report_key_sha256"]); held != "" && secureEqual(held, sum) {
			return o, true
		}
	}
	origin = strings.TrimRight(origin, "/")
	for _, o := range orgs {
		if origin != "" && strings.TrimRight(str(o["origin"]), "/") == origin && o["claimed_at"] != nil {
			return o, false
		}
	}
	return nil, false
}

// claimedBy is the organization whose claim code a report carries, while
// the code is in date, or nil.
func claimedBy(s *Store, code string) D {
	if !strings.HasPrefix(code, orgClaimPrefix) || len(code) > 200 {
		return nil
	}
	sum := digest(code)
	ref := s.SiteGet(orgTokenKind, sum)
	if ref == nil || ref["kind"] != "claim" {
		return nil
	}
	o := s.SiteGet(orgKind, str(ref["org"]))
	if o == nil || !secureEqual(str(o["claim_sha256"]), sum) || num(o["claim_expires"]) < now() {
		return nil
	}
	return o
}

// recordOrgReport keeps a report and returns the key's state: "accepted"
// for an approved key, "pending" for a key held for approval, "" for a
// refusal (no claimed organization has the report's origin). A refusal and
// a key already pending write nothing, so posts without an approved key
// never take the writer.
func (p *Platform) recordOrgReport(ctx context.Context, key string, body D) (state, fingerprint string) {
	sum, origin := digest(key), str(body["origin"])
	fingerprint = reportFingerprint(sum)
	e := p.execution(ctx)
	org, approved := reportOrg(e.S.SiteRows(orgKind), sum, origin)
	// A claim code binds the key of a box whose organization has none yet,
	// with no admin in the loop: the code is what an admin handed over
	// (#1680). An organization that has a key keeps it; a new one waits
	// for org_report_approve as before.
	if !approved {
		if o := claimedBy(e.S, str(body["claim"])); o != nil && str(o["report_key_sha256"]) == "" {
			bound := false
			p.writer.Lock()
			e.Transaction(func(tx *Execution) {
				o := claimedBy(tx.S, str(body["claim"]))
				if o == nil || str(o["report_key_sha256"]) != "" {
					return
				}
				name, at := str(o["name"]), now()
				o["report_key_sha256"], o["report_approved_at"] = sum, at
				if o["claimed_at"] == nil {
					o["claimed_at"] = at
				}
				tx.S.SitePut(orgKind, name, o)
				h := merge(tx.S.SiteGet(orgHealthKind, name))
				delete(h, "report_pending")
				h["report"] = cleanReport(body, at)
				tx.S.SitePut(orgHealthKind, name, h)
				bound = true
			})
			p.writer.Unlock()
			if bound {
				return "accepted", fingerprint
			}
			org, approved = reportOrg(e.S.SiteRows(orgKind), sum, origin)
		}
	}
	if org == nil {
		return "", fingerprint
	}
	if !approved && str(obj(e.S.SiteGet(orgHealthKind, str(org["name"]))["report_pending"])["key_sha256"]) == sum {
		return "pending", fingerprint
	}
	p.writer.Lock()
	defer p.writer.Unlock()
	at := now()
	e.Transaction(func(tx *Execution) {
		// Again inside the transaction: an admin may have approved or
		// removed the organization since the read above.
		org, approved := reportOrg(tx.S.SiteRows(orgKind), sum, origin)
		if org == nil {
			return
		}
		name := str(org["name"])
		h := merge(tx.S.SiteGet(orgHealthKind, name))
		if approved {
			// The pending slot stays: a new key waits there while the old
			// box still reports, until an admin approves it.
			h["report"] = cleanReport(body, at)
			state = "accepted"
		} else {
			// An organization with an approved key still takes a pending
			// one: a box reinstalled makes a new key. The approved key keeps
			// working until an admin approves the new one.
			h["report_pending"] = D{"key_sha256": sum, "at": at}
			state = "pending"
		}
		tx.S.SitePut(orgHealthKind, name, h)
	})
	return state, fingerprint
}

// orgReportApprove binds the pending report key whose fingerprint the box
// logged to the organization (#1609).
func (e *Execution) orgReportApprove(a D) D {
	e.requireOrgs()
	name, fp := str(a["org"]), strings.ToLower(str(a["fingerprint"]))
	var org D
	e.Transaction(func(tx *Execution) {
		org = tx.S.SiteGet(orgKind, name)
		if org == nil {
			fail("not_found", "No organization has this name", D{"recovery": "revise_request", "use": "org_list"})
		}
		h := tx.S.SiteGet(orgHealthKind, name)
		pending := obj(h["report_pending"])
		sum := str(pending["key_sha256"])
		if sum == "" {
			fail("conflict", "This organization's box has not reported a new key; it reports every 5 minutes once it runs a version that reports", D{"recovery": "retry_later"})
		}
		if !secureEqual(reportFingerprint(sum), fp) {
			fail("conflict", "The fingerprint differs from the key the box last reported: read it again from the box's log (org_report) and approve that one", D{"recovery": "revise_request"})
		}
		org["report_key_sha256"], org["report_approved_at"] = sum, now()
		tx.S.SitePut(orgKind, name, org)
		delete(h, "report_pending")
		tx.S.SitePut(orgHealthKind, name, h)
	})
	return D{"org": orgView(org), "next_action": "The box's next report, within 5 minutes, shows in org_list as health.report."}
}

// reportFresh reports whether a box's last report is current.
func reportFresh(h D, at float64) bool {
	r := obj(h["report"])
	return len(r) > 0 && at-num(r["at"]) < orgReportFresh.Seconds()
}

func (a *App) orgReportRoute(mux *http.ServeMux) {
	p := a.Platform
	mux.HandleFunc("POST /v1/orgs/report", func(w http.ResponseWriter, r *http.Request) {
		if !p.Config.orgsOn() {
			jsonResponse(w, 404, D{"ok": false, "error": D{"code": "not_found"}})
			return
		}
		if !a.orgLimit.allow("report:" + clientIP(r, p.Config.TrustedProxy)) {
			jsonResponse(w, 429, D{"ok": false, "error": D{"code": "rate_limited"}})
			return
		}
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if _, err := hex.DecodeString(key); !ok || len(key) != 64 || err != nil {
			jsonResponse(w, 401, D{"ok": false, "error": D{"code": "refused", "message": "Send the box's report key as Authorization: Bearer <64 hex digits>"}})
			return
		}
		var body D
		if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body); err != nil {
			jsonResponse(w, 400, D{"ok": false, "error": D{"code": "invalid", "message": "The body is a JSON report"}})
			return
		}
		var state, fp string
		if failed := attempt(func() { state, fp = p.recordOrgReport(r.Context(), key, body) }); failed != nil {
			jsonResponse(w, 503, D{"ok": false, "error": D{"code": "backend_unavailable"}})
			return
		}
		switch state {
		case "accepted":
			jsonResponse(w, 200, D{"ok": true, "state": state})
		case "pending":
			jsonResponse(w, 202, D{"ok": true, "state": state, "fingerprint": fp,
				"next_action": "An admin of the main site approves this key with org_report_approve and this fingerprint"})
		default:
			jsonResponse(w, 401, D{"ok": false, "error": D{"code": "refused", "message": "No claimed organization has this origin"}})
		}
	})
}
