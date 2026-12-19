package carrel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{"Location": {"https://elsewhere.example/healthz"}}}
}

// The main site reads each box's public /healthz: up or not, its version,
// when it last answered and since when it has answered without a gap. The
// home shows that, and org_list returns it.
func TestTheMainSiteChecksEachOrganization(t *testing.T) {
	app, _ := noMachinesApp(t)
	p := app.Platform
	p.Config.Orgs = &OrgsConfig{}
	admin := person("carol", true)
	e := func() *Execution { return p.execution(context.Background()) }
	for _, o := range [][2]string{{"lab-a", "https://carrel.lab-a.example"}, {"lab-b", "https://carrel.lab-b.example"}, {"lab-c", "https://carrel.lab-c.example"}, {"lab-d", "https://carrel.lab-d.example"}} {
		e().Admin("org_create", D{"name": o[0], "origin": o[1]}, admin)
	}
	for _, name := range []string{"lab-a", "lab-b", "lab-d"} {
		org := e().S.SiteGet(orgKind, name)
		org["claimed_at"] = now()
		e().S.SitePut(orgKind, name, org)
	}
	replies := map[string]func() (*http.Response, error){
		"carrel.lab-a.example": func() (*http.Response, error) {
			return answer(200, `{"status":"ok","service":"carrel","version":"v0.51.0","revision":"hidden-revision","by":"someone"}`), nil
		},
		"carrel.lab-b.example": func() (*http.Response, error) { return answer(502, "bad gateway"), nil },
		"carrel.lab-c.example": func() (*http.Response, error) { return nil, io.ErrUnexpectedEOF },
		// A redirect is not followed: the box answers itself or not at all.
		"carrel.lab-d.example": func() (*http.Response, error) { return answer(302, ""), nil },
	}
	var mu sync.Mutex
	asked := []string{}
	client := orgHealthClient()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/status" && r.Method == "GET" {
			// Only a box that is up is asked; lab-a also says one thing that
			// is not a number.
			if r.URL.Host != "carrel.lab-a.example" {
				t.Errorf("asked %s for its capacity", r.URL.Host)
			}
			return answer(200, `{"node":{"cpu":{"logical_cpus":32}},"allocated":{"vcpu":{"limit":64,"committed":12,"remaining":52},"memory_gib":{"limit":256.4,"committed":40},"disk_gib":{"limit":"lots","committed":1}},"tenants":[]}`), nil
		}
		if r.URL.Path != "/healthz" || r.Method != "GET" {
			t.Errorf("asked %s %s", r.Method, r.URL)
		}
		mu.Lock()
		asked = append(asked, r.URL.Host)
		reply := replies[r.URL.Host]
		mu.Unlock()
		return reply()
	})
	p.CheckOrgs(context.Background(), client)
	if len(asked) != 4 {
		t.Fatalf("asked %v", asked)
	}
	a := orgHealthView(e().S.SiteGet(orgHealthKind, "lab-a"))
	if a["up"] != true || a["version"] != "v0.51.0" || a["up_since"] != a["checked_at"] || a["last_ok_at"] != a["checked_at"] {
		t.Fatalf("lab-a: %v", a)
	}
	// What it has and uses, kept only where both are numbers; how fast it
	// answered; one check, up.
	if c := obj(a["capacity"]); num(obj(c["vcpu"])["used"]) != 12 || num(obj(c["memory_gib"])["total"]) != 256 || c["disk_gib"] != nil || a["latency_ms"] == nil || a["uptime_24h"] != 1.0 {
		t.Fatalf("lab-a detail: %v", a)
	}
	// Not reachable from outside is no failure: the day counts nothing for
	// it (#1609).
	for name, problem := range map[string]string{"lab-b": "http 502", "lab-c": "unreachable", "lab-d": "http 302"} {
		if h := orgHealthView(e().S.SiteGet(orgHealthKind, name)); h["up"] != false || h["problem"] != problem || h["up_since"] != nil || h["uptime_24h"] != nil || h["latency_ms"] != nil || h["state"] != "unreachable" {
			t.Fatalf("%s: %v", name, h)
		}
	}

	// Up again keeps the first time it came up; down keeps when it last
	// answered and drops up_since.
	first := e().S.SiteGet(orgHealthKind, "lab-a")
	first["up_since"], first["last_ok_at"] = num(first["up_since"])-7200, num(first["last_ok_at"])-7200
	e().S.SitePut(orgHealthKind, "lab-a", first)
	p.CheckOrgs(context.Background(), client)
	again := e().S.SiteGet(orgHealthKind, "lab-a")
	if num(again["up_since"]) != num(first["up_since"]) || num(again["last_ok_at"]) <= num(first["last_ok_at"]) {
		t.Fatalf("lab-a up again: %v", again)
	}
	body := requestApp(app, "GET", "/", "", map[string]string{"Host": "carrel.test"}).Body.String()
	for _, want := range []string{"Organizations", "v0.51.0", "carrel.lab-a.example", "Not installed", "12 / 64", "256 GiB", "Uptime (24h)", "100%", "Updated less than a minute ago"} {
		if !strings.Contains(body, want) {
			t.Fatalf("the home has no %q: %s", want, body)
		}
	}
	// lab-c, not installed, shows no day: only the 3 claimed boxes do. Only
	// lab-a has a share; a box not reachable from outside adds nothing to it.
	if n := strings.Count(body, `class="uptime"`); n != 3 {
		t.Fatalf("%d organizations show a day: %s", n, body)
	}
	if n := strings.Count(body, "No checks yet"); n != 2 {
		t.Fatalf("%d organizations show a share of the day", n)
	}
	for _, gone := range []string{"Up for", "Not reachable from outside"} {
		if strings.Contains(body, gone) {
			t.Fatalf("the home still says %q", gone)
		}
	}
	for _, leak := range []string{"carol", "carrel-lab-a", "someone", "hidden-revision"} {
		if strings.Contains(body, leak) {
			t.Fatalf("the home shows %q", leak)
		}
	}
	mu.Lock()
	replies["carrel.lab-a.example"] = func() (*http.Response, error) { return answer(200, `{"status":"ok","service":"other"}`), nil }
	mu.Unlock()
	p.CheckOrgs(context.Background(), client)
	down := e().S.SiteGet(orgHealthKind, "lab-a")
	if boolean(down["up"]) || down["up_since"] != nil || num(down["last_ok_at"]) != num(again["last_ok_at"]) || down["problem"] != "not carrel" {
		t.Fatalf("lab-a down: %v", down)
	}
	if !strings.Contains(requestApp(app, "GET", "/", "", map[string]string{"Host": "carrel.test"}).Body.String(), "Last heard from less than a minute ago") {
		t.Fatal("the home does not say when lab-a was last heard from")
	}

	var listed D
	for _, o := range arr(e().Admin("org_list", D{}, admin)["orgs"]) {
		if obj(o)["name"] == "lab-a" {
			listed = obj(o)
		}
	}
	if h := obj(listed["health"]); h["up"] != false || h["last_ok_at"] == nil {
		t.Fatalf("org_list: %v", listed)
	}
}

