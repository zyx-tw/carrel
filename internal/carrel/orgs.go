package carrel

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Organizations on the main site (#1479 step 2, #1547). An admin makes one
// with org_create and hands its claim code to whoever installs the box. The
// box trades the code at POST /v1/orgs/claim for what it would otherwise be
// asked for: its zone and web address, the issuer, its client and groups,
// and a DNS token.
//
// The DNS token opens a Cloudflare-compatible subset under /v1/dns/client/v4
// that writes only names in the organization's zone, through the main site's
// own Cloudflare token: the box runs its usual Cloudflare code with
// cloudflare_zone_api pointed here, and the main site's token never leaves it.
//
// Sign-in is a realm/labs line in carrel-auth: the main site does not
// administer the issuer. Codes and tokens are stored as their SHA-256 only.
const (
	orgKind      = "orgs"
	orgTokenKind = "org_tokens"
	// The prefixes make a leaked code or token easy to recognise.
	orgClaimPrefix = "ccc_"
	orgDNSPrefix   = "cod_"
	// A claim code lasts 7 days.
	orgClaimTTL = 7 * 24 * 3600
)

var orgNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// orgReserved are names an organization cannot take: names of the main
// site's own services, and the realm/labs names carrel-auth reserves.
var orgReserved = []string{"auth", "carrel", "main", "mcp", "smoke", "www"}

// orgRecordTypes are the record types a box writes for itself.
var orgRecordTypes = []string{"A", "AAAA", "CNAME", "TXT"}

func (c Config) orgsOn() bool { return c.Orgs != nil && c.Orgs.Domain != "" }

func (e *Execution) requireOrgs() {
	if !e.P.Config.orgsOn() || e.P.Config.CloudflareZone == "" || e.P.Config.CloudflareToken == "" {
		fail("unsupported", "This site gives no names to organizations: it needs orgs.domain and a Cloudflare zone and token that hold it", D{"recovery": "use_another_site"})
	}
}

// orgValues are what a box of org needs, apart from the DNS token.
func (c Config) orgValues(name string) D {
	zone := name + "." + c.Orgs.Domain
	issuer := c.Orgs.Issuer
	if issuer == "" {
		issuer = c.Issuer
	}
	return D{
		"org": name, "domain": zone, "origin": "https://carrel." + zone, "issuer": issuer,
		"client_id": "carrel-" + name, "username_claim": "carrel_username",
		"admin_group": "labs/" + name + "/admins", "member_group": "labs/" + name + "/members",
		"cloudflare_zone_api": strings.TrimRight(c.Origin, "/") + "/v1/dns/client/v4", "cloudflare_zone": orgZoneID(name),
	}
}

// orgZoneID is the zone ID the box is given: 32 hex digits, as Cloudflare's.
func orgZoneID(name string) string { return digest("carrel-org:" + name)[:32] }

func (e *Execution) orgCreate(a, w D) D {
	e.requireOrgs()
	name := str(a["name"])
	if !orgNamePattern.MatchString(name) || slices.Contains(orgReserved, name) {
		fail("invalid", "An organization name is a lower-case letter, then up to 30 letters, digits or hyphens, and not one of "+strings.Join(orgReserved, ", "), D{"recovery": "revise_request"})
	}
	values := e.P.Config.orgValues(name)
	realm := name + " " + str(values["origin"])
	if boolean(a["dry_run"]) {
		return D{"dry_run": true, "values": values, "realm_labs_line": realm}
	}
	code := orgClaimPrefix + random(24)
	org := D{"name": name, "by": str(w["sub"]), "created_at": now(), "claim_sha256": digest(code), "claim_expires": now() + orgClaimTTL}
	e.Transaction(func(tx *Execution) {
		if tx.S.SiteGet(orgKind, name) != nil {
			fail("conflict", "An organization has this name", D{"recovery": "revise_request", "use": "org_list"})
		}
		tx.S.SitePut(orgKind, name, org)
		tx.S.SitePut(orgTokenKind, str(org["claim_sha256"]), D{"org": name, "kind": "claim"})
	})
	return D{"dry_run": false, "org": orgView(org, e.P.Config), "claim_code": code, "realm_labs_line": realm,
		"next_action": "Add realm_labs_line to realm/labs in carrel-auth and deploy, so the organization's people can sign in. Give the claim code to whoever installs the box: carrel-setup --claim, or the claim code on the install screen. It is shown only now and works once, for 7 days."}
}

// orgView is an organization as the tools return it: never a digest.
func orgView(o D, c Config) D {
	v := c.orgValues(str(o["name"]))
	out := D{"name": o["name"], "domain": v["domain"], "origin": v["origin"], "client_id": v["client_id"], "by": o["by"],
		"created_at": eventTime(o["created_at"]), "claimed": o["claimed_at"] != nil}
	if o["claimed_at"] != nil {
		out["claimed_at"] = eventTime(o["claimed_at"])
	} else {
		out["claim_expires"] = eventTime(o["claim_expires"])
	}
	return out
}

func (e *Execution) orgList() D {
	e.requireOrgs()
	out := []D{}
	for _, o := range e.S.SiteRows(orgKind) {
		out = append(out, orgView(o, e.P.Config))
	}
	slices.SortFunc(out, func(x, y D) int { return strings.Compare(str(x["name"]), str(y["name"])) })
	return D{"orgs": out}
}

// claimOrg trades a claim code for the box's values and a DNS token. A code
// works once. Every refusal is the same nil, so a caller learns nothing
// about which codes exist.
func (p *Platform) claimOrg(ctx context.Context, code string) D {
	if !strings.HasPrefix(code, orgClaimPrefix) || !p.Config.orgsOn() {
		return nil
	}
	sum := digest(code)
	p.writer.Lock()
	defer p.writer.Unlock()
	var out D
	p.execution(ctx).Transaction(func(tx *Execution) {
		ref := tx.S.SiteGet(orgTokenKind, sum)
		if ref == nil || ref["kind"] != "claim" {
			return
		}
		o := tx.S.SiteGet(orgKind, str(ref["org"]))
		if o == nil || o["claimed_at"] != nil || !secureEqual(str(o["claim_sha256"]), sum) || num(o["claim_expires"]) < now() {
			return
		}
		token := orgDNSPrefix + random(32)
		o["claimed_at"], o["dns_sha256"] = now(), digest(token)
		tx.S.SitePut(orgKind, str(o["name"]), o)
		tx.S.SiteRemove(orgTokenKind, sum)
		tx.S.SitePut(orgTokenKind, digest(token), D{"org": o["name"], "kind": "dns"})
		out = p.Config.orgValues(str(o["name"]))
		out["cloudflare_token"] = token
	})
	return out
}

// orgOfToken is the organization a DNS token belongs to, or "".
func (p *Platform) orgOfToken(token string) string {
	if !strings.HasPrefix(token, orgDNSPrefix) {
		return ""
	}
	sum := digest(token)
	ref := p.Store.SiteGet(orgTokenKind, sum)
	if ref == nil || ref["kind"] != "dns" {
		return ""
	}
	o := p.Store.SiteGet(orgKind, str(ref["org"]))
	if o == nil || !secureEqual(str(o["dns_sha256"]), sum) {
		return ""
	}
	return str(o["name"])
}

// underZone is true for zone itself and any name below it.
func underZone(name, zone string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return name == zone || strings.HasSuffix(name, "."+zone)
}

func cfError(w http.ResponseWriter, status int, message string) {
	jsonResponse(w, status, D{"success": false, "errors": []D{{"code": status, "message": message}}, "messages": []any{}, "result": nil})
}

func (a *App) orgRoutes(mux *http.ServeMux) {
	p := a.Platform
	mux.HandleFunc("POST /v1/orgs/claim", func(w http.ResponseWriter, r *http.Request) {
		if !a.orgLimit.allow("claim:" + clientIP(r, p.Config.TrustedProxy)) {
			jsonResponse(w, 429, D{"ok": false, "error": D{"code": "rate_limited"}})
			return
		}
		var body struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || len(body.Code) > 200 {
			jsonResponse(w, 400, D{"ok": false, "error": D{"code": "invalid", "message": "The body is {\"code\": \"ccc_...\"}"}})
			return
		}
		var out D
		if failed := attempt(func() { out = p.claimOrg(r.Context(), body.Code) }); failed != nil {
			jsonResponse(w, 503, D{"ok": false, "error": D{"code": "backend_unavailable"}})
			return
		}
		if out == nil {
			jsonResponse(w, 401, D{"ok": false, "error": D{"code": "refused", "message": "The claim code is unknown, used or expired: ask the main site's admin for a new one"}})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonResponse(w, 200, D{"ok": true, "result": out})
	})
	// The Cloudflare subset: zone lookup, and the records of the one zone.
	mux.HandleFunc("/v1/dns/client/v4/", func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !a.orgLimit.allow("dns:" + digest(token)) {
			cfError(w, 429, "rate limited")
			return
		}
		org := ""
		if attempt(func() { org = p.orgOfToken(token) }) != nil || org == "" || !p.Config.orgsOn() {
			cfError(w, 401, "Invalid access token")
			return
		}
		zone := str(p.Config.orgValues(org)["domain"])
		id := orgZoneID(org)
		rest := strings.TrimPrefix(r.URL.Path, "/v1/dns/client/v4")
		switch {
		case rest == "/zones" && r.Method == "GET":
			result := []D{}
			if n := r.URL.Query().Get("name"); n == "" || n == zone {
				result = append(result, D{"id": id, "name": zone, "status": "active"})
			}
			jsonResponse(w, 200, D{"success": true, "errors": []any{}, "messages": []any{}, "result": result})
		case strings.HasPrefix(rest, "/zones/"+id+"/dns_records"):
			a.orgRecords(w, r, zone, strings.TrimPrefix(rest, "/zones/"+id+"/dns_records"))
		default:
			cfError(w, 404, "Not found")
		}
	})
}

// orgRecords passes one records call to Cloudflare when every name it
// touches is in zone.
func (a *App) orgRecords(w http.ResponseWriter, r *http.Request, zone, rest string) {
	p := a.Platform
	q := r.URL.Query()
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(io.LimitReader(r.Body, 65536))
	}
	switch {
	case rest == "" && r.Method == "GET":
		if n := q.Get("name"); n != "" && !underZone(n, zone) {
			jsonResponse(w, 200, D{"success": true, "errors": []any{}, "messages": []any{}, "result": []any{}, "result_info": D{"count": 0, "total_count": 0}})
			return
		}
		// The main zone is read whole, page by page, and only the zone's own
		// records come back: a page of it would depend on the other records.
		q.Del("page")
		q.Set("per_page", "5000")
		kept := []any{}
		for page := 1; ; page++ {
			q.Set("page", strconv.Itoa(page))
			status, d := p.orgCloudflare(r.Context(), "GET", "?"+q.Encode(), nil)
			list, ok := d["result"].([]any)
			if status != 200 || !ok {
				jsonResponse(w, status, d)
				return
			}
			for _, rec := range list {
				if underZone(str(obj(rec)["name"]), zone) {
					kept = append(kept, rec)
				}
			}
			if page >= int(num(obj(d["result_info"])["total_pages"])) || page >= 20 {
				break
			}
		}
		jsonResponse(w, 200, D{"success": true, "errors": []any{}, "messages": []any{}, "result": kept,
			"result_info": D{"count": len(kept), "total_count": len(kept), "page": 1, "per_page": len(kept), "total_pages": 1}})
	case rest == "" && r.Method == "POST":
		rec, ok := orgRecord(body, zone, true)
		if !ok {
			cfError(w, 403, orgRecordRule+zone)
			return
		}
		status, d := p.orgCloudflare(r.Context(), "POST", "", rec)
		jsonResponse(w, status, d)
	case strings.HasPrefix(rest, "/") && !strings.Contains(rest[1:], "/") && len(rest) > 1 && (r.Method == "PATCH" || r.Method == "PUT" || r.Method == "DELETE" || r.Method == "GET"):
		rid := url.PathEscape(rest[1:])
		// The record must be in the zone now, and stay there.
		status, got := p.orgCloudflare(r.Context(), "GET", "/"+rid, nil)
		if status != 200 || !underZone(str(obj(got["result"])["name"]), zone) {
			cfError(w, 404, "Record not found")
			return
		}
		if r.Method == "GET" {
			jsonResponse(w, status, got)
			return
		}
		var rec D
		if r.Method != "DELETE" {
			var ok bool
			if rec, ok = orgRecord(body, zone, r.Method == "PUT"); !ok {
				cfError(w, 403, orgRecordRule+zone)
				return
			}
		}
		status, d := p.orgCloudflare(r.Context(), r.Method, "/"+rid, rec)
		jsonResponse(w, status, d)
	default:
		cfError(w, 404, "Not found")
	}
}

const orgRecordRule = "Only A, AAAA, CNAME and TXT records with name, type, content, ttl, proxied and comment, under "

// orgRecord is the record body a box sent, rebuilt from the keys it may
// set, each spelled exactly once with a value of its type: anything else is
// refused, so the main site's token sends Cloudflare only what was checked.
// whole asks for name and type, as a new or replaced record needs.
func orgRecord(body []byte, zone string, whole bool) (D, bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	rec := D{}
	for dec.More() {
		t, err := dec.Token()
		key, isKey := t.(string)
		if err != nil || !isKey || rec[key] != nil {
			return nil, false
		}
		var v any
		if dec.Decode(&v) != nil || v == nil {
			return nil, false
		}
		var fits bool
		switch key {
		case "name":
			n, is := v.(string)
			fits = is && underZone(n, zone)
		case "type":
			ty, is := v.(string)
			fits = is && slices.Contains(orgRecordTypes, ty)
		case "content", "comment":
			_, fits = v.(string)
		case "ttl":
			_, fits = v.(float64)
		case "proxied":
			_, fits = v.(bool)
		}
		if !fits {
			return nil, false
		}
		rec[key] = v
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') || dec.More() {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	if whole && (rec["name"] == nil || rec["type"] == nil) {
		return nil, false
	}
	return rec, true
}

// orgCloudflare calls the records of the main site's own zone, and returns
// Cloudflare's status and body as they are.
func (p *Platform) orgCloudflare(ctx context.Context, method, path string, body D) (int, D) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var data io.Reader
	if body != nil {
		data = bytes.NewReader(encoded(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, p.Config.CloudflareAPI+"/zones/"+p.Config.CloudflareZone+"/dns_records"+path, data)
	if err != nil {
		return 502, D{"success": false, "errors": []D{{"code": 502, "message": "bad request to the DNS provider"}}}
	}
	req.Header.Set("Authorization", "Bearer "+p.Config.CloudflareToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.HTTP.Do(req)
	if err != nil {
		return 502, D{"success": false, "errors": []D{{"code": 502, "message": "The DNS provider did not answer"}}}
	}
	defer resp.Body.Close()
	var d D
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&d) != nil {
		return 502, D{"success": false, "errors": []D{{"code": 502, "message": "The DNS provider answered something else"}}}
	}
	return resp.StatusCode, d
}
