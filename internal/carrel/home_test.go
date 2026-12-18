package carrel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The site answers / with a home page and any other path with a page, not
// Go's plain text (#1479 main site).
func TestTheHomePageAndNotFound(t *testing.T) {
	app, _ := noMachinesApp(t)
	host := map[string]string{"Host": "carrel.test"}
	w := requestApp(app, "GET", "/", "", host)
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, "claude mcp add --transport http --scope user carrel https://carrel.test/mcp") ||
		!strings.Contains(body, `href="/signin"`) || !strings.Contains(body, `<html lang="en">`) || !strings.Contains(body, "How it works") {
		t.Fatalf("home: %d %s", w.Code, body)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("home csp: %q", csp)
	}
	w = requestApp(app, "GET", "/nothing/here", "", host)
	if w.Code != 404 || !strings.Contains(w.Body.String(), `<h1 class="headline">Not found</h1>`) || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("not found: %d %s", w.Code, w.Body)
	}
	// /mcp and the OAuth routes keep their own handlers.
	if w = requestApp(app, "GET", "/healthz", "", host); w.Code != 200 {
		t.Fatalf("healthz: %d", w.Code)
	}
	w = requestApp(app, "GET", "/signin", "", host)
	to, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || to.Query().Get("code_challenge_method") != "S256" || to.Query().Get("state") == "" {
		t.Fatalf("signin: %d %s", w.Code, w.Header().Get("Location"))
	}
}

type membershipVerifier struct{}

func (membershipVerifier) Verify(_ context.Context, token string) (D, error) {
	switch token {
	case "token-alice":
		return D{"sub": "alice", "username": "alice<b>"}, nil
	case "token-bob":
		return nil, errNoMembership
	}
	return nil, errors.New("bad signature")
}

