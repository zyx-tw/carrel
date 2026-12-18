package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestWebPreview serves the site's pages with made-up data for a browser, so
// a change to the pages can be looked at without a site. It runs only when
// CARREL_PREVIEW names an address, such as 127.0.0.1:3592, and serves for 10
// minutes. Set the cookie __Host-carrel_session=preview in the browser.
func TestWebPreview(t *testing.T) {
	addr := os.Getenv("CARREL_PREVIEW")
	if addr == "" {
		t.Skip("set CARREL_PREVIEW to serve the pages")
	}
	// CARREL_PREVIEW_PLUGIN serves a site with a plugin that keeps jobs and
	// scratch areas, to look at plugin objects and quota.
	if os.Getenv("CARREL_PREVIEW_PLUGIN") != "" {
		previewPlugin(t, addr)
		return
	}
	// CARREL_PREVIEW_MAIN serves the main site, which has no machines: its
	// admin registers organizations.
	if os.Getenv("CARREL_PREVIEW_MAIN") != "" {
		app, _ := noMachinesApp(t)
		app.Platform.Config.Orgs = &OrgsConfig{}
		servePreview(t, app.Platform, app, addr)
		return
	}
	p, b := fixture(t)
	// CARREL_PREVIEW_THEME is the site's theme, such as winlab.
	if name := os.Getenv("CARREL_PREVIEW_THEME"); name != "" {
		p.Config.Theme, _ = json.Marshal(name)
	}
	// CARREL_PREVIEW_SLOW_CREATE makes each machine made in the browser take
	// 8 seconds to copy its disk and 8 more until its SSH answers, to look at
	// its stages; one whose name has "fail" in it fails.
	var slowCreate atomic.Bool
	var booting sync.Map // name: when its SSH answers
	p.sshProbe = func(_ context.Context, m D) bool {
		until, ok := booting.Load(str(m["name"]))
		return !ok || time.Now().After(until.(time.Time))
	}
	// CARREL_PREVIEW_SLOW makes inventories slow, to look at the skeletons.
	slow := os.Getenv("CARREL_PREVIEW_SLOW") != ""
	answer := func(r D, target string) (any, error) {
		switch r["op"] {
		case "create":
			if name := str(obj(r["machine"])["name"]); slowCreate.Load() {
				time.Sleep(8 * time.Second)
				if strings.Contains(name, "fail") {
					return nil, errors.New("preview: the node could not copy the disk")
				}
				booting.Store(name, time.Now().Add(8*time.Second))
			}
		case "inventory":
			if slow {
				time.Sleep(3 * time.Second)
			}
			return baseInventory(), nil
		case "storage_usage":
			return []D{}, nil
		case "metrics":
			return previewHour(), nil
		}
		return D{"status": "running"}, nil
	}
	// The node reports the snapshot plugin, as a real site's does.
	withSnapshotPlugin(t, p, b, answer)
	p.wg.Add(1)
	go p.Operations.Loop()
	go (&recorder{p: p}).guests(t.Context())
	alice := person("alice", os.Getenv("CARREL_PREVIEW_MEMBER") == "") // an admin, or only a member
	alice["projects"] = []string{"winlab-projects/shared"}             // a second tenant to switch to
	app := NewApp(p, testVerifier{who: alice})
	ctx := context.Background()
	for _, m := range []D{{"name": "web-1", "cpu": 2, "memory_mb": 4096, "disk_gb": 40, "labels": D{"env": "prod"}}, {"name": "web-2", "labels": D{"env": "staging"}}, {"name": "db", "cpu": 1, "memory_mb": 2048, "disk_gb": 20, "labels": D{"env": "prod"}}, {"name": "scratch"}, {"name": "gpu-train", "cpu": 8, "memory_mb": 16384, "disk_gb": 80, "labels": D{"team": "ml"}}, {"name": "gpu-eval", "labels": D{"team": "ml"}}} {
		if r := app.Call(ctx, "machine_create", merge(m, D{"wait_seconds": 30, "ssh_keys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPreviewKeyPreviewKeyPreviewKeyAAAAAAAAAAAAA preview"}}), alice); !boolean(r["ok"]) {
			t.Fatal(r)
		}
	}
	app.Call(ctx, "machine_power", D{"machine": "scratch", "action": "stop", "wait_seconds": 30}, alice)
	for _, c := range []struct {
		tool string
		args D
	}{
		{"port_create", D{"machine": "web-1", "port": 8080, "proto": "tcp"}},
		{"port_create", D{"machine": "db", "port": 5432, "proto": "tcp"}},
		{"domain_create", D{"machine": "web-1", "sub": "www", "target_port": 8080}},
		{"network_create", D{"name": "backend"}},
		{"peer_create", D{"machine": "db", "port": 5432, "from_tenant": "shared"}},
		{"vip_create", D{"name": "front", "machines": []any{"web-1", "db"}}},
		{"vpn_client_create", D{"name": "laptop", "public_key": "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=", "hours": 8}},
	} {
		if r := app.Call(ctx, c.tool, merge(c.args, D{"wait_seconds": 30}), alice); !boolean(r["ok"]) {
			t.Logf("%s: %v", c.tool, r)
		}
	}
	if os.Getenv("CARREL_PREVIEW_SLOW_CREATE") != "" {
		app.Call(ctx, "ssh_key_create", D{"key": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPreviewKeyPreviewKeyPreviewKeyAAAAAAAAAAAAA preview"}, alice)
		p.Config.GuestReadyTimeout = 60
		slowCreate.Store(true)
	}
	for _, n := range []string{"before-upgrade", "clean-install"} {
		if r := app.Call(ctx, "snapshot_create", D{"machine": "web-1", "name": n, "wait_seconds": 30}, alice); !boolean(r["ok"]) {
			t.Logf("snapshot_create: %v", r)
		}
	}
	slowPluginRuns(b, 20*time.Second)
	// A node's report of its plugins ages out: say it again while serving.
	go func() {
		for range time.Tick(30 * time.Second) {
			reportPlugins(p, []PluginInfo{snapshotPluginInfo()})
		}
	}()
	servePreview(t, p, app, addr)
}

// slowPluginRuns keeps each plugin run that starts from now on running for
// a while, to look at the work in progress.
func slowPluginRuns(b *fakeBackend, run time.Duration) {
	var mu sync.Mutex
	started := map[string]time.Time{}
	inner := b.call
	b.call = func(r D, target string) (any, error) {
		key := str(r["idempotency_key"])
		mu.Lock()
		at, seen := started[key]
		if r["op"] == "plugin" && r["call"] == "start" && !seen {
			started[key] = time.Now()
		}
		mu.Unlock()
		if r["op"] == "plugin" && r["call"] == "get" && seen && time.Since(at) < run {
			return D{"idempotency_key": key, "state": "running", "done": false, "progress": int(100 * time.Since(at) / run)}, nil
		}
		return inner(r, target)
	}
}

// previewHour is an hour of made-up samples, to look at the charts.
func previewHour() []D {
	out, from := []D{}, time.Now().Unix()/60*60-59*60
	for i := range 60 {
		x := float64(i)
		busy := math.Max(0, math.Sin(x/7)) * (0.6 + 0.3*math.Sin(x*1.7))
		out = append(out, D{"time": from + int64(i)*60, "maxcpu": 2, "maxmem": 4 * GiB, "cpu": 0.04 + 0.8*busy, "mem": int64((1.4 + 0.9*x/60 + 0.2*busy) * float64(GiB)),
			"netin": 2e5 + 9e6*busy, "netout": 1e5 + 3e6*math.Abs(math.Sin(x/5)), "diskread": 3e5 * math.Abs(math.Cos(x/9)), "diskwrite": 1e6 * busy})
	}
	return out
}

func servePreview(t *testing.T, p *Platform, app *App, addr string) {
	p.Store.OAuthPut("web", digest("preview"), D{"access": "preview", "expires": time.Now().Unix() + 3600, "created": time.Now().Unix()}, webSessionIdle)
	origin := p.Config.Origin
	srv := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The browser's origin is the preview address; the pages check carrel's.
		if r.Header.Get("Origin") != "" {
			r.Header.Set("Origin", origin)
		}
		r.RemoteAddr, r.Host = "203.0.113.9:1234", "carrel.test"
		app.ServeHTTP(w, r)
	})}
	go func() { time.Sleep(10 * time.Minute); _ = srv.Close() }()
	t.Logf("serving %s", addr)
	_ = srv.ListenAndServe()
}

