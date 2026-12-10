package carrel

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// #1663: /oauth reads a client whose client_id is an https URL from its
// metadata document, keeps only the redirects a registration may name, and
// fetches only at the authorize step.
func TestOAuthReadsClientMetadataDocuments(t *testing.T) {
	p, _ := fixture(t)
	docs, fetched := map[string]string{}, 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(docs[r.URL.Path]))
	}))
	t.Cleanup(srv.Close)
	saved := metadataClient
	metadataClient = srv.Client
	t.Cleanup(func() { metadataClient = saved })
	host := mustParse(srv.URL).Hostname()
	hosted := "https://" + host + "/hosted/cb"
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: "https://issuer.test/realms/x", ClientID: "carrel-mcp", Hosted: []string{hosted},
		Verifier: testVerifier{who: person("alice", false)}}
	doc := func(path string, redirects ...any) string {
		id := srv.URL + path
		docs[path] = string(encoded(D{"client_id": id, "client_name": "Agent", "redirect_uris": redirects}))
		return id
	}
	authorize := func(id, redirect string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/authorize?"+url.Values{"client_id": {id}, "redirect_uri": {redirect}, "response_type": {"code"},
			"code_challenge": {challenge(strings.Repeat("v", 43))}, "code_challenge_method": {"S256"}, "state": {"s"}}.Encode(), nil)
	}
	if w := authRequest(o, "/.well-known/oauth-authorization-server", nil); !strings.Contains(w.Body.String(), `"client_id_metadata_document_supported":true`) {
		t.Fatal("metadata", w.Body)
	}
	loopback := doc("/loopback", "http://127.0.0.1:5555/cb")
	w := authorize(loopback, "http://127.0.0.1:5555/cb")
	to, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || to.Host != "issuer.test" {
		t.Fatal("loopback document", w.Code, w.Body)
	}
	if txn := o.Store.OAuthGet("state", to.Query().Get("state")); txn["name"] != "Agent ("+host+")" {
		t.Fatal("the consent page does not name the host", txn["name"])
	}
	// Any other https address on the document's host is not one a
	// registration may name: refused, as a registration would be.
	own := doc("/own", "https://"+host+"/elsewhere/cb")
	if w := authorize(own, "https://"+host+"/elsewhere/cb"); w.Code != 400 {
		t.Fatal("an address no hosted client has was accepted", w.Code)
	}
	if w := authorize(doc("/hosted", hosted), hosted); w.Code != 302 {
		t.Fatal("a hosted client's exact address was refused", w.Code, w.Body)
	}
	// A loopback redirect may take another port, not another path.
	if w := authorize(loopback, "http://127.0.0.1:6666/cb"); w.Code != 302 {
		t.Fatal("another port", w.Code)
	}
	if w := authorize(loopback, "http://127.0.0.1:5555/other"); w.Code != 400 {
		t.Fatal("an unlisted redirect", w.Code)
	}
	// The token endpoint reads the cache and fetches nothing.
	before := fetched
	fresh := doc("/fresh", "http://127.0.0.1:5555/cb")
	if w := authRequest(o, "/oauth/token", url.Values{"client_id": {fresh}, "grant_type": {"refresh_token"}, "refresh_token": {"x"}}); w.Code != 400 || fetched != before {
		t.Fatal("the token endpoint fetched", w.Code, fetched-before)
	}
	if o.Store.OAuthGet("client", loopback) != nil {
		t.Fatal("a document's client became a registration")
	}
	// Claude Code's own document lists loopback redirects with no port; a
	// native client takes whichever port is free (RFC 8252 section 7.3).
	claude := doc("/claude-code", "http://localhost/callback", "http://127.0.0.1/callback")
	if w := authorize(claude, "http://localhost:54321/callback"); w.Code != 302 {
		t.Fatal("Claude Code's document was refused", w.Code, w.Body)
	}
	for _, bad := range []string{"http://localhost:54321/other", "http://127.0.0.1:54321/callback?x=1", "http://localhost/callback/../x", "https://localhost:54321/callback"} {
		if w := authorize(claude, bad); w.Code != 400 {
			t.Fatal("accepted", bad, w.Code)
		}
	}
	// A client that signs its requests is not a public one.
	docs["/signed"] = string(encoded(D{"client_id": srv.URL + "/signed", "redirect_uris": []any{"http://127.0.0.1:5555/cb"},
		"token_endpoint_auth_methods_supported": []any{"private_key_jwt"}}))
	if w := authorize(srv.URL+"/signed", "http://127.0.0.1:5555/cb"); w.Code != 400 {
		t.Fatal("a private_key_jwt client was taken as public", w.Code)
	}
	// A stale document still serves the token endpoint, for codes and
	// grants already issued; authorize loads it again and sees its new
	// callbacks.
	row := o.Store.OAuthGet(oauthMetaKind, digest(loopback))
	o.Store.OAuthPut(oauthMetaKind, digest(loopback), merge(row, D{"fetched_at": 0}), 600)
	if o.oauthClient(t.Context(), loopback, false) == nil {
		t.Fatal("a stale document left the token endpoint")
	}
	docs["/loopback"] = string(encoded(D{"client_id": loopback, "client_name": "Agent", "redirect_uris": []any{"http://127.0.0.1:7777/cb2"}}))
	if w := authorize(loopback, "http://127.0.0.1:5555/cb"); w.Code != 400 {
		t.Fatal("an old callback outlived its document", w.Code)
	}
	if w := authorize(loopback, "http://127.0.0.1:7777/cb2"); w.Code != 302 {
		t.Fatal("the new callback was refused", w.Code)
	}
	// A client kept for an offline grant stays with no end.
	keepMetadataClient(o.Store, o.Store.OAuthGet(oauthMetaKind, digest(loopback)), true)
	if rows := o.Store.Rows("SELECT expires FROM oauth WHERE kind=? AND id=?", oauthMetaKind, digest(loopback)); num(rows[0]["expires"]) != 0 {
		t.Fatal("an offline grant's client expires")
	}
}
