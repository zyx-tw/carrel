package carrel

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// providerSite is a site with no issuer, an admin alice with a password,
// and one confidential client.
func providerSite(t *testing.T) (app *App, client D) {
	t.Helper()
	app = accountsApp(t)
	r, err := InviteAccount(app.Platform.Store, app.Platform.Config, "alice", true)
	must(err)
	token := strings.SplitN(str(r["invite_url"]), "#", 2)[1]
	if code, out := postJSON(app, "/accounts/invite", D{"token": token, "password": "short"}, ""); code != 400 {
		t.Fatalf("short password: %d %v", code, out)
	}
	if code, out := postJSON(app, "/accounts/invite", D{"token": token, "password": "correct horse battery"}, ""); code != 200 {
		t.Fatalf("set password: %d %v", code, out)
	}
	alice := accountByName(app.Platform.Store, "alice")
	if !strings.HasPrefix(str(alice["password"]), "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash: %q", alice["password"])
	}
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	client = app.Call(t.Context(), "client_create", D{"name": "portal", "redirect_uris": []any{"https://rp.test/cb"}}, admin)
	if !boolean(client["ok"]) || str(client["client_secret"]) == "" {
		t.Fatalf("client_create: %v", client)
	}
	return app, client
}

// testBrowser is the browser cookie of the person in these tests.
const testBrowser = opBrowserCookie + "=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// opGet is a GET from the test browser, with cookie beside its own.
func opGet(app *App, path, cookie string) (int, url.URL, string) {
	return rawGet(app, path, strings.Trim(cookie+"; "+testBrowser, "; "))
}

// rawGet is a GET with exactly the cookies in cookie.
func rawGet(app *App, path, cookie string) (int, url.URL, string) {
	w := requestApp(app, "GET", path, "", map[string]string{"Host": "carrel.test", "Cookie": cookie})
	to, _ := url.Parse(w.Header().Get("Location"))
	return w.Code, *to, w.Body.String()
}

// follow follows redirects on this site and returns where the browser ends:
// another host, or a page here.
func follow(app *App, path, cookie string) url.URL {
	for range 5 {
		code, to, _ := opGet(app, path, cookie)
		if code/100 != 3 {
			return url.URL{Path: strings.SplitN(path, "?", 2)[0]}
		}
		if to.Host != "" && to.Host != "carrel.test" {
			return to
		}
		path = to.RequestURI()
	}
	return url.URL{}
}

