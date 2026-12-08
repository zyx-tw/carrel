package carrel

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The main site checks an organization's own domain from outside in 4
// steps, stops at the first that fails and says how to fix it (#1598).
func TestTheMainSiteNamesTheMissingStepOfAnOrganizationsDomain(t *testing.T) {
	healthy := `{"status":"ok","service":"carrel","version":"v0.54.0"}`
	reply := healthy
	box := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reply == "502" {
			w.WriteHeader(502)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer box.Close()
	roots := box.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	records := map[string][]string{}
	probe := orgProbe{
		lookup: func(_ context.Context, host string) ([]string, error) {
			if a, ok := records[host]; ok {
				return a, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		},
		// 203.0.113.5 is the box; any other address refuses.
		dial: func(ctx context.Context, address string) (net.Conn, error) {
			if address == "203.0.113.5:443" || address == box.Listener.Addr().String() {
				return (&net.Dialer{}).DialContext(ctx, "tcp", box.Listener.Addr().String())
			}
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errorString("connection refused")}
		},
		roots: roots,
		now:   time.Now,
	}
	last := func(checks []D) D { return checks[len(checks)-1] }
	steps := func(checks []D) string {
		names := []string{}
		for _, c := range checks {
			names = append(names, str(c["check"]))
		}
		return strings.Join(names, ",")
	}

	// No record.
	c := probe.orgGoLive(context.Background(), "https://example.com")
	if steps(c) != "dns" || last(c)["ok"] != false || !strings.Contains(str(last(c)["fix"]), "A record") {
		t.Fatalf("no record: %s", encoded(c))
	}
	// A record at a private address: the internet cannot reach it.
	records["example.com"] = []string{"192.168.1.20"}
	c = probe.orgGoLive(context.Background(), "https://example.com")
	if steps(c) != "dns,port" || last(c)["ok"] != false || !strings.Contains(str(last(c)["fix"]), "private address") {
		t.Fatalf("private address: %s", encoded(c))
	}
	// A public address with nothing on 443.
	records["example.com"] = []string{"198.51.100.9"}
	c = probe.orgGoLive(context.Background(), "https://example.com")
	if steps(c) != "dns,port" || !strings.Contains(str(last(c)["fix"]), "Forward TCP 443") {
		t.Fatalf("closed port: %s", encoded(c))
	}
	// The box answers with a certificate for another name.
	records["carrel.lab.example"] = []string{"203.0.113.5"}
	c = probe.orgGoLive(context.Background(), "https://carrel.lab.example")
	if steps(c) != "dns,port,certificate" || !strings.Contains(str(last(c)["saw"]), "not carrel.lab.example") || !strings.Contains(str(last(c)["fix"]), "carrel-setup") {
		t.Fatalf("wrong name: %s", encoded(c))
	}
	// An expired certificate.
	records["example.com"] = []string{"203.0.113.5"}
	later := probe
	later.now = func() time.Time { return time.Now().Add(100 * 365 * 24 * time.Hour) }
	c = later.orgGoLive(context.Background(), "https://example.com")
	if steps(c) != "dns,port,certificate" || !strings.Contains(str(last(c)["saw"]), "expired") {
		t.Fatalf("expired: %s", encoded(c))
	}
	// The gateway answers, carrel does not.
	reply = "502"
	c = probe.orgGoLive(context.Background(), "https://example.com")
	if steps(c) != "dns,port,certificate,health" || !strings.Contains(str(last(c)["saw"]), "HTTP 502") {
		t.Fatalf("502: %s", encoded(c))
	}
	// Another server on 443.
	reply = `<html>hello</html>`
	c = probe.orgGoLive(context.Background(), "https://example.com")
	if !strings.Contains(str(last(c)["saw"]), "not answer as carrel") {
		t.Fatalf("another server: %s", encoded(c))
	}
	// Live: every step passes and none has a fix.
	reply = healthy
	c = probe.orgGoLive(context.Background(), "https://example.com")
	for _, step := range c {
		if step["ok"] != true || step["fix"] != nil {
			t.Fatalf("live: %s", encoded(c))
		}
	}
	if steps(c) != "dns,port,certificate,health" || !strings.Contains(str(last(c)["saw"]), "v0.54.0") {
		t.Fatalf("live: %s", encoded(c))
	}

	// Anyone may ask the main site to check a registered organization, at
	// most once in 10 seconds; a name not registered is 404.
	app, _ := noMachinesApp(t)
	p := app.Platform
	p.Config.Orgs = &OrgsConfig{}
	p.orgProbe = probe
	p.execution(context.Background()).Admin("org_create", D{"name": "lab", "origin": "https://example.com"}, person("carol", true))
	get := func(path string) (int, D) {
		w := requestApp(app, "GET", path, "", map[string]string{"Host": "carrel.test"})
		var d D
		_ = json.Unmarshal(w.Body.Bytes(), &d)
		return w.Code, d
	}
	if code, d := get("/v1/orgs/lab/check"); code != 200 || d["live"] != true || len(arr(d["checks"])) != 4 || d["origin"] != "https://example.com" {
		t.Fatalf("check: %d %s", code, encoded(d))
	}
	if code, _ := get("/v1/orgs/lab/check"); code != 429 {
		t.Fatalf("a second check at once: %d", code)
	}
	if code, _ := get("/v1/orgs/nobody/check"); code != 404 {
		t.Fatalf("a name not registered: %d", code)
	}

	// A claimed box that does not answer keeps its checks for org_list.
	org := p.execution(context.Background()).S.SiteGet(orgKind, "lab")
	org["claimed_at"] = now()
	p.execution(context.Background()).S.SitePut(orgKind, "lab", org)
	reply = "502"
	client := orgHealthClient()
	client.Transport = transport(func(*http.Request) (*http.Response, error) { return answer(502, ""), nil })
	p.CheckOrgs(context.Background(), client)
	h := orgHealthView(p.execution(context.Background()).S.SiteGet(orgHealthKind, "lab"))
	if c := arr(h["checks"]); len(c) != 4 || obj(c[3])["ok"] != false {
		t.Fatalf("org_list checks: %s", encoded(h))
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }
