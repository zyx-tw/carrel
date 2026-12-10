package carrel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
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

// #1664: the issuer gets Carrel's own PKCE challenge, so the code it sends
// back is no use without Carrel; the client's challenge is checked here.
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
	upstream := location.Query().Get("code_challenge")
	if upstream == "" || upstream == challenge(verifier) {
		t.Fatal("the issuer got the client's challenge")
	}
	txn := o.Store.OAuthGet("state", location.Query().Get("state"))
	if challenge(str(txn["verifier"])) != upstream || txn["challenge"] != challenge(verifier) {
		t.Fatal("state", txn)
	}
	// After consent the client redeems the code with its own verifier;
	// the issuer gets Carrel's.
	o.Store.OAuthPut("code", digest("code"), txn, 120)
	r := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"authorization_code"}, "code": {"code"},
		"code_verifier": {verifier}, "redirect_uri": {"http://localhost:1234/cb"}})
	refreshOf(t, r)
	for path, forms := range g.sent {
		if strings.HasSuffix(path, "/token") && forms[0].Get("code_verifier") != str(txn["verifier"]) {
			t.Fatal("the issuer got verifier", forms[0].Get("code_verifier"))
		}
	}
}
