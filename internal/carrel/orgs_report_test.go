package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A box behind a firewall reports to the main site; the main site keeps
// the report only for the organization an admin bound the key to, and
// reads a box it cannot reach that reports as inside a private network.
func TestABoxReportsFromInsideAPrivateNetwork(t *testing.T) {
	app, _ := noMachinesApp(t)
	p := app.Platform
	p.Config.Orgs = &OrgsConfig{}
	admin := person("carol", true)
	e := func() *Execution { return p.execution(context.Background()) }
	for _, o := range [][2]string{{"lab-a", "https://carrel.lab-a.example"}, {"lab-b", "https://carrel.lab-b.example"}, {"lab-c", "https://carrel.lab-c.example"}} {
		e().Admin("org_create", D{"name": o[0], "origin": o[1]}, admin)
	}
	for _, name := range []string{"lab-a", "lab-b"} {
		org := e().S.SiteGet(orgKind, name)
		org["claimed_at"] = now()
		e().S.SitePut(orgKind, name, org)
	}
	keyA, keyX := strings.Repeat("a1", 32), strings.Repeat("b2", 32)
	post := func(auth string, body D) (int, D) {
		w := requestApp(app, "POST", "/v1/orgs/report", string(encoded(body)), map[string]string{"Content-Type": "application/json", "Authorization": auth})
		var d D
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d
	}
	report := func(origin string) D {
		return D{"origin": origin, "version": "v0.56.0", "status": "ok", "certificate_expires": "2027-03-01T00:00:00Z",
			"capacity": D{"vcpu": D{"limit": 64.0, "committed": 8.0}, "memory_gib": D{"limit": 256.0, "committed": "lots"}},
			"tenants":  []any{"alice"}}
	}

	// Refusals: no key, a key that is not 64 hex digits, an origin no
	// claimed organization has.
	for _, c := range []struct {
		auth   string
		origin string
	}{
		{"", "https://carrel.lab-a.example"},
		{"Bearer short", "https://carrel.lab-a.example"},
		{"Bearer " + strings.Repeat("zz", 32), "https://carrel.lab-a.example"},
		{"Bearer " + keyA, "https://carrel.lab-c.example"},
		{"Bearer " + keyA, "https://carrel.nobody.example"},
	} {
		if status, _ := post(c.auth, report(c.origin)); status != 401 {
			t.Fatalf("%q from %s: %d", c.auth, c.origin, status)
		}
	}

	// A new key of a claimed organization waits, with its fingerprint.
	status, d := post("Bearer "+keyA, report("https://carrel.lab-a.example/"))
	fp := str(d["fingerprint"])
	if status != 202 || d["state"] != "pending" || fp != digest(keyA)[:12] {
		t.Fatalf("a new key: %d %s", status, encoded(d))
	}
	list := func() map[string]D {
		out := map[string]D{}
		raw := e().Admin("org_list", D{}, admin)
		if strings.Contains(string(encoded(raw)), digest(keyA)) {
			t.Fatal("org_list shows a key's digest")
		}
		for _, o := range raw["orgs"].([]D) {
			out[str(o["name"])] = obj(o["health"])
		}
		return out
	}
	if got := str(obj(list()["lab-a"]["report_pending"])["fingerprint"]); got != fp {
		t.Fatalf("org_list report_pending: %q", got)
	}
	if list()["lab-a"]["report"] != nil {
		t.Fatal("a pending key's report was kept")
	}

	// The admin approves the fingerprint the box logs, and only that one.
	for _, bad := range []D{{"org": "lab-a", "fingerprint": "000000000000"}, {"org": "lab-b", "fingerprint": fp}, {"org": "nobody", "fingerprint": fp}} {
		if attempt(func() { e().Admin("org_report_approve", bad, admin) }) == nil {
			t.Fatalf("org_report_approve took %v", bad)
		}
	}
	if attempt(func() {
		e().Dispatch("org_report_approve", D{"org": "lab-a", "fingerprint": fp}, person("mallory", false))
	}) == nil {
		t.Fatal("a member approved a report key")
	}
	e().Admin("org_report_approve", D{"org": "lab-a", "fingerprint": fp}, admin)

	// From now on the key alone names the organization: a report that
	// claims lab-b's origin still lands on lab-a.
	if status, d := post("Bearer "+keyA, report("https://carrel.lab-b.example")); status != 200 || d["state"] != "accepted" {
		t.Fatalf("an approved key: %d %s", status, encoded(d))
	}
	if list()["lab-b"]["report"] != nil {
		t.Fatal("lab-a's key reported for lab-b")
	}
	got := obj(list()["lab-a"]["report"])
	if got["version"] != "v0.56.0" || got["status"] != "ok" || got["certificate_expires"] != "2027-03-01T00:00:00Z" ||
		string(encoded(got["capacity"])) != `{"vcpu":{"total":64,"used":8}}` || got["tenants"] != nil {
		t.Fatalf("the kept report: %s", encoded(got))
	}

	// A stranger who posts lab-a's origin only fills the pending slot: the
	// approved key keeps working.
	if status, d := post("Bearer "+keyX, report("https://carrel.lab-a.example")); status != 202 || d["fingerprint"] == fp {
		t.Fatalf("a stranger's key: %d %s", status, encoded(d))
	}
	if status, _ := post("Bearer "+keyA, report("https://carrel.lab-a.example")); status != 200 {
		t.Fatalf("the approved key after a stranger: %d", status)
	}

	// A new key (a reinstalled box) waits while the old box still reports,
	// and the admin can approve it then.
	if status, _ := post("Bearer "+keyX, report("https://carrel.lab-a.example")); status != 202 {
		t.Fatalf("a new key of lab-a: %d", status)
	}
	if status, _ := post("Bearer "+keyA, report("https://carrel.lab-a.example")); status != 200 {
		t.Fatalf("the old key: %d", status)
	}
	e().Admin("org_report_approve", D{"org": "lab-a", "fingerprint": digest(keyX)[:12]}, admin)
	if status, _ := post("Bearer "+keyA, report("https://carrel.lab-a.example")); status != 202 {
		t.Fatalf("the replaced key still counts: %d", status)
	}
	if status, _ := post("Bearer "+keyX, report("https://carrel.lab-a.example")); status != 200 {
		t.Fatalf("the new key: %d", status)
	}
	keyA = keyX

	// The main site cannot reach either box: both are not reachable from
	// outside, which is no failure; lab-a reported, so it is also reporting.
	client := orgHealthClient()
	client.Transport = transport(func(*http.Request) (*http.Response, error) { return nil, errors.New("filtered") })
	p.CheckOrgs(context.Background(), client)
	h := list()
	if h["lab-a"]["state"] != "unreachable" || h["lab-a"]["reporting"] != true || h["lab-a"]["version"] != "v0.56.0" ||
		h["lab-a"]["uptime_24h"] != 1.0 || h["lab-a"]["report"] == nil {
		t.Fatalf("lab-a: %s", encoded(h["lab-a"]))
	}
	if h["lab-b"]["state"] != "unreachable" || h["lab-b"]["reporting"] != false || h["lab-b"]["uptime_24h"] != nil {
		t.Fatalf("lab-b: %s", encoded(h["lab-b"]))
	}
	if page := p.orgsSection(); strings.Contains(page, "Not reachable from outside") || !strings.Contains(page, "v0.56.0") || !strings.Contains(page, "Updated less than a minute ago") {
		t.Fatalf("the home does not show lab-a by its version and last report: %s", page)
	}
	w := requestApp(app, "GET", "/v1/orgs/lab-a/check", "", nil)
	var checked D
	_ = json.Unmarshal(w.Body.Bytes(), &checked)
	if w.Code != 200 || checked["state"] != "unreachable" || checked["reporting"] != true || checked["live"] != false {
		t.Fatalf("the check route: %d %s", w.Code, w.Body.String())
	}

	// A box that stops reporting is only not reachable from outside.
	rec := e().S.SiteGet(orgHealthKind, "lab-a")
	r := obj(rec["report"])
	r["at"] = now() - orgReportFresh.Seconds() - 1
	e().S.SitePut(orgHealthKind, "lab-a", rec)
	p.CheckOrgs(context.Background(), client)
	if h := list()["lab-a"]; h["state"] != "unreachable" || h["reporting"] != false || h["up_since"] != nil {
		t.Fatalf("a box that stopped reporting: %s", encoded(h))
	}
}

