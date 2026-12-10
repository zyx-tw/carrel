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
	// A redirect the document does not list is refused.
	if w := authorize(loopback, "http://127.0.0.1:6666/cb"); w.Code != 400 {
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
}
