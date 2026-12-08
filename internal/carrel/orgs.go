package carrel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Organizations on the main site (#1479 step 2, #1547). An organization's
// site runs on its own machines under its own domain, with its own DNS
// provider: the main site gives no names and writes no records. An admin
// registers the organization with org_create, naming the origin its box
// will serve, and hands the claim code to whoever installs the box. The box
// trades the code at POST /v1/orgs/claim for its sign-in: the issuer, its
// client and its groups.
//
// Sign-in is a realm/labs line in carrel-auth: the main site does not
// administer the issuer. Claim codes are stored as their SHA-256 only.
const (
	orgKind      = "orgs"
	orgTokenKind = "org_tokens"
	// The prefix makes a leaked code easy to recognise.
	orgClaimPrefix = "ccc_"
	// A claim code lasts 7 days.
	orgClaimTTL = 7 * 24 * 3600
)

var orgNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// orgReserved are names an organization cannot take: names of the main
// site's own services, and the realm/labs names carrel-auth reserves.
var orgReserved = []string{"auth", "carrel", "main", "mcp", "smoke", "www"}

func (c Config) orgsOn() bool { return c.Orgs != nil }

func (e *Execution) requireOrgs() {
	if !e.P.Config.orgsOn() {
		fail("unsupported", "This site registers no organizations: it needs an orgs block in its config", D{"recovery": "use_another_site"})
	}
}

// orgValues are what the box of organization o signs in with.
func (c Config) orgValues(o D) D {
	issuer := c.Orgs.Issuer
	if issuer == "" {
		issuer = c.Issuer
	}
	name := str(o["name"])
	return D{
		"org": name, "origin": o["origin"], "issuer": issuer,
		"client_id": "carrel-" + name, "username_claim": "carrel_username",
		"admin_group": "labs/" + name + "/admins", "member_group": "labs/" + name + "/members",
	}
}

// orgOrigin checks the origin an organization's box serves: https and a
// name of the organization's own, never one under the main site's.
func (c Config) orgOrigin(raw string) string {
	u, err := url.Parse(raw)
	host := ""
	if err == nil {
		host = u.Hostname()
	}
	ok := err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && (u.Path == "" || u.Path == "/") &&
		u.RawQuery == "" && u.Fragment == "" && host == strings.ToLower(host) && zonePattern.MatchString(host)
	if ok {
		if own, err := url.Parse(c.Origin); err == nil && own.Hostname() != "" && underZone(host, own.Hostname()) {
			ok = false
		}
		if c.Domain != "" && underZone(host, c.Domain) {
			ok = false
		}
	}
	if !ok {
		fail("invalid", "origin is the https address the organization's box serves, on the organization's own domain (https://carrel.example.org): no port, path or query, and not under this site's domain", D{"recovery": "revise_request"})
	}
	return "https://" + host
}

func (e *Execution) orgCreate(a, w D) D {
	e.requireOrgs()
	name := str(a["name"])
	if !orgNamePattern.MatchString(name) || slices.Contains(orgReserved, name) {
		fail("invalid", "An organization name is a lower-case letter, then up to 30 letters, digits or hyphens, and not one of "+strings.Join(orgReserved, ", "), D{"recovery": "revise_request"})
	}
	org := D{"name": name, "origin": e.P.Config.orgOrigin(str(a["origin"]))}
	realm := name + " " + str(org["origin"])
	if boolean(a["dry_run"]) {
		return D{"dry_run": true, "values": e.P.Config.orgValues(org), "realm_labs_line": realm}
	}
	code := orgClaimPrefix + random(24)
	org["by"], org["created_at"], org["claim_sha256"], org["claim_expires"] = str(w["sub"]), now(), digest(code), now()+orgClaimTTL
	e.Transaction(func(tx *Execution) {
		if tx.S.SiteGet(orgKind, name) != nil {
			fail("conflict", "An organization has this name", D{"recovery": "revise_request", "use": "org_list"})
		}
		tx.S.SitePut(orgKind, name, org)
		tx.S.SitePut(orgTokenKind, str(org["claim_sha256"]), D{"org": name, "kind": "claim"})
	})
	return D{"dry_run": false, "org": orgView(org), "claim_code": code, "realm_labs_line": realm,
		"next_action": "Add realm_labs_line to realm/labs in carrel-auth and deploy, then approve the person who installs the box as an admin of site " + name + " (Approve a person in carrel-auth AGENTS.md, to=admins), so they can sign in. Give them the claim code: carrel-setup --claim, or the claim code on the install screen. It is shown only now and works for 7 days. The box keeps its own DNS: its Cloudflare token for the origin's zone."}
}

// orgClaimCreate gives an organization whose box has not used its claim code
// a new one, shown only now, for another 7 days (#1577). The old code stops
// working. A box that has claimed needs no code: it is refused.
func (e *Execution) orgClaimCreate(a D) D {
	e.requireOrgs()
	name := str(a["org"])
	code := orgClaimPrefix + random(24)
	var org D
	e.Transaction(func(tx *Execution) {
		org = tx.S.SiteGet(orgKind, name)
		if org == nil {
			fail("not_found", "No organization has this name", D{"recovery": "revise_request", "use": "org_list"})
		}
		if org["claimed_at"] != nil {
			fail("conflict", "This organization's box has already used its claim code; it needs no other", D{"recovery": "revise_request", "use": "org_list"})
		}
		if old := str(org["claim_sha256"]); old != "" {
			tx.S.SiteRemove(orgTokenKind, old)
		}
		org["claim_sha256"], org["claim_expires"] = digest(code), now()+orgClaimTTL
		tx.S.SitePut(orgKind, name, org)
		tx.S.SitePut(orgTokenKind, str(org["claim_sha256"]), D{"org": name, "kind": "claim"})
	})
	return D{"org": orgView(org), "claim_code": code,
		"next_action": "Give the claim code to the person who installs the box: carrel-setup --claim, or the claim code on the install screen. It is shown only now and works for 7 days; the code before it no longer works."}
}

// orgView is an organization as the tools return it: never a digest.
func orgView(o D) D {
	out := D{"name": o["name"], "origin": o["origin"], "client_id": "carrel-" + str(o["name"]), "by": o["by"],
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
		v := orgView(o)
		if h := orgHealthView(e.S.SiteGet(orgHealthKind, str(o["name"]))); h != nil {
			v["health"] = h
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(x, y D) int { return strings.Compare(str(x["name"]), str(y["name"])) })
	return D{"orgs": out}
}

// claimOrg trades a claim code for the box's sign-in. The values hold no
// secret, so the same code answers again until it expires: an installer
// whose reply was lost asks once more (#1554). Every refusal is the same
// nil, so a caller learns nothing about which codes exist.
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
		if o == nil || !secureEqual(str(o["claim_sha256"]), sum) || num(o["claim_expires"]) < now() {
			return
		}
		if o["claimed_at"] == nil {
			o["claimed_at"] = now()
			tx.S.SitePut(orgKind, str(o["name"]), o)
		}
		out = p.Config.orgValues(o)
	})
	return out
}

// underZone is true for zone itself and any name below it.
func underZone(name, zone string) bool {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	return name == zone || strings.HasSuffix(name, "."+zone)
}

func (a *App) orgRoutes(mux *http.ServeMux) {
	p := a.Platform
	a.orgReportRoute(mux)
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
}
