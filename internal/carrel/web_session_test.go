package carrel

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// A session cookie works as the bearer token does, but only from the site's
// own pages: another origin cannot use it to change anything.
func TestASessionCallsToolsFromTheSitesOwnPages(t *testing.T) {
	app, _ := noMachinesApp(t)
	app.Platform.Store.OAuthPut("web", digest("sid"), D{"access": "token", "expires": time.Now().Unix() + 300, "created": time.Now().Unix()}, webSessionIdle)
	cookie := webCookie + "=sid"
	w := requestApp(app, "POST", "/v1/tools/whoami", "{}", map[string]string{"Cookie": cookie, "Origin": "https://carrel.test", "Host": "carrel.test"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"carol"`) {
		t.Fatalf("same origin: %d %s", w.Code, w.Body)
	}
	for name, headers := range map[string]map[string]string{
		"other origin":   {"Cookie": cookie, "Origin": "https://evil.test"},
		"no origin":      {"Cookie": cookie},
		"cross-site":     {"Cookie": cookie, "Origin": "https://carrel.test", "Sec-Fetch-Site": "cross-site"},
		"unknown cookie": {"Cookie": webCookie + "=other", "Origin": "https://carrel.test"},
	} {
		if w := requestApp(app, "POST", "/v1/tools/whoami", "{}", headers); w.Code != 403 && w.Code != 401 {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	// On the main site the home stays the product page, with Admin and a
	// Sign out form the page's own policy lets it send.
	w = requestApp(app, "GET", "/", "", map[string]string{"Cookie": cookie})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `action="/signout"`) || !strings.Contains(w.Body.String(), `href="/admin"`) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "form-action 'self'") {
		t.Fatalf("signed-in main site home: %d %s", w.Code, w.Body)
	}
	// A browser sends the Sign out form with Origin: null under no-referrer,
	// and the origin check refuses that (review of 2026-12-07).
	if p := w.Header().Get("Referrer-Policy"); p != "same-origin" {
		t.Fatalf("the signed-in page's Referrer-Policy is %q", p)
	}
	if w := requestApp(app, "GET", "/admin", "", map[string]string{"Cookie": cookie}); w.Code != 200 || !strings.Contains(w.Body.String(), `src="/web/app.js`) || !strings.Contains(w.Body.String(), "data-no-machines") {
		t.Fatalf("main site admin: %d %s", w.Code, w.Body)
	}
	// The main site runs no machines: a machine page goes home.
	if w := requestApp(app, "GET", "/m/web-1", "", map[string]string{"Cookie": cookie}); w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Fatalf("main site machine page: %d", w.Code)
	}
	if w := requestApp(app, "GET", "/m/web-1", "", nil); w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Fatalf("machine page without a session: %d", w.Code)
	}
	// An organization's site: the home and a machine page are the console,
	// which loads only its own script.
	p, _ := fixture(t)
	site := NewApp(p, testVerifier{who: person("carol", true)})
	p.Store.OAuthPut("web", digest("sid"), D{"access": "token", "expires": time.Now().Unix() + 300, "created": time.Now().Unix()}, webSessionIdle)
	for _, path := range []string{"/", "/m/web-1"} {
		w := requestApp(site, "GET", path, "", map[string]string{"Cookie": cookie})
		if w.Code != 200 || !strings.Contains(w.Body.String(), `src="/web/app.js`) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") ||
			!strings.Contains(w.Body.String(), `class="skeleton`) || strings.Contains(w.Body.String(), "data-no-machines") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := requestApp(app, "GET", "/web/app.js", "", nil); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("app.js: %d", w.Code)
	}
	// Sign out from another origin is refused; from the site it ends the session.
	if w := requestApp(app, "POST", "/signout", "", map[string]string{"Cookie": cookie, "Origin": "https://evil.test"}); w.Code != 403 {
		t.Fatalf("cross-origin sign out: %d", w.Code)
	}
	if w := requestApp(app, "POST", "/signout", "", map[string]string{"Cookie": cookie, "Origin": "https://carrel.test"}); w.Code != 200 {
		t.Fatalf("sign out: %d", w.Code)
	}
	if app.Platform.Store.OAuthGet("web", digest("sid")) != nil {
		t.Fatal("the session outlived sign out")
	}
}