func opForm(app *App, path string, v url.Values, headers map[string]string) (int, D) {
	h := map[string]string{"Host": "carrel.test", "Content-Type": "application/x-www-form-urlencoded"}
	for k, x := range headers {
		h[k] = x
	}
	w := requestApp(app, "POST", path, v.Encode(), h)
	var out D
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func authorizeQuery(clientID string, extra url.Values) string {
	q := url.Values{"client_id": {clientID}, "redirect_uri": {"https://rp.test/cb"}, "response_type": {"code"}, "scope": {"openid profile email offline_access"}, "state": {"st"}, "nonce": {"nc"}}
	for k, v := range extra {
		q[k] = v
	}
	return "/accounts/authorize?" + q.Encode()
}

// passwordSignIn follows an authorization request to the sign-in page, signs
// in with a password and returns the client's callback and the session.
func passwordSignIn(t *testing.T, app *App, path, password string) (code int, back url.URL, session string) {
	t.Helper()
	status, to, body := opGet(app, path, "")
	if status != 302 || to.Path != "/accounts/signin" || to.Query().Get("request") == "" {
		t.Fatalf("authorize: %d %s %s", status, to.String(), body)
	}
	w := requestApp(app, "POST", "/accounts/signin", string(encoded(D{"query": to.RawQuery, "username": "alice", "password": password})), map[string]string{"Content-Type": "application/json", "Origin": "https://carrel.test", "Host": "carrel.test", "Cookie": testBrowser})
	if w.Code != 200 {
		return w.Code, url.URL{}, ""
	}
	var done D
	must(json.Unmarshal(w.Body.Bytes(), &done))
	cb, _ := url.Parse(str(done["redirect"]))
	session = strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	if !strings.HasPrefix(session, "__Host-carrel_accounts=") || !strings.Contains(w.Header().Get("Set-Cookie"), "HttpOnly") {
		t.Fatalf("session cookie: %q", w.Header().Get("Set-Cookie"))
	}
	status, back, body = opGet(app, cb.RequestURI(), "")
	if status != 302 {
		t.Fatalf("callback: %d %s", status, body)
	}
	return 200, back, session
}

// A portal signs a person in with standard OpenID Connect: discovery, the
// password page, the code, tokens, userinfo, a refresh that rotates, and
// revocation of the account ending its tokens.
func TestCarrelAuthSignsAClientInWithOpenIDConnect(t *testing.T) {
	app, client := providerSite(t)
	id, secret := str(obj(client["client"])["client_id"]), str(client["client_secret"])
	basic := func(id, secret string) map[string]string {
		return map[string]string{"Authorization": "Basic " + b64std(url.QueryEscape(id)+":"+url.QueryEscape(secret))}
	}

	code, _, body := opGet(app, "/accounts/.well-known/openid-configuration", "")
	var disco D
	must(json.Unmarshal([]byte(body), &disco))
	if code != 200 || disco["issuer"] != "https://carrel.test/accounts" || disco["authorization_endpoint"] != "https://carrel.test/accounts/authorize" {
		t.Fatalf("discovery: %d %v", code, disco)
	}
	if code, _, body := opGet(app, "/.well-known/oauth-authorization-server/accounts", ""); code != 200 || !strings.Contains(body, `"issuer":"https://carrel.test/accounts"`) {
		t.Fatalf("RFC 8414 metadata: %d %s", code, body)
	}
	if code, _, body := opGet(app, "/accounts/keys", ""); code != 200 || !strings.Contains(body, `"RS256"`) {
		t.Fatalf("keys: %d %s", code, body)
	}

	if code, _, _ := passwordSignIn(t, app, authorizeQuery(id, nil), "wrong password here"); code != 400 {
		t.Fatalf("wrong password: %d", code)
	}
	_, back, session := passwordSignIn(t, app, authorizeQuery(id, nil), "correct horse battery")
	q := back.Query()
	if back.Host != "rp.test" || q.Get("state") != "st" || q.Get("iss") != "https://carrel.test/accounts" || q.Get("code") == "" {
		t.Fatalf("back: %s", back.String())
	}
	exchange := url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "redirect_uri": {"https://rp.test/cb"}}
	if code, out := opForm(app, "/accounts/oauth/token", exchange, basic(id, "not the secret")); code != 401 {
		t.Fatalf("wrong secret: %d %v", code, out)
	}
	// A failed exchange spends the code: the client starts again.
	_, back, session = passwordSignIn(t, app, authorizeQuery(id, nil), "correct horse battery")
	exchange.Set("code", back.Query().Get("code"))
	w := requestApp(app, "POST", "/accounts/oauth/token", exchange.Encode(), merge2(basic(id, secret), map[string]string{"Host": "carrel.test", "Content-Type": "application/x-www-form-urlencoded"}))
	var tokens D
	must(json.Unmarshal(w.Body.Bytes(), &tokens))
	code = w.Code
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("token response Cache-Control: %q", w.Header().Get("Cache-Control"))
	}
	if code != 200 || str(tokens["id_token"]) == "" || str(tokens["refresh_token"]) == "" {
		t.Fatalf("token: %d %v", code, tokens)
	}
	if code, out := opForm(app, "/accounts/oauth/token", exchange, basic(id, secret)); code == 200 {
		t.Fatalf("code used twice: %v", out)
	}
	claims := jwtClaims(t, str(tokens["id_token"]))
	if claims["iss"] != "https://carrel.test/accounts" || claims["aud"] == nil || claims["nonce"] != "nc" {
		t.Fatalf("id token: %v", claims)
	}

	userinfo := func(access string) (int, D) {
		w := requestApp(app, "GET", "/accounts/userinfo", "", map[string]string{"Host": "carrel.test", "Authorization": "Bearer " + access})
		var out D
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, info := userinfo(str(tokens["access_token"])); code != 200 || info["preferred_username"] != "alice" || info["sub"] != claims["sub"] {
		t.Fatalf("userinfo: %d %v", code, info)
	}

	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {str(tokens["refresh_token"])}}
	code, again := opForm(app, "/accounts/oauth/token", refresh, basic(id, secret))
	if code != 200 || again["refresh_token"] == tokens["refresh_token"] {
		t.Fatalf("refresh: %d %v", code, again)
	}
	if code, _ := opForm(app, "/accounts/oauth/token", refresh, basic(id, secret)); code == 200 {
		t.Fatal("an old refresh token still works")
	}
	if code, _ := userinfo(str(tokens["access_token"])); code == 200 {
		t.Fatal("the access token from before the refresh still works")
	}

	// A session signs the person in again without a page; prompt=none
	// without one says so; prompt=login and max_age=0 ask again.
	if to := follow(app, authorizeQuery(id, url.Values{"prompt": {"none"}}), session); to.Host != "rp.test" || to.Query().Get("code") == "" {
		t.Fatalf("prompt=none with a session: %s", to.String())
	}
	if to := follow(app, authorizeQuery(id, url.Values{"prompt": {"none"}}), ""); to.Host != "rp.test" || to.Query().Get("error") != "login_required" {
		t.Fatalf("prompt=none without a session: %s", to.String())
	}
	for _, extra := range []url.Values{{"prompt": {"login"}}, {"max_age": {"0"}}} {
		if to := follow(app, authorizeQuery(id, extra), session); to.Path != "/accounts/signin" {
			t.Fatalf("%v: %s", extra, to.String())
		}
	}

	// Revoking the account ends its tokens and its session.
	app.Platform.Store.Transaction(func(tx *Store) { newAccount(tx, "", "bob", accountActive, true) })
	bob := accountByName(app.Platform.Store, "bob")
	if r := app.Call(t.Context(), "account_revoke", D{"username": "alice"}, D{"sub": bob["sub"], "username": "bob", "admin": true, "projects": []string{}}); !boolean(r["ok"]) {
		t.Fatalf("revoke: %v", r)
	}
	if code, _ := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {str(again["refresh_token"])}}, basic(id, secret)); code == 200 {
		t.Fatal("a revoked account refreshes")
	}
	if code, _ := userinfo(str(again["access_token"])); code == 200 {
		t.Fatal("a revoked account reads userinfo")
	}
	if to := follow(app, authorizeQuery(id, url.Values{"prompt": {"none"}}), session); to.Query().Get("error") != "login_required" {
		t.Fatalf("a revoked account's session: %s", to.String())
	}
}

