package carrel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// grantIssuer is an issuer that rotates refresh tokens: each refresh gets
// UPSTREAM-<n>. It records what Carrel sent it, by path.
type grantIssuer struct {
	n    int
	sent map[string][]url.Values
}

func (g *grantIssuer) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	g.sent[r.URL.Path] = append(g.sent[r.URL.Path], r.PostForm)
	if strings.HasSuffix(r.URL.Path, "/revoke") {
		jsonResponse(w, 200, D{})
		return
	}
	g.n++
	jsonResponse(w, 200, D{"access_token": "access", "refresh_token": "UPSTREAM-" + string(rune('A'+g.n)), "refresh_expires_in": 0, "scope": "openid offline_access"})
}

func grantFixture(t *testing.T) (*OAuth, *grantIssuer) {
	t.Helper()
	p, _ := fixture(t)
	p.Store.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
	p.Store.OAuthPut("client", "other", D{"client_id": "other"}, 0)
	g := &grantIssuer{sent: map[string][]url.Values{}}
	issuer := httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(issuer.Close)
	return &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}, g
}

func refreshOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "UPSTREAM") {
		t.Fatal("the issuer's refresh token reached the client", w.Body)
	}
	return str(decode(w.Body.String())["refresh_token"])
}

// #1664: a client gets a Carrel token for the issuer's, which the issuer
// does not know; Carrel sends the issuer's own when the client refreshes or
// revokes, and the oauth table holds neither in the clear.
func TestARefreshTokenIsCarrelsOwn(t *testing.T) {
	o, g := grantFixture(t)
	// A token from before #1664 is the issuer's own: accepted once.
	o.Store.OAuthPut("refresh", digest("UPSTREAM-legacy"), D{"client": "desktop", "offline": true}, 0)
	refresh := func(cid, token string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/token", url.Values{"client_id": {cid}, "grant_type": {"refresh_token"}, "refresh_token": {token}})
	}
	first := refreshOf(t, refresh("desktop", "UPSTREAM-legacy"))
	if first == "" || o.Store.OAuthGet("refresh", digest("UPSTREAM-legacy")) != nil {
		t.Fatal("the legacy token was not exchanged", first)
	}
	sentRefresh := func() string {
		for path, forms := range g.sent {
			if strings.HasSuffix(path, "/token") {
				return forms[len(forms)-1].Get("refresh_token")
			}
		}
		return ""
	}
	if sentRefresh() != "UPSTREAM-legacy" {
		t.Fatal("the issuer got", sentRefresh())
	}
	for _, r := range o.Store.Rows("SELECT data FROM oauth") {
		if strings.Contains(str(r["data"]), "UPSTREAM") {
			t.Fatal("an issuer token in the clear", r["data"])
		}
	}
	// The Carrel token works at Carrel, for its client alone.
	if w := refresh("other", first); w.Code != 400 {
		t.Fatal("another client used the grant", w.Code)
	}
	second := refreshOf(t, refresh("desktop", first))
	if sentRefresh() != "UPSTREAM-B" || second == first {
		t.Fatal("rotation", sentRefresh(), second)
	}
	// A racing refresh with the same token gets the same answer, with no
	// issuer token in it.
	if again := refreshOf(t, refresh("desktop", first)); again != second {
		t.Fatal("replay", again, second)
	}
	delete(o.replay, digest(first))
	if w := refresh("desktop", first); w.Code != 400 {
		t.Fatal("a rotated grant was accepted", w.Code)
	}
	// Revocation sends the issuer its own token and drops the grant.
	if w := authRequest(o, "/oauth/revoke", url.Values{"client_id": {"desktop"}, "token": {second}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	revoked := ""
	for path, forms := range g.sent {
		if strings.HasSuffix(path, "/revoke") {
			revoked = forms[0].Get("token")
		}
	}
	if revoked != "UPSTREAM-C" || o.Store.OAuthGet(grantKind, digest(second)) != nil {
		t.Fatal("revoke sent", revoked)
	}
	if w := refresh("desktop", second); w.Code != 400 {
		t.Fatal("a revoked grant was accepted", w.Code)
	}
}

// #1664: the issuer gets Carrel's own PKCE challenge, from the browser's
// cookie, so its code is no use without Carrel; the client gets a Carrel
// code, and no row ever holds the issuer's code beside its verifier.
func TestTheIssuerGetsCarrelsOwnChallenge(t *testing.T) {
	o, g := grantFixture(t)
	o.Store.OAuthPut("client", "desktop", D{"client_id": "desktop", "client_name": "Codex", "redirect_uris": []any{"http://localhost:1234/cb"}}, 0)
	verifier := strings.Repeat("v", 43)
	w := authRequest(o, "/oauth/authorize?"+url.Values{"client_id": {"desktop"}, "redirect_uri": {"http://localhost:1234/cb"}, "response_type": {"code"},
		"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"}, "state": {"s"}}.Encode(), nil)
	location, err := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || err != nil {
		t.Fatal(w.Code, w.Body)
	}
	cookie := w.Result().Cookies()[0]
	upstream := location.Query().Get("code_challenge")
	if upstream != challenge(upstreamVerifier(cookie.Value)) {
		t.Fatal("the issuer got another challenge", upstream)
	}
	browser := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		var body string
		if form != nil {
			body = form.Encode()
		}
		r := httptest.NewRequest(method, "https://carrel.test"+path, strings.NewReader(body))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", "https://carrel.test")
		}
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		o.ServeHTTP(w, r)
		return w
	}
	page := browser("GET", "/oauth/callback?"+url.Values{"state": {location.Query().Get("state")}, "code": {"ISSUER-CODE"}}.Encode(), nil)
	nonce := strings.SplitN(strings.SplitN(page.Body.String(), `name="consent" value="`, 2)[1], `"`, 2)[0]
	rows := func() string {
		text := ""
		for _, r := range o.Store.Rows("SELECT data FROM oauth") {
			text += str(r["data"])
		}
		return text
	}
	if strings.Contains(rows(), upstreamVerifier(cookie.Value)) {
		t.Fatal("the verifier is stored")
	}
	back := browser("POST", "/oauth/consent", url.Values{"consent": {nonce}, "allow": {"yes"}})
	to, err := url.Parse(back.Header().Get("Location"))
	code := to.Query().Get("code")
	if back.Code != 302 || err != nil || code == "" || code == "ISSUER-CODE" {
		t.Fatal("consent", back.Code, back.Header().Get("Location"))
	}
	if text := rows(); strings.Contains(text, "ISSUER-CODE") || strings.Contains(text, upstreamVerifier(cookie.Value)) {
		t.Fatal("the code row holds the issuer's code or verifier in the clear")
	}
	exchange := func(v string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"authorization_code"}, "code": {code},
			"code_verifier": {v}, "redirect_uri": {"http://localhost:1234/cb"}})
	}
	if w := exchange(strings.Repeat("z", 43)); w.Code != 400 {
		t.Fatal("the client's verifier is not checked", w.Code)
	}
	refreshOf(t, exchange(verifier))
	for path, forms := range g.sent {
		if strings.HasSuffix(path, "/token") {
			if f := forms[0]; f.Get("code") != "ISSUER-CODE" || f.Get("code_verifier") != upstreamVerifier(cookie.Value) {
				t.Fatal("the issuer got", f)
			}
		}
	}
}

// #1664: revoking a token that rotated within the grace window revokes its
// successor, which a refresh would otherwise still replay.
func TestRevokingARotatedTokenRevokesItsSuccessor(t *testing.T) {
	o, g := grantFixture(t)
	o.Store.OAuthPut("refresh", digest("UPSTREAM-legacy"), D{"client": "desktop", "offline": true}, 0)
	refresh := func(token string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {token}})
	}
	first := refreshOf(t, refresh("UPSTREAM-legacy"))
	second := refreshOf(t, refresh(first))
	// The client lost the answer and revokes what it holds.
	if w := authRequest(o, "/oauth/revoke", url.Values{"client_id": {"desktop"}, "token": {first}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	revoked := ""
	for path, forms := range g.sent {
		if strings.HasSuffix(path, "/revoke") {
			revoked = forms[0].Get("token")
		}
	}
	if revoked != "UPSTREAM-C" || o.Store.OAuthGet(grantKind, digest(second)) != nil {
		t.Fatal("the successor stays", revoked)
	}
	if refresh(first).Code != 400 || refresh(second).Code != 400 {
		t.Fatal("a revoked token still refreshes")
	}
}

// #1664: a sign-in the issuer lost, asked again, keeps Carrel's challenge,
// or the exchange would send a verifier the issuer never saw.
func TestARetriedSignInKeepsCarrelsChallenge(t *testing.T) {
	o, _ := grantFixture(t)
	o.Store.OAuthPut("client", "desktop", D{"client_id": "desktop", "redirect_uris": []any{"http://localhost:1234/cb"}}, 0)
	w := authRequest(o, "/oauth/authorize?"+url.Values{"client_id": {"desktop"}, "redirect_uri": {"http://localhost:1234/cb"}, "response_type": {"code"},
		"code_challenge": {challenge(strings.Repeat("v", 43))}, "code_challenge_method": {"S256"}, "state": {"s"}}.Encode(), nil)
	first, _ := url.Parse(w.Header().Get("Location"))
	cookie := w.Result().Cookies()[0]
	r := httptest.NewRequest("GET", "https://carrel.test/oauth/callback?"+url.Values{"state": {first.Query().Get("state")}, "error": {"temporarily_unavailable"}}.Encode(), nil)
	r.AddCookie(cookie)
	retry := httptest.NewRecorder()
	o.ServeHTTP(retry, r)
	again, err := url.Parse(retry.Header().Get("Location"))
	if retry.Code != 302 || err != nil || again.Query().Get("prompt") != "login" {
		t.Fatal("no retry", retry.Code, retry.Header().Get("Location"))
	}
	if again.Query().Get("code_challenge") != challenge(upstreamVerifier(cookie.Value)) {
		t.Fatal("the retry sent another challenge", again.Query().Get("code_challenge"))
	}
}

// #1664: after 2 rotations within the grace window, revoking the oldest
// token still reaches the live one.
func TestRevokingFollowsRotationsToTheLiveGrant(t *testing.T) {
	o, _ := grantFixture(t)
	o.Store.OAuthPut("refresh", digest("UPSTREAM-legacy"), D{"client": "desktop", "offline": true}, 0)
	refresh := func(token string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {token}})
	}
	a := refreshOf(t, refresh("UPSTREAM-legacy"))
	b := refreshOf(t, refresh(a))
	c := refreshOf(t, refresh(b))
	if w := authRequest(o, "/oauth/revoke", url.Values{"client_id": {"desktop"}, "token": {a}}); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if o.Store.OAuthGet(grantKind, digest(c)) != nil || refresh(c).Code != 400 || refresh(a).Code != 400 {
		t.Fatal("the live grant survived")
	}
}

// #1664: a legacy token the issuer does not replace keeps its deadline,
// or none, when it is wrapped.
func TestAWrappedLegacyTokenKeepsItsDeadline(t *testing.T) {
	for _, ttl := range []int{0, 120} {
		p, _ := fixture(t)
		p.Store.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
		p.Store.OAuthPut("refresh", digest("UPSTREAM-legacy"), D{"client": "desktop", "offline": true}, ttl)
		issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			jsonResponse(w, 200, D{"access_token": "access", "scope": "openid offline_access"})
		}))
		o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
		token := refreshOf(t, authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"UPSTREAM-legacy"}}))
		issuer.Close()
		rows := p.Store.Rows("SELECT expires FROM oauth WHERE kind=? AND id=?", grantKind, digest(token))
		exp := int(num(rows[0]["expires"]))
		if ttl == 0 && exp != 0 || ttl > 0 && (exp == 0 || exp > int(time.Now().Unix())+ttl) {
			t.Fatal("ttl", ttl, "became expiry", exp)
		}
	}
}
