package carrel

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// An organization's box serves its own domain: the main site registers it,
// and the claim gives the box its sign-in and nothing else.
func TestAnOrganizationClaimsItsSignIn(t *testing.T) {
	app, _ := noMachinesApp(t)
	c := &app.Platform.Config
	c.Orgs = &OrgsConfig{Issuer: "https://auth.carrel.test/realms/carrel"}
	c.Domain = "carrel.test"
	admin := person("carol", true)
	e := func() *Execution { return app.Platform.execution(context.Background()) }

	for _, bad := range []D{
		{"name": "Nycu", "origin": "https://carrel.nycu.example"},
		{"name": "www", "origin": "https://carrel.nycu.example"},
		{"name": "nycu"},
		{"name": "nycu", "origin": "http://carrel.nycu.example"},
		{"name": "nycu", "origin": "https://carrel.nycu.example:8443"},
		{"name": "nycu", "origin": "https://carrel.nycu.example/x"},
		{"name": "nycu", "origin": "https://Carrel.nycu.example"},
		{"name": "nycu", "origin": "https://nycu.carrel.test"},
		{"name": "nycu", "origin": "https://carrel.test"},
	} {
		if attempt(func() { e().Admin("org_create", bad, admin) }) == nil {
			t.Fatalf("org_create took %v", bad)
		}
	}
	if attempt(func() {
		e().Dispatch("org_create", D{"name": "nycu", "origin": "https://carrel.nycu.example"}, person("mallory", false))
	}) == nil {
		t.Fatal("a member made an organization")
	}

	out := e().Admin("org_create", D{"name": "nycu", "origin": "https://carrel.nycu.example/"}, admin)
	code := str(out["claim_code"])
	if !strings.HasPrefix(code, orgClaimPrefix) || out["realm_labs_line"] != "nycu https://carrel.nycu.example" {
		t.Fatalf("org_create: %s", encoded(out))
	}
	if attempt(func() { e().Admin("org_create", D{"name": "nycu", "origin": "https://carrel.other.example"}, admin) }) == nil {
		t.Fatal("a second organization took the name")
	}
	if strings.Contains(string(encoded(e().Admin("org_list", D{}, admin))), digest(code)) {
		t.Fatal("org_list shows the code's digest")
	}

	claim := func(code string) (int, D) {
		w := requestApp(app, "POST", "/v1/orgs/claim", string(encoded(D{"code": code})), map[string]string{"Content-Type": "application/json", "Host": "carrel.test"})
		var d D
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, obj(d["result"])
	}
	status, values := claim(code)
	keys := []string{}
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if status != 200 || strings.Join(keys, ",") != "admin_group,client_id,issuer,member_group,org,origin,username_claim" ||
		values["origin"] != "https://carrel.nycu.example" || values["issuer"] != c.Orgs.Issuer || values["client_id"] != "carrel-nycu" ||
		values["admin_group"] != "labs/nycu/admins" {
		t.Fatalf("claim: %d %s", status, encoded(values))
	}
	// A lost reply: the same code answers the same values again.
	if status, again := claim(code); status != 200 || string(encoded(again)) != string(encoded(values)) {
		t.Fatalf("the same code again: %d %s", status, encoded(again))
	}
	if status, _ := claim("ccc_unknown"); status != 401 {
		t.Fatalf("an unknown code: %d", status)
	}
	listed := obj(e().Admin("org_list", D{}, admin)["orgs"].([]D)[0])
	if listed["claimed"] != true || listed["origin"] != "https://carrel.nycu.example" {
		t.Fatalf("org_list: %s", encoded(listed))
	}

	// An expired code is refused.
	late := str(e().Admin("org_create", D{"name": "late", "origin": "https://carrel.late.example"}, admin)["claim_code"])
	o := e().S.SiteGet(orgKind, "late")
	o["claim_expires"] = now() - 1
	e().S.SitePut(orgKind, "late", o)
	if status, _ := claim(late); status != 401 {
		t.Fatalf("an expired code: %d", status)
	}

	// The main site writes no DNS for anyone.
	if w := requestApp(app, "GET", "/v1/dns/client/v4/zones", "", map[string]string{"Host": "carrel.test"}); w.Code != 404 {
		t.Fatalf("the DNS proxy answers: %d", w.Code)
	}
}