// The box's side: where it reports, its key, and what it sends.
func TestABoxReportsToTheMainSite(t *testing.T) {
	c := Config{Origin: "https://carrel.lab.example", Issuer: "https://auth.carrel.zyx.tw/realms/carrel"}
	if got := c.reportTarget(); got != mainSiteOrigin {
		t.Fatalf("a box signed in through the main site reports to %q", got)
	}
	for _, issuer := range []string{"", "https://auth.winlab.tw/realms/winlab"} {
		if got := (Config{Origin: "https://carrel.lab.example", Issuer: issuer}).reportTarget(); got != mainSiteOrigin {
			t.Fatalf("a box signing in through %q reports to %q", issuer, got)
		}
	}
	for _, other := range []Config{
		{Origin: "https://carrel.lab.example", Issuer: c.Issuer, ReportTo: "off"},
		{Origin: mainSiteOrigin, Issuer: c.Issuer},
		{Origin: mainSiteOrigin},
		{Origin: "https://carrel.lab.example", ReportTo: "off"},
		{Origin: "https://carrel.lab.example", Issuer: c.Issuer, Orgs: &OrgsConfig{}},
	} {
		if got := other.reportTarget(); got != "" {
			t.Fatalf("%+v reports to %q", other, got)
		}
	}
	if got := (Config{Issuer: "https://auth.winlab.tw/x", ReportTo: "https://main.example/"}).reportTarget(); got != "https://main.example" {
		t.Fatalf("report_to: %q", got)
	}
	for v, ok := range map[string]bool{"": true, "off": true, "https://main.example": true, "https://main.example/": true,
		"http://main.example": false, "https://main.example/x": false, "https://u@main.example": false, "main.example": false} {
		if validReportTo(v) != ok {
			t.Fatalf("validReportTo(%q) = %v", v, !ok)
		}
	}

	path := filepath.Join(t.TempDir(), orgReportKeyFile)
	key, err := orgReportKey(path)
	if err != nil || len(key) != 64 {
		t.Fatalf("orgReportKey: %q %v", key, err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("the key file is %v", st.Mode().Perm())
	}
	if again, _ := orgReportKey(path); again != key {
		t.Fatal("the key changed between reports")
	}
	// A damaged key file is an error, not a quiet new key.
	_ = os.WriteFile(path, []byte("not a key\n"), 0o600)
	if _, err := orgReportKey(path); err == nil {
		t.Fatal("a damaged key file made a new key")
	}

	// sendOrgReport against a main site: bearer key, JSON body, no redirect.
	var seen *http.Request
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		if r.URL.Path == "/v1/orgs/report" {
			w.WriteHeader(202)
			_, _ = w.Write([]byte(`{"ok":true,"state":"pending","fingerprint":"x"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer main.Close()
	client := &http.Client{CheckRedirect: noRedirect}
	state, err := sendOrgReport(context.Background(), client, main.URL, key, D{"origin": c.Origin})
	if err != nil || state != "pending" || seen.Header.Get("Authorization") != "Bearer "+key || seen.Method != "POST" {
		t.Fatalf("sendOrgReport: %q %v", state, err)
	}
	if _, err := sendOrgReport(context.Background(), client, main.URL+"/moved", key, D{}); err == nil {
		t.Fatal("a redirect counted as a report")
	}
}

// A claim code in a report binds the box's key, with no admin in the loop,
// for an organization that has no key yet; never a second key (#1680).
func TestAClaimCodeBindsTheBoxsReportKey(t *testing.T) {
	app, _ := noMachinesApp(t)
	p := app.Platform
	p.Config.Orgs = &OrgsConfig{}
	admin := person("carol", true)
	e := func() *Execution { return p.execution(context.Background()) }
	code := str(e().Admin("org_create", D{"name": "lab-a", "origin": "https://carrel.lab-a.example"}, admin)["claim_code"])
	post := func(key string, body D) (int, D) {
		w := requestApp(app, "POST", "/v1/orgs/report", string(encoded(body)), map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + key})
		var d D
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d
	}
	report := D{"origin": "https://carrel.lab-a.example", "version": "v0.64.0", "status": "ok"}
	keyA, keyB := strings.Repeat("a1", 32), strings.Repeat("b2", 32)

	// A wrong code binds nothing, and the organization is not claimed yet.
	if status, _ := post(keyA, merge(report, D{"claim": "ccc_wrong"})); status != 401 {
		t.Fatalf("a wrong code: %d", status)
	}
	if status, d := post(keyA, merge(report, D{"claim": code})); status != 200 || d["state"] != "accepted" {
		t.Fatalf("the claim code: %d %s", status, encoded(d))
	}
	org := e().S.SiteGet(orgKind, "lab-a")
	if org["report_key_sha256"] != digest(keyA) || org["claimed_at"] == nil {
		t.Fatalf("bound: %s", encoded(org))
	}
	if obj(e().S.SiteGet(orgHealthKind, "lab-a")["report"])["version"] != "v0.64.0" {
		t.Fatal("the first report was not kept")
	}
	// The key alone names the box from now on.
	if status, d := post(keyA, report); status != 200 || d["state"] != "accepted" {
		t.Fatalf("the bound key: %d %s", status, encoded(d))
	}
	// The same code never binds a second key: that waits for an admin.
	if status, d := post(keyB, merge(report, D{"claim": code})); status != 202 || d["state"] != "pending" {
		t.Fatalf("a second key: %d %s", status, encoded(d))
	}
	if e().S.SiteGet(orgKind, "lab-a")["report_key_sha256"] != digest(keyA) {
		t.Fatal("the second key replaced the first")
	}

	// An expired code binds nothing.
	late := str(e().Admin("org_create", D{"name": "lab-b", "origin": "https://carrel.lab-b.example"}, admin)["claim_code"])
	o := e().S.SiteGet(orgKind, "lab-b")
	o["claim_expires"] = now() - 1
	e().S.SitePut(orgKind, "lab-b", o)
	if status, _ := post(keyB, D{"origin": "https://carrel.lab-b.example", "claim": late}); status != 401 {
		t.Fatalf("an expired code: %d", status)
	}

	// The box side: a box with a claim code sends it with its report.
	box, _ := noMachinesApp(t)
	box.Platform.Config.ReportClaim = code
	if box.Platform.execution(context.Background()).orgReport()["claim"] != code {
		t.Fatal("the box does not send its claim code")
	}
}
