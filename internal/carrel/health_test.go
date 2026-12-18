package carrel

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func fakeProbe() healthProbe {
	return healthProbe{
		get:  func(context.Context, string, string) (int, error) { return 200, nil },
		dial: func(context.Context, string) error { return nil },
		look: func(context.Context, string) ([]string, error) { return []string{"192.0.2.1"}, nil },
	}
}

// statusPageAs opens /status in a browser session of who, or with none.
func statusPageAs(t *testing.T, p *Platform, who D, accept string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{"Accept": accept}
	if who != nil {
		p.Store.OAuthPut("web", digest("sid"), D{"access": "token", "expires": time.Now().Unix() + 300, "created": time.Now().Unix()}, webSessionTTL)
		headers["Cookie"] = webCookie + "=sid"
	}
	return requestApp(NewApp(p, testVerifier{who: who}), "GET", "/status", "", headers)
}

func partOf(t *testing.T, p *Platform, at time.Time, id string) partHealth {
	t.Helper()
	for _, s := range p.health(at) {
		for _, part := range s.Parts {
			if part.ID == id {
				return part
			}
		}
	}
	t.Fatalf("no part %s in %v", id, p.health(at))
	return partHealth{}
}

func TestOneFailedCheckIsABlipAndTwoAreDown(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	at := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	probe := fakeProbe()
	p.CheckHealth(context.Background(), probe, at, at)
	if h := partOf(t, p, at, "entry"); h.State != healthOK || h.Uptime != 1 || len(h.Days) != healthDays || h.Days[0].State != "" {
		t.Fatalf("%+v", h)
	}
	probe.get = func(_ context.Context, url, _ string) (int, error) {
		if strings.HasSuffix(url, "/healthz") {
			return 0, errors.New("connection refused")
		}
		return 200, nil
	}
	at = at.Add(time.Minute)
	p.CheckHealth(context.Background(), probe, at, at)
	if h := partOf(t, p, at, "entry"); h.State != healthOK {
		t.Fatalf("one failure already counts: %+v", h)
	}
	at = at.Add(time.Minute)
	p.CheckHealth(context.Background(), probe, at, at)
	h := partOf(t, p, at, "entry")
	if today := h.Days[healthDays-1]; h.State != healthDown || today.State != healthDown || today.Down != 1 || h.Uptime > 0.67 || h.Uptime < 0.66 {
		t.Fatalf("%+v", h)
	}
	if h := partOf(t, p, at, "control"); h.State != healthOK {
		t.Fatalf("%+v", h)
	}
}

func TestMinutesTheControlPlaneDidNotRunAreDown(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	at := time.Date(2026, 12, 15, 23, 50, 0, 0, time.UTC)
	p.CheckHealth(context.Background(), fakeProbe(), at, at)
	// A restart is no outage.
	at = at.Add(2 * time.Minute)
	p.CheckHealth(context.Background(), fakeProbe(), at, at)
	if h := partOf(t, p, at, "control"); h.Uptime != 1 {
		t.Fatalf("a restart counts as down: %+v", h)
	}
	at = at.Add(20 * time.Minute)
	p.CheckHealth(context.Background(), fakeProbe(), at, at)
	h := partOf(t, p, at, "control")
	if h.State != healthOK || h.Days[healthDays-2].Down != 7 || h.Days[healthDays-1].Down != 12 {
		t.Fatalf("%+v", h.Days[healthDays-2:])
	}
	if h := partOf(t, p, at, "dns"); h.Uptime != 1 {
		t.Fatalf("nobody checked DNS then: %+v", h)
	}
}

func TestANodeThatDoesNotAnswerDegradesItsSite(t *testing.T) {
	p, b, _ := nodeFixture(t)
	ok := b.call
	b.call = func(r D, target string) (any, error) {
		if target == "node-02" {
			return nil, errors.New("no route to host")
		}
		return ok(r, target)
	}
	at := time.Now()
	for range 2 {
		at = at.Add(time.Minute)
		p.CheckHealth(context.Background(), fakeProbe(), at, at)
	}
	if h := partOf(t, p, at, "nodes"); h.State != healthDegraded || !strings.Contains(h.Detail, "carrel02") || h.Uptime != 1 {
		t.Fatalf("%+v", h)
	}
	// A member's page never names the node; an admin's does.
	for _, admin := range []bool{false, true} {
		if w := statusPageAs(t, p, person("alice", admin), "text/html"); w.Code != 200 || strings.Contains(w.Body.String(), "carrel02") != admin {
			t.Fatalf("admin %v: %d %s", admin, w.Code, w.Body)
		}
	}
	member := p.Execute(context.Background(), "status_get", D{}, person("alice", false))
	admin := p.Execute(context.Background(), "status_get", D{}, person("root", true))
	if strings.Contains(string(encoded(member)), "carrel02") || !strings.Contains(string(encoded(admin)), "carrel02") {
		t.Fatalf("%v\n%v", member, admin)
	}
}