// An access token about to expire is refreshed once with the issuer; a
// refresh the issuer refuses ends the session.
func TestASessionRefreshesItsToken(t *testing.T) {
	p, _ := fixture(t)
	refreshes, refuse := 0, false
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		must(r.ParseForm())
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "r1" || refuse {
			jsonResponse(w, 400, D{"error": "invalid_grant"})
			return
		}
		refreshes++
		jsonResponse(w, 200, D{"access_token": "a2", "refresh_token": "r1", "expires_in": 300})
	}))
	defer issuer.Close()
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client()}
	p.Store.OAuthPut("web", "s", D{"access": "a1", "refresh": "r1", "expires": time.Now().Unix() + 5, "created": time.Now().Unix()}, webSessionIdle)
	for range 2 {
		if got, err := o.sessionAccess(t.Context(), "s"); err != nil || got != "a2" {
			t.Fatalf("refresh: %q %v", got, err)
		}
	}
	if refreshes != 1 {
		t.Fatalf("refreshed %d times", refreshes)
	}
	refuse = true
	p.Store.OAuthPut("web", "s", D{"access": "a1", "refresh": "r1", "expires": time.Now().Unix(), "created": time.Now().Unix()}, webSessionIdle)
	if _, err := o.sessionAccess(t.Context(), "s"); err != errNoSession || p.Store.OAuthGet("web", "s") != nil {
		t.Fatalf("refused refresh: %v", err)
	}
}

// A session lasts as long as it is used, up to webSessionMax: one signed
// in more than 12 hours ago still refreshes, and each refresh keeps it for
// another webSessionIdle (#1934). One past webSessionMax is over.
func TestASessionLastsWhileItIsUsed(t *testing.T) {
	p, _ := fixture(t)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"access_token": "a2", "refresh_token": "r2", "expires_in": 1800, "refresh_expires_in": 0})
	}))
	defer issuer.Close()
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client()}
	day := int64(24 * 3600)
	p.Store.OAuthPut("web", "s", D{"access": "a1", "refresh": "r1", "expires": time.Now().Unix(), "created": time.Now().Unix() - 20*day}, 60)
	if got, err := o.sessionAccess(t.Context(), "s"); err != nil || got != "a2" {
		t.Fatalf("a 20-day-old session: %q %v", got, err)
	}
	rows := p.Store.Rows("SELECT expires FROM oauth WHERE kind='web' AND id='s'")
	if left := int64(num(rows[0]["expires"])) - time.Now().Unix(); left < int64(webSessionIdle)-60 {
		t.Fatalf("the refresh kept the session for %d s", left)
	}
	// Near webSessionMax the row ends with it, not webSessionIdle later.
	p.Store.OAuthPut("web", "s", D{"access": "a1", "refresh": "r1", "expires": time.Now().Unix(), "created": time.Now().Unix() - int64(webSessionMax) + day}, 60)
	if _, err := o.sessionAccess(t.Context(), "s"); err != nil {
		t.Fatal(err)
	}
	rows = p.Store.Rows("SELECT expires FROM oauth WHERE kind='web' AND id='s'")
	if left := int64(num(rows[0]["expires"])) - time.Now().Unix(); left > day+60 {
		t.Fatalf("a session past its maximum is kept %d s", left)
	}
	p.Store.OAuthPut("web", "s", D{"access": "a1", "refresh": "r1", "expires": time.Now().Unix() + 300, "created": time.Now().Unix() - int64(webSessionMax) - 1}, 60)
	if _, err := o.sessionAccess(t.Context(), "s"); err != errNoSession {
		t.Fatalf("a session past its maximum: %v", err)
	}
}

// An organization's page without a session, or with one that ended, signs
// in and comes back to it (#1934).
func TestAnEndedSessionSignsInAndComesBack(t *testing.T) {
	p, _ := fixture(t)
	site := NewApp(p, testVerifier{who: person("carol", true)})
	for name, headers := range map[string]map[string]string{
		"no cookie":     nil,
		"ended session": {"Cookie": webCookie + "=gone"},
	} {
		w := requestApp(site, "GET", "/m/web-1?tenant=lab", "", headers)
		if w.Code != 303 || w.Header().Get("Location") != "/signin?next=%2Fm%2Fweb-1%3Ftenant%3Dlab" {
			t.Fatalf("%s: %d %q", name, w.Code, w.Header().Get("Location"))
		}
	}
	if w := requestApp(site, "GET", "/", "", nil); w.Code != 303 || w.Header().Get("Location") != "/signin" {
		t.Fatalf("home: %d %q", w.Code, w.Header().Get("Location"))
	}
}

// audit_list all reads the whole site's audit, for admins only.
func TestAdminsReadTheWholeAudit(t *testing.T) {
	p, _ := fixture(t)
	ctx := t.Context()
	app := NewApp(p, testVerifier{who: person("alice", false)})
	app.Call(ctx, "ssh_key_list", D{}, person("bob", false))
	if r := app.Call(ctx, "audit_list", D{"all": true}, person("alice", false)); boolean(r["ok"]) {
		t.Fatalf("a member read the whole audit: %v", r)
	}
	r := app.Call(ctx, "audit_list", D{"all": true}, person("alice", true))
	if !boolean(r["ok"]) || len(arr(r["entries"])) == 0 {
		t.Fatalf("admin: %v", r)
	}
	if r := app.Call(ctx, "audit_list", D{"all": true, "tenant": "alice"}, person("alice", true)); boolean(r["ok"]) {
		t.Fatal("all with tenant was accepted")
	}
}