// A public client must use PKCE with S256, and the code needs its verifier.
func TestCarrelAuthPublicClientsUsePKCE(t *testing.T) {
	app, _ := providerSite(t)
	alice := accountByName(app.Platform.Store, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	r := app.Call(t.Context(), "client_create", D{"name": "cli", "auth_method": "none", "redirect_uris": []any{"http://127.0.0.1/cb", "https://rp.test/cb"}}, admin)
	if !boolean(r["ok"]) || r["client_secret"] != nil {
		t.Fatalf("public client: %v", r)
	}
	id := str(obj(r["client"])["client_id"])
	if code, to, _ := opGet(app, authorizeQuery(id, nil), ""); code != 302 || to.Query().Get("error") != "invalid_request" {
		t.Fatalf("no PKCE: %d %s", code, to.String())
	}
	if code, to, _ := opGet(app, authorizeQuery(id, url.Values{"code_challenge": {"abc"}, "code_challenge_method": {"plain"}}), ""); code != 302 || to.Query().Get("error") == "" {
		t.Fatalf("plain PKCE: %d %s", code, to.String())
	}
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	_, back, _ := passwordSignIn(t, app, authorizeQuery(id, url.Values{"code_challenge": {b64url.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}), "correct horse battery")
	exchange := url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {"https://rp.test/cb"}, "client_id": {id}}
	bad := url.Values{"code_verifier": {strings.Repeat("w", 50)}}
	for k, v := range exchange {
		bad[k] = v
	}
	if code, out := opForm(app, "/accounts/oauth/token", bad, nil); code == 200 {
		t.Fatalf("wrong verifier: %v", out)
	}
	_, back, _ = passwordSignIn(t, app, authorizeQuery(id, url.Values{"code_challenge": {b64url.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}), "correct horse battery")
	exchange.Set("code", back.Query().Get("code"))
	exchange.Set("code_verifier", verifier)
	if code, out := opForm(app, "/accounts/oauth/token", exchange, nil); code != 200 || str(out["access_token"]) == "" {
		t.Fatalf("token: %d %v", code, out)
	}
}

// Admins list and delete clients; a client's redirect addresses are https,
// or http on loopback; a member may not manage clients.
func TestAdminsManageCarrelAuthClients(t *testing.T) {
	app, client := providerSite(t)
	alice := accountByName(app.Platform.Store, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	call := func(tool string, args D) D { return app.Call(t.Context(), tool, args, admin) }
	for _, u := range []string{"http://rp.test/cb", "https://rp.test/cb#x", "javascript:alert(1)"} {
		if r := call("client_create", D{"name": "x", "redirect_uris": []any{u}}); boolean(r["ok"]) {
			t.Fatalf("%s: %v", u, r)
		}
	}
	list := call("client_list", D{})
	if cs := list["clients"].([]D); len(cs) != 1 || strings.Contains(string(encoded(list)), "secret_sha256") || list["issuer"] != "https://carrel.test/accounts" {
		t.Fatalf("list: %v", list)
	}
	if r := app.Call(t.Context(), "client_list", D{}, D{"sub": "x", "username": "x", "admin": false, "projects": []string{}}); boolean(r["ok"]) {
		t.Fatalf("a member lists clients: %v", r)
	}
	id := str(obj(client["client"])["client_id"])
	if r := call("client_delete", D{"client_id": id}); r["changed"] != true {
		t.Fatalf("delete: %v", r)
	}
	if code, _, body := opGet(app, authorizeQuery(id, nil), ""); code == 302 {
		t.Fatalf("a deleted client: %d %s", code, body)
	}
}

func b64std(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

func jwtClaims(t *testing.T, token string) D {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", token)
	}
	raw, err := b64url.DecodeString(parts[1])
	must(err)
	var out D
	must(json.Unmarshal(raw, &out))
	return out
}

// The password step is limited per address; a client's server, one address
// for all its people, is not limited at the token endpoint.
func TestCarrelAuthLimitsPasswordGuessesNotClients(t *testing.T) {
	app, client := providerSite(t)
	id := str(obj(client["client"])["client_id"])
	for i := range oauthRequestsPerMinute + 10 {
		code, out := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}}, map[string]string{"Authorization": "Basic " + b64std(id+":"+str(client["client_secret"]))})
		if code == 429 {
			t.Fatalf("token call %d was limited: %v", i, out)
		}
	}
	limited := false
	for range oauthRequestsPerMinute + 1 {
		code, _ := postJSON(app, "/accounts/signin", D{"query": "request=x", "username": "alice", "password": "wrong password here"}, "")
		limited = limited || code == 429
	}
	if !limited {
		t.Fatal("password guesses were not limited")
	}
}