func TestThePageShowsIncidentsAndProgramsKeepTheirJSON(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	p.CheckHealth(context.Background(), fakeProbe(), time.Now(), time.Now())
	admin := person("root", true)
	made := p.Execute(context.Background(), "incident_create", D{"title": "Panic <1>", "started_at": "2026-12-16T11:48:00+08:00", "happened": "It broke", "impact": "One call"}, admin)
	assertOK(t, made)
	id := str(obj(made["incident"])["id"])
	if !strings.HasPrefix(id, "2026-12-16-") {
		t.Fatal(id)
	}
	assertCode(t, p.Execute(context.Background(), "incident_update", D{"incident_id": id, "resolved_at": "2026-12-15T00:00:00Z"}, admin), "invalid")
	assertCode(t, p.Execute(context.Background(), "incident_create", D{"title": "x", "started_at": "2026-12-16T11:48:00+08:00", "happened": "x", "impact": "x"}, person("alice", false)), "forbidden")
	assertOK(t, p.Execute(context.Background(), "incident_update", D{"incident_id": id, "cause": "A closed page"}, admin))
	page := statusPageAs(t, p, person("alice", false), "text/html,*/*").Body.String()
	for _, want := range []string{"Everything works", "Panic &lt;1&gt;", "A closed page", "still going on", "2026-12-16 03:48 UTC", "Public entry"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in %s", want, page)
		}
	}
	// Without a session the page asks for one.
	if w := statusPageAs(t, p, nil, "text/html"); w.Code != 303 || w.Header().Get("Location") != "/signin" {
		t.Errorf("no sign-in asked: %d %s", w.Code, w.Body)
	}
	if w := statusPageAs(t, p, nil, "*/*"); !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || decode(w.Body.String())["allocated"] == nil {
		t.Errorf("programs lost their JSON: %s", w.Body)
	}
	assertOK(t, p.Execute(context.Background(), "incident_delete", D{"incident_id": id}, admin))
	if len(p.Store.incidents()) != 0 {
		t.Error("not deleted")
	}
}

func TestAPluginNoNodeReportsIsDownUntilItIsTakenAsRemoved(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	start := time.Now()
	at := start
	site := p.home().Name
	p.Store.SitePut(healthKind, healthID(site, "plugin:hpc"), D{"site": site, "part": "plugin:hpc", "state": healthOK, "since": float64(at.Unix()), "at": float64(at.Unix()), "days": D{}})
	p.CheckHealth(context.Background(), fakeProbe(), at, start)
	if h := partOf(t, p, at, "plugin:hpc"); h.State != healthOK || h.Name != "HPC" {
		t.Fatalf("judged before the agents report: %+v", h)
	}
	for range 2 {
		at = at.Add(4 * time.Minute)
		p.CheckHealth(context.Background(), fakeProbe(), at, start)
	}
	if h := partOf(t, p, at, "plugin:hpc"); h.State != healthDown {
		t.Fatalf("%+v", h)
	}
	at = at.Add(8 * 24 * time.Hour)
	p.CheckHealth(context.Background(), fakeProbe(), at, start)
	if p.Store.SiteGet(healthKind, healthID(site, "plugin:hpc")) != nil {
		t.Fatal("a removed plugin stays on the page")
	}
}

func TestANamePublicDNSNeverKnewIsNotBroken(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	probe := fakeProbe()
	gone := func(context.Context, string) ([]string, error) { return nil, errors.New("no such host") }
	found := probe.look
	probe.look = gone
	at := time.Now()
	site := p.home().Name
	p.CheckHealth(context.Background(), probe, at, at)
	if h := p.Store.SiteGet(healthKind, healthID(site, "dns")); h != nil {
		t.Fatalf("a name that is not public counts: %v", h)
	}
	probe.look = found
	p.CheckHealth(context.Background(), probe, at, at)
	probe.look = gone
	for range 2 {
		at = at.Add(time.Minute)
		p.CheckHealth(context.Background(), probe, at, at)
	}
	if h := partOf(t, p, at, "dns"); h.State != healthDown {
		t.Fatalf("a name that went away: %+v", h)
	}
}

func TestTheFirstCheckOfAPartCanBeABlipToo(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	probe := fakeProbe()
	probe.get = func(context.Context, string, string) (int, error) { return 502, nil }
	at := time.Now()
	p.CheckHealth(context.Background(), probe, at, at)
	if h := partOf(t, p, at, "entry"); h.State != healthOK {
		t.Fatalf("%+v", h)
	}
}

// The site's resources are on the status page for every signed-in member
// (#1923), not on the console's overview and admin pages.
func TestTheStatusPageShowsTheSiteResources(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return baseInventory(), nil }
	page := statusPageAs(t, p, person("alice", false), "text/html").Body.String()
	for _, want := range []string{"Resources", "Free to create", ">vCPU<", ">Memory<", ">Storage<", `role="meter"`, "data-pct="} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the status page", want)
		}
	}
	src, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), `call("capacity_get"`) {
		t.Error("app.js still draws the site's capacity; it is on /status")
	}
}