func TestAVersionThatIsNotOneIsDropped(t *testing.T) {
	client := &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		return answer(200, `{"status":"ok","service":"carrel","version":"<script>"}`), nil
	})}
	if v, problem, _ := askOrgTimed(context.Background(), client, "https://carrel.x.example"); v != "" || problem != "" {
		t.Fatalf("%q %q", v, problem)
	}
}

// The history keeps a day in hourly buckets: each bucket counts its checks
// and those that found the box up; older buckets fall away.
func TestUptimeKeepsADayByTheHour(t *testing.T) {
	var h any
	start := 1_000_000 * 3600.0
	for i := 0; i < 30*60; i++ {
		h = recordUptime(h, start+float64(i)*60, i%60 != 0)
	}
	if n := len(arr(h)); n != uptimeBuckets {
		t.Fatalf("%d buckets", n)
	}
	first := arr(arr(h)[0])
	if num(first[0]) != start+6*3600 || num(first[1]) != 59 || num(first[2]) != 60 {
		t.Fatalf("oldest bucket %v", first)
	}
	if u := uptimeOf(h); u < 0.98 || u > 0.984 {
		t.Fatalf("uptime %v", u)
	}
	if uptimeOf(nil) != -1 {
		t.Fatal("no checks is not 0")
	}
}
