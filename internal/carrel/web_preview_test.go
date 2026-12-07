package carrel

import (
	"context"
	"net/http"
	"os"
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
	p, _ := fixture(t)
	p.sshProbe = func(context.Context, D) bool { return true }
	p.wg.Add(1)
	go p.Operations.Loop()
	alice := person("alice", true)
	app := NewApp(p, testVerifier{who: alice})
	ctx := context.Background()
	for _, m := range []D{{"name": "web-1", "cpu": 2, "memory_mb": 4096, "disk_gb": 40}, {"name": "db", "cpu": 1, "memory_mb": 2048, "disk_gb": 20}, {"name": "scratch"}, {"name": "gpu-train", "cpu": 8, "memory_mb": 32768, "disk_gb": 200}} {
		if r := app.Call(ctx, "machine_create", merge(m, D{"wait_seconds": 30, "ssh_keys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPreviewKeyPreviewKeyPreviewKey preview"}}), alice); !boolean(r["ok"]) {
			t.Fatal(r)
		}
	}
	app.Call(ctx, "machine_power", D{"machine": "scratch", "action": "stop", "wait_seconds": 30}, alice)
	p.Store.OAuthPut("web", digest("preview"), D{"access": "preview", "expires": time.Now().Unix() + 3600, "created": time.Now().Unix()}, webSessionTTL)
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