func previewPlugin(t *testing.T, addr string) {
	p, _, u := withJobsPlugin(t, 2)
	if name := os.Getenv("CARREL_PREVIEW_THEME"); name != "" {
		p.Config.Theme, _ = json.Marshal(name)
	}
	alice := person("alice", true)
	app := NewApp(p, testVerifier{who: alice})
	ctx := context.Background()
	for _, n := range []string{"eval-1", "train-a"} {
		app.Call(ctx, "jobs_submit", D{"machine": "web", "name": n, "wait_seconds": 5}, alice)
	}
	app.Call(ctx, "jobs_scratch-make", D{"machine": "web", "name": "scratch", "wait_seconds": 5}, alice)
	u.set("jobs/job/10100/train-a", D{"gpu_hours": 4}, false)
	u.set("jobs/job/10100/eval-1", D{"gpu_hours": 0.03}, true)
	u.setOutcome("jobs/job/10100/eval-1", "succeeded")
	u.set("jobs/scratch/10100/scratch", D{"scratch_gb": 1.25}, false)
	u.mu.Lock()
	u.answer["jobs/job/10100/train-a"]["fields"] = D{"status": "queued", "queue": "h200q", "cluster_state": "PENDING", "estimated_start": "2026-12-12T09:30:00Z", "results": "results/train-a/"}
	u.answer["jobs/job/10100/eval-1"]["fields"] = D{"status": "done", "queue": "trialq", "results": "results/eval-1/"}
	u.mu.Unlock()
	refreshUsage(p)
	servePreview(t, p, app, addr)
}