// A sign-in from a browser that holds a session replaces that session's row.
func TestASignInReplacesTheBrowsersOldSession(t *testing.T) {
	app, _ := noMachinesApp(t)
	store := app.Platform.Store
	store.OAuthPut("web", digest("old"), D{"access": "token", "expires": time.Now().Unix() + 300, "created": time.Now().Unix()}, webSessionIdle)
	store.OAuthPut("web", digest("other"), D{"access": "token", "expires": time.Now().Unix() + 300, "created": time.Now().Unix()}, webSessionIdle)
	o := &OAuth{Store: store}
	r := httptest.NewRequest("GET", "/oauth/callback", nil)
	r.Header.Set("Cookie", webCookie+"=old")
	w := httptest.NewRecorder()
	o.startSession(w, r, D{"access_token": "new", "expires_in": 300})
	if store.OAuthGet("web", digest("old")) != nil {
		t.Fatal("the old session lives on")
	}
	if store.OAuthGet("web", digest("other")) == nil {
		t.Fatal("another browser's session went with it")
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Value == "old" || store.OAuthGet("web", digest(c[0].Value)) == nil {
		t.Fatalf("new session: %v", c)
	}
}

// Sign out also ends the issuer's session (RP-initiated logout) when the
// session holds an ID token and the issuer has an end_session_endpoint.
func TestSignOutEndsTheIssuersSession(t *testing.T) {
	p, _ := fixture(t)
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: "https://auth.test/realms/lab", ClientID: "carrel-mcp"}
	signOut := func(session D) *httptest.ResponseRecorder {
		p.Store.OAuthPut("web", digest("sid"), session, webSessionIdle)
		r := httptest.NewRequest("POST", "/signout", nil)
		r.Header.Set("Cookie", webCookie+"=sid")
		r.Header.Set("Origin", "https://carrel.test")
		w := httptest.NewRecorder()
		o.signOut(w, r)
		return w
	}
	continueTo := regexp.MustCompile(`<a class="btn default" href="([^"]+)">Continue</a>`)
	w := signOut(D{"access": "a", "id": "id-token", "created": time.Now().Unix()})
	m := continueTo.FindStringSubmatch(w.Body.String())
	if w.Code != 200 || m == nil || w.Header().Get("Location") != "" {
		t.Fatalf("sign out with an ID token: %d %s", w.Code, w.Body.String())
	}
	// A page, not a redirect: the browser holds a form POST's redirects to
	// form-action 'self'. It sends no Referer and is not stored.
	if w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(w.Body.String(), `<meta http-equiv="refresh" content="0;url=`+m[1]+`">`) {
		t.Fatalf("the signing-out page: %v %s", w.Header(), w.Body.String())
	}
	to, _ := url.Parse(html.UnescapeString(m[1]))
	q := to.Query()
	if to.Host != "auth.test" || to.Path != "/realms/lab/protocol/openid-connect/logout" ||
		q.Get("id_token_hint") != "id-token" || q.Get("client_id") != "carrel-mcp" || q.Get("post_logout_redirect_uri") != "https://carrel.test/" {
		t.Fatalf("sign out with an ID token goes to %s", to)
	}
	if p.Store.OAuthGet("web", digest("sid")) != nil {
		t.Fatal("the session outlived sign out")
	}
	// A session from before ID tokens were kept signs out of carrel only,
	// onto a page that says so: / would sign it straight back in.
	signedOut := func(w *httptest.ResponseRecorder) bool {
		return w.Code == 200 && w.Header().Get("Location") == "" && strings.Contains(w.Body.String(), `<h1 class="headline">Signed out</h1>`) &&
			strings.Contains(w.Body.String(), `href="/signin"`) && !continueTo.MatchString(w.Body.String())
	}
	if w := signOut(D{"access": "a", "created": time.Now().Unix()}); !signedOut(w) {
		t.Fatalf("sign out without an ID token: %d %s", w.Code, w.Body.String())
	}
	// An end_session_endpoint off the issuer's host, or none published, is
	// not followed.
	for _, doc := range []map[string]string{
		{"end_session_endpoint": "https://elsewhere.test/logout"},
		{"token_endpoint": "https://auth.test/realms/lab/protocol/openid-connect/token"},
	} {
		o.endpoints = &endpoints{issuer: o.Issuer, doc: doc, tried: time.Now()}
		if w := signOut(D{"access": "a", "id": "id-token", "created": time.Now().Unix()}); !signedOut(w) {
			t.Fatalf("sign out with %v: %d %s", doc, w.Code, w.Body.String())
		}
	}
	// Discovery that failed does not make up a Keycloak address either.
	o.endpoints = &endpoints{issuer: o.Issuer, tried: time.Now()}
	if w := signOut(D{"access": "a", "id": "id-token", "created": time.Now().Unix()}); !signedOut(w) {
		t.Fatalf("sign out without discovery: %d %s", w.Code, w.Body.String())
	}
}