// Sign in on the home page gives a member a session, and tells anyone else
// why not. It shows no token.
func TestSignInOnTheHomePage(t *testing.T) {
	p, _ := fixture(t)
	login := "alice"
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"access_token": "token-" + login})
	}))
	defer keycloak.Close()
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	oauth := &OAuth{Store: p.Store, Origin: origin, Issuer: keycloak.URL, ClientID: "carrel-mcp", Verifier: membershipVerifier{}, HTTP: keycloak.Client()}
	mux := http.NewServeMux()
	mux.Handle("/oauth/", oauth)
	mux.HandleFunc("GET /signin", oauth.signIn)
	srv.Config.Handler = mux
	srv.Start()
	defer srv.Close()
	client := &http.Client{Jar: newJar(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	signInFrom := func(start string) (int, string) {
		r, err := client.Get(origin + start)
		must(err)
		to, _ := url.Parse(r.Header.Get("Location"))
		r, err = client.Get(origin + "/oauth/callback?" + url.Values{"state": {to.Query().Get("state")}, "code": {"c"}, "iss": {keycloak.URL}}.Encode())
		must(err)
		session := false
		for _, c := range r.Cookies() {
			session = session || (c.Name == webCookie && c.Value != "" && c.HttpOnly && c.Secure)
		}
		if r.StatusCode == 303 != session {
			t.Fatalf("session cookie %v with status %d", session, r.StatusCode)
		}
		if r.StatusCode == 303 {
			return r.StatusCode, r.Header.Get("Location")
		}
		return r.StatusCode, readAll(r)
	}
	signIn := func() (int, string) { return signInFrom("/signin") }
	// A member gets a session and the site's pages; the token stays on the server.
	if code, body := signIn(); code != 303 || body != "/" || strings.Contains(body, "token-alice") {
		t.Fatalf("member: %d %s", code, body)
	}
	// A sign-in started from a page comes back to it (#1934); a next that
	// a browser would read as another site comes back home.
	if code, to := signInFrom("/signin?next=" + url.QueryEscape("/m/web-1?tenant=lab")); code != 303 || to != "/m/web-1?tenant=lab" {
		t.Fatalf("back to the page: %d %s", code, to)
	}
	for _, next := range []string{"//evil.test/x", "/\\evil.test", "https://evil.test/", "evil", "/x\r\nSet-Cookie:a=b"} {
		if code, to := signInFrom("/signin?next=" + url.QueryEscape(next)); code != 303 || to != "/" {
			t.Fatalf("next %q: %d %s", next, code, to)
		}
	}
	login = "bob"
	if code, body := signIn(); code != 200 || !strings.Contains(body, "An admin has to approve your account") {
		t.Fatalf("not approved: %d %s", code, body)
	}
	login = "eve"
	if code, body := signIn(); code != 200 || !strings.Contains(body, "Sign-in failed") {
		t.Fatalf("bad token: %d %s", code, body)
	}
	// A state from /signin is spent once.
	r, err := client.Get(origin + "/signin")
	must(err)
	to, _ := url.Parse(r.Header.Get("Location"))
	callback := origin + "/oauth/callback?" + url.Values{"state": {to.Query().Get("state")}, "code": {"c"}, "iss": {keycloak.URL}}.Encode()
	must2(client.Get(callback))
	if r = must2(client.Get(callback)); r.StatusCode != 400 {
		t.Fatalf("state used twice: %d", r.StatusCode)
	}
}

// /signin writes a state each time, so it shares the OAuth rate limit.
func TestSignInIsRateLimited(t *testing.T) {
	app, _ := noMachinesApp(t)
	// The limit counts per clock minute: 61 requests that cross into the
	// next minute start a new count, so they start well inside one.
	if s := time.Now().Second(); s > 50 {
		time.Sleep(time.Duration(61-s) * time.Second)
	}
	last := 0
	for range 61 {
		last = requestApp(app, "GET", "/signin", "", map[string]string{"Host": "carrel.test"}).Code
	}
	if last != 429 {
		t.Fatalf("61st /signin: %d", last)
	}
}

// An error from the issuer, as after its restart drops the session, starts
// the sign-in once more with prompt=login; a second one shows a page with
// Try again, not JSON.
func TestAnIssuerErrorSignsInAgainOnce(t *testing.T) {
	p, _ := fixture(t)
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"access_token": "token-alice"})
	}))
	defer keycloak.Close()
	srv := httptest.NewUnstartedServer(nil)
	origin := "http://" + srv.Listener.Addr().String()
	oauth := &OAuth{Store: p.Store, Origin: origin, Issuer: keycloak.URL, ClientID: "carrel-mcp", Verifier: membershipVerifier{}, HTTP: keycloak.Client()}
	mux := http.NewServeMux()
	mux.Handle("/oauth/", oauth)
	mux.HandleFunc("GET /signin", oauth.signIn)
	srv.Config.Handler = mux
	srv.Start()
	defer srv.Close()
	client := &http.Client{Jar: newJar(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	refusedWith := func(location, code string) *http.Response {
		to, _ := url.Parse(location)
		return must2(client.Get(origin + "/oauth/callback?" + url.Values{"state": {to.Query().Get("state")}, "error": {code}, "iss": {keycloak.URL}}.Encode()))
	}
	// A session the issuer lost comes back as temporarily_unavailable.
	refused := func(location string) *http.Response { return refusedWith(location, "temporarily_unavailable") }
	r := must2(client.Get(origin + "/signin"))
	first, _ := url.Parse(r.Header.Get("Location"))
	if first.Query().Get("prompt") != "" {
		t.Fatalf("first sign-in asks prompt: %s", first)
	}
	r = refused(first.String())
	again, _ := url.Parse(r.Header.Get("Location"))
	if r.StatusCode != 302 || again.Query().Get("prompt") != "login" || again.Query().Get("state") == first.Query().Get("state") ||
		again.Query().Get("code_challenge") != first.Query().Get("code_challenge") {
		t.Fatalf("retry: %d %s", r.StatusCode, again)
	}
	r = refused(again.String())
	body := readAll(r)
	if !strings.Contains(body, "Sign-in failed") || !strings.Contains(body, `href="/signin">Try again</a>`) || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("second refusal: %d %s", r.StatusCode, body)
	}
	// A person who chose deny is not asked again.
	r = must2(client.Get(origin + "/signin"))
	r = refusedWith(r.Header.Get("Location"), "access_denied")
	if r.StatusCode != 200 || !strings.Contains(readAll(r), "Sign-in failed") {
		t.Fatalf("deny was retried: %d %s", r.StatusCode, r.Header.Get("Location"))
	}
	// A callback with no sign-in behind it is a page too.
	r = must2(client.Get(origin + "/oauth/callback?state=nope&error=access_denied"))
	if r.StatusCode != 400 || !strings.Contains(readAll(r), "Try again") {
		t.Fatalf("unknown state: %d", r.StatusCode)
	}
}