// TestAccountsPreview serves a site with no issuer, for a browser with a
// virtual passkey. CARREL_ACCOUNTS_PREVIEW is the port on localhost, the
// origin passkeys are bound to. It logs an invitation for the admin alice
// and serves for 10 minutes.
func TestAccountsPreview(t *testing.T) {
	port := os.Getenv("CARREL_ACCOUNTS_PREVIEW")
	if port == "" {
		t.Skip("set CARREL_ACCOUNTS_PREVIEW to serve the pages")
	}
	app := accountsApp(t)
	origin := "http://localhost:" + port
	app.Platform.Config.Origin = origin
	app = NewApp(app.Platform, nil)
	invite, err := InviteAccount(app.Platform.Store, app.Platform.Config, "alice", true)
	must(err)
	t.Logf("invite %s", invite["invite_url"])
	// Made-up people in each state, for the admin page.
	app.Platform.Store.Transaction(func(tx *Store) {
		newAccount(tx, "", "dave", accountPending, false)
		inviteAccount(tx, origin, "erin", false)
		newAccount(tx, "", "carol", accountRevoked, false)
	})
	srv := &http.Server{Addr: "127.0.0.1:" + port, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "203.0.113.9:1234"
		app.ServeHTTP(w, r)
	})}
	go func() { time.Sleep(10 * time.Minute); _ = srv.Close() }()
	_ = srv.ListenAndServe()
}

// TestMainSitePreview serves a main site (no_machines, orgs on) with made-up
// organizations and members. CARREL_MAIN_PREVIEW is the address; set the
// cookie __Host-carrel_session=preview.
func TestMainSitePreview(t *testing.T) {
	addr := os.Getenv("CARREL_MAIN_PREVIEW")
	if addr == "" {
		t.Skip("set CARREL_MAIN_PREVIEW to serve the pages")
	}
	app, _ := noMachinesApp(t)
	p := app.Platform
	p.Config.Orgs = &OrgsConfig{}
	admin := person("carol", true)
	e := p.execution(context.Background())
	for _, o := range [][2]string{{"lab-a", "https://carrel.lab-a.example.org"}, {"lab-b", "https://carrel.lab-b.example.net"}} {
		e.Admin("org_create", D{"name": o[0], "origin": o[1]}, admin)
	}
	// lab-a has claimed its code.
	org := e.S.SiteGet(orgKind, "lab-a")
	org["claimed_at"] = now()
	e.S.SitePut(orgKind, "lab-a", org)
	var history any
	for i := 0; i < 24*60; i++ {
		// Down for 20 minutes, 9 hours ago.
		history = recordUptime(history, now()-float64(24*60-i)*60, i < 15*60 || i > 15*60+20)
	}
	e.S.SitePut(orgHealthKind, "lab-a", D{"up": true, "checked_at": now(), "last_ok_at": now(), "up_since": now() - 3*86400, "version": "v0.52.0", "latency_ms": 38.4, "history": history,
		"capacity": D{"vcpu": D{"total": 256, "used": 84}, "memory_gib": D{"total": 460, "used": 371}, "disk_gib": D{"total": 7200, "used": 6900}}})
	for _, who := range []D{person("alice", false), person("bob", false)} {
		app.Call(context.Background(), "whoami", D{}, who)
	}
	p.Store.OAuthPut("web", digest("preview"), D{"access": "preview", "expires": time.Now().Unix() + 3600, "created": time.Now().Unix()}, webSessionIdle)
	origin := p.Config.Origin
	srv := &http.Server{Addr: addr, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "" {
			r.Header.Set("Origin", origin)
		}
		r.RemoteAddr, r.Host = "203.0.113.9:1234", "carrel.test"
		app.ServeHTTP(w, r)
	})}
	go func() { time.Sleep(10 * time.Minute); _ = srv.Close() }()
	t.Logf("serving %s", addr)
	_ = srv.ListenAndServe()
}