// Without script the password form posts as a plain form to the page's own
// address, so the password never lands in a URL.
func TestCarrelAuthPasswordFormWorksWithoutScript(t *testing.T) {
	app, client := providerSite(t)
	id := str(obj(client["client"])["client_id"])
	_, to, _ := opGet(app, authorizeQuery(id, nil), "")
	_, _, page := opGet(app, to.RequestURI(), "")
	if !strings.Contains(page, `<form data-step="password" method="post">`) {
		t.Fatalf("form: %s", page)
	}
	post := func(password, origin string) (int, string, string) {
		w := requestApp(app, "POST", to.RequestURI(), url.Values{"username": {"alice"}, "password": {password}}.Encode(), map[string]string{"Host": "carrel.test", "Origin": origin, "Content-Type": "application/x-www-form-urlencoded", "Cookie": testBrowser})
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	if code, _, _ := post("correct horse battery", "https://evil.test"); code != 403 {
		t.Fatalf("another origin: %d", code)
	}
	if code, _, body := post("wrong password here", "https://carrel.test"); code != 400 || !strings.Contains(body, "The username or password is wrong.") {
		t.Fatalf("wrong password: %d %s", code, body)
	}
	code, loc, _ := post("correct horse battery", "https://carrel.test")
	if code != 303 || !strings.Contains(loc, "/accounts/authorize/callback") {
		t.Fatalf("sign in: %d %s", code, loc)
	}
	cb, _ := url.Parse(loc)
	if _, back, _ := opGet(app, cb.RequestURI(), ""); back.Host != "rp.test" || back.Query().Get("code") == "" {
		t.Fatalf("callback: %s", back.String())
	}
}

// Only the browser that started an authorization request signs in to it
// and takes its code, once (review of PR #1617).
func TestCarrelAuthTiesARequestToItsBrowser(t *testing.T) {
	app, client := providerSite(t)
	id := str(obj(client["client"])["client_id"])
	attacker := opBrowserCookie + "=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// A first visit without the cookie gets one.
	w := requestApp(app, "GET", authorizeQuery(id, nil), "", map[string]string{"Host": "carrel.test"})
	if c := w.Header().Get("Set-Cookie"); !strings.HasPrefix(c, opBrowserCookie+"=") || !strings.Contains(c, "HttpOnly") || !strings.Contains(c, "Secure") {
		t.Fatalf("browser cookie: %q", c)
	}
	// The attacker starts a request; the victim, signed in, opens its page.
	_, to, _ := rawGet(app, authorizeQuery(id, nil), attacker)
	request := to.Query().Get("request")
	_, _, session := passwordSignIn(t, app, authorizeQuery(id, nil), "correct horse battery")
	if code, _, body := opGet(app, to.RequestURI(), session); code != 400 || !strings.Contains(body, "not valid") {
		t.Fatalf("victim opens the attacker's request: %d %s", code, body)
	}
	// The victim signs in on the attacker's request: refused.
	r := requestApp(app, "POST", "/accounts/signin", string(encoded(D{"query": to.RawQuery, "username": "alice", "password": "correct horse battery"})), map[string]string{"Content-Type": "application/json", "Origin": "https://carrel.test", "Host": "carrel.test", "Cookie": testBrowser})
	if r.Code != 400 {
		t.Fatalf("sign in to another browser's request: %d %s", r.Code, r.Body)
	}
	if code, back, _ := rawGet(app, "/accounts/authorize/callback?id="+request, attacker); code == 302 && back.Query().Get("code") != "" {
		t.Fatalf("the attacker took a code: %s", back.String())
	}
	// The right browser takes one code, once.
	_, to, _ = opGet(app, authorizeQuery(id, nil), session)
	_, cb, _ := opGet(app, to.RequestURI(), session)
	if code, back, _ := rawGet(app, cb.RequestURI(), attacker); code == 302 && back.Query().Get("code") != "" {
		t.Fatalf("another browser at the callback: %s", back.String())
	}
	if w := requestApp(app, "POST", cb.RequestURI(), "", map[string]string{"Host": "carrel.test", "Cookie": attacker}); w.Code != 400 {
		t.Fatalf("a POST to the callback from another browser: %d %s", w.Code, w.Header().Get("Location"))
	}
	if _, back, _ := opGet(app, cb.RequestURI(), ""); back.Query().Get("code") == "" {
		t.Fatalf("callback: %s", back.String())
	}
	if _, back, _ := opGet(app, cb.RequestURI(), ""); back.Query().Get("code") != "" {
		t.Fatalf("a second code: %s", back.String())
	}
}

func merge2(a, b map[string]string) map[string]string {
	for k, v := range b {
		a[k] = v
	}
	return a
}

// An account with only a password comes back from a revoke with it (#1787).
func TestApproveLetsARevokedAccountInWithItsPassword(t *testing.T) {
	app, client := providerSite(t)
	s := app.Platform.Store
	path, password := authorizeQuery(str(obj(client["client"])["client_id"]), url.Values{}), "correct horse battery"
	// Another admin: nobody revokes their own account.
	admin := D{"sub": "acct-other", "username": "other", "admin": true, "projects": []string{}}
	call := func(tool string, args D) D { return app.Call(t.Context(), tool, args, admin) }
	if r := call("account_revoke", D{"username": "alice"}); obj(r["account"])["state"] != accountRevoked {
		t.Fatalf("revoke: %v", r)
	}
	if code, _, _ := passwordSignIn(t, app, path, password); code != 400 {
		t.Fatalf("a revoked account signs in: %d", code)
	}
	if r := call("account_approve", D{"username": "alice", "dry_run": true}); obj(r["account"])["state"] != accountActive || accountByName(s, "alice")["state"] != accountRevoked {
		t.Fatalf("dry run: %v", r)
	}
	if r := call("account_approve", D{"username": "alice"}); obj(r["account"])["state"] != accountActive || r["changed"] != true {
		t.Fatalf("approve: %v", r)
	}
	if code, back, _ := passwordSignIn(t, app, path, password); code != 200 || back.Query().Get("code") == "" {
		t.Fatalf("sign in after approve: %d %s", code, back.String())
	}
}