// An organization's site sends a visitor without a session to sign-in
// (#1579); its home, shown for a sign-in that failed, is centered with
// Install and Sign in.
func TestAnOrganizationSendsAVisitorToSignIn(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	if w := requestApp(app, "GET", "/", "", map[string]string{"Host": "carrel.test"}); w.Code != 303 || w.Header().Get("Location") != "/signin" {
		t.Fatalf("an organization's home without a session: %d %s", w.Code, w.Header().Get("Location"))
	}
	// The home itself still says what went wrong, centered, with Sign in.
	rec := httptest.NewRecorder()
	app.web.home(rec, "")
	body := rec.Body.String()
	for _, want := range []string{`<main id="app" class="spotlight">`, `<summary class="btn default">Install</summary>`, `href="/signin"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("home has no %s: %s", want, body)
		}
	}
	if strings.Contains(body, "How it works") {
		t.Fatal("an organization's home shows the product page")
	}
}

// Each install link carries the site's own /mcp, as its app reads it.
func TestTheInstallLinksCarryTheSitesAddress(t *testing.T) {
	const mcp = "https://carrel.example.org/mcp"
	links := map[string]string{}
	for _, l := range installLinks(mcp) {
		links[l.Label] = l.Href
	}
	claude, _ := url.Parse(links["Claude"])
	if claude.Host != "claude.ai" || claude.Query().Get("connectorUrl") != mcp || claude.Query().Get("connectorName") != "Carrel" || claude.Query().Get("modal") != "add-custom-connector" {
		t.Fatalf("claude: %s", links["Claude"])
	}
	vscode, _ := url.Parse(links["VS Code"])
	inner, _ := url.Parse(vscode.Query().Get("url"))
	var server struct{ Name, Type, URL string }
	if inner.Scheme != "vscode" || inner.Opaque != "mcp/install" {
		t.Fatalf("vscode: %s", links["VS Code"])
	}
	if raw, _ := url.QueryUnescape(inner.RawQuery); json.Unmarshal([]byte(raw), &server) != nil || server.Name != "carrel" || server.Type != "http" || server.URL != mcp {
		t.Fatalf("vscode server: %+v from %s", server, inner.RawQuery)
	}
	cursor, _ := url.Parse(links["Cursor"])
	config, _ := base64.StdEncoding.DecodeString(cursor.Query().Get("config"))
	if cursor.Scheme != "cursor" || cursor.Query().Get("name") != "carrel" || string(config) != `{"url":"`+mcp+`"}` {
		t.Fatalf("cursor: %s (%s)", links["Cursor"], config)
	}
	for _, p := range installPrompts(mcp) {
		if !strings.Contains(p.Text, mcp) || !strings.Contains(p.Text, "OAuth") {
			t.Fatalf("%s prompt: %s", p.Label, p.Text)
		}
	}
	if got := encodeURIComponent(`a b+c/d?e=f&g!'()*~`); got != "a%20b%2Bc%2Fd%3Fe%3Df%26g!'()*~" {
		t.Fatalf("encodeURIComponent: %s", got)
	}
}
