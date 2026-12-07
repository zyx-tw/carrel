package carrel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeZone is the main site's Cloudflare zone: records by id.
type fakeZone struct {
	mu      sync.Mutex
	records map[string]D
	calls   []string
}

func (f *fakeZone) serve(t *testing.T) *httptest.Server {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer main-token" || !strings.HasPrefix(r.URL.Path, "/zones/main-zone/dns_records") {
			w.WriteHeader(403)
			_ = json.NewEncoder(w).Encode(D{"success": false})
			return
		}
		rid := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/zones/main-zone/dns_records"), "/")
		var body D
		_ = json.NewDecoder(r.Body).Decode(&body)
		var result any
		switch {
		case rid == "" && r.Method == "GET":
			list := []D{}
			for _, rec := range f.records {
				if n := r.URL.Query().Get("name"); n == "" || rec["name"] == n {
					list = append(list, rec)
				}
			}
			result = list
		case rid == "" && r.Method == "POST":
			body["id"] = "r" + str(len(f.records))
			f.records[str(body["id"])] = body
			result = body
		case f.records[rid] == nil:
			w.WriteHeader(404)
			_ = json.NewEncoder(w).Encode(D{"success": false})
			return
		case r.Method == "DELETE":
			delete(f.records, rid)
			result = D{"id": rid}
		default:
			result = f.records[rid]
		}
		_ = json.NewEncoder(w).Encode(D{"success": true, "result": result})
	}))
	t.Cleanup(s.Close)
	return s
}

// An organization claims its name once and then writes only its own zone,
// through the main site's Cloudflare token (#1547).
func TestAnOrganizationClaimsItsName(t *testing.T) {
	app, _ := noMachinesApp(t)
	zone := &fakeZone{records: map[string]D{"other": {"id": "other", "name": "www.orgs.test", "type": "A"}}}
	c := &app.Platform.Config
	c.Orgs = &OrgsConfig{Domain: "orgs.test"}
	c.CloudflareAPI, c.CloudflareZone, c.CloudflareToken = zone.serve(t).URL, "main-zone", "main-token"
	admin := person("carol", true)
	e := func() *Execution { return app.Platform.execution(context.Background()) }

	for _, bad := range []string{"mcp", "Nycu", "1lab", "auth"} {
		if attempt(func() { e().Admin("org_create", D{"name": bad}, admin) }) == nil {
			t.Fatalf("org_create took %q", bad)
		}
	}
	out := e().Admin("org_create", D{"name": "nycu"}, admin)
	code := str(out["claim_code"])
	if !strings.HasPrefix(code, orgClaimPrefix) || out["realm_labs_line"] != "nycu https://carrel.nycu.orgs.test" {
		t.Fatalf("org_create: %s", encoded(out))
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
	if status, _ := claim("ccc_wrong"); status != 401 {
		t.Fatalf("wrong code: %d", status)
	}
	status, v := claim(code)
	token := str(v["cloudflare_token"])
	if status != 200 || !strings.HasPrefix(token, orgDNSPrefix) || v["origin"] != "https://carrel.nycu.orgs.test" ||
		v["client_id"] != "carrel-nycu" || v["cloudflare_zone_api"] != "https://carrel.test/v1/dns/client/v4" || v["issuer"] != "https://issuer.test" {
		t.Fatalf("claim: %d %s", status, encoded(v))
	}
	if status, _ := claim(code); status != 401 {
		t.Fatalf("a code worked twice: %d", status)
	}

	dns := func(method, path, body, bearer string) (int, D) {
		w := requestApp(app, method, "/v1/dns/client/v4"+path, body, map[string]string{"Authorization": "Bearer " + bearer, "Content-Type": "application/json", "Host": "carrel.test"})
		var d D
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d
	}
	if status, _ := dns("GET", "/zones?name=nycu.orgs.test", "", "cod_wrong"); status != 401 {
		t.Fatalf("wrong token: %d", status)
	}
	_, d := dns("GET", "/zones?name=nycu.orgs.test", "", token)
	id := str(obj(arr(d["result"])[0])["id"])
	if id != str(v["cloudflare_zone"]) || len(id) != 32 {
		t.Fatalf("zone: %s", encoded(d))
	}
	records := "/zones/" + id + "/dns_records"
	if status, _ := dns("POST", records, `{"type":"A","name":"carrel.nycu.orgs.test","content":"192.0.2.1"}`, token); status != 200 {
		t.Fatalf("own record: %d", status)
	}
	for _, body := range []string{`{"type":"A","name":"www.orgs.test","content":"192.0.2.1"}`, `{"type":"NS","name":"nycu.orgs.test","content":"ns.evil"}`} {
		if status, _ := dns("POST", records, body, token); status != 403 {
			t.Fatalf("%s: %d", body, status)
		}
	}
	// Only the exact keys a box writes pass, each once, and the body that goes
	// on is rebuilt from them (review 12-07).
	for _, body := range []string{
		`{"type":"A","Name":"www.orgs.test","content":"192.0.2.1"}`,
		`{"type":"A","name":"z.nycu.orgs.test","NAME":"www.orgs.test","content":"192.0.2.1"}`,
		`{"type":"A","TYPE":"NS","name":"n.nycu.orgs.test","content":"ns.evil"}`,
		`{"type":"A","name":"z.nycu.orgs.test","name":"www.orgs.test","content":"192.0.2.1"}`,
		`{"type":"A","name":"z.nycu.orgs.test","content":"192.0.2.1","data":{"target":"x"}}`,
		`{"type":"A","name":"z.nycu.orgs.test","content":"192.0.2.1"} {"name":"www.orgs.test"}`,
		`{"type":"A","name":"z.nycu.orgs.test","content":192}`,
	} {
		if status, _ := dns("POST", records, body, token); status != 403 {
			t.Fatalf("%s: %d", body, status)
		}
	}
	own := ""
	for id, rec := range zone.records {
		if rec["name"] == "carrel.nycu.orgs.test" {
			own = id
		}
	}
	for _, body := range []string{`{"Name":"www.orgs.test"}`, `{"Type":"NS","content":"ns.evil"}`, `{"name":"carrel.nycu.orgs.test","name":"www.orgs.test"}`, `{"type":"NS"}`} {
		if status, _ := dns("PATCH", records+"/"+own, body, token); status != 403 {
			t.Fatalf("PATCH %s: %d", body, status)
		}
	}
	if status, _ := dns("PATCH", records+"/"+own, `{"content":"192.0.2.2","ttl":60,"proxied":false,"comment":"carrel"}`, token); status != 200 {
		t.Fatalf("own PATCH: %d", status)
	}
	for key := range zone.records[own] {
		if !slices.Contains([]string{"id", "name", "type", "content", "ttl", "proxied", "comment"}, key) {
			t.Fatalf("Cloudflare was sent %q", key)
		}
	}
	if _, d := dns("GET", records, "", token); len(arr(d["result"])) != 1 {
		t.Fatalf("list shows other names: %s", encoded(d))
	}
	if status, _ := dns("DELETE", records+"/other", "", token); status != 404 {
		t.Fatalf("deleted another name's record: %d", status)
	}
	if zone.records["other"] == nil {
		t.Fatal("the other record is gone")
	}
}
