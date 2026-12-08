package carrel

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// pkce is a verifier and its S256 challenge.
func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, b64url.EncodeToString(sum[:])
}

// mcpQuery is an MCP client's authorization request for Carrel's resource.
func mcpQuery(clientID, redirect, challenge string, extra url.Values) string {
	q := url.Values{"client_id": {clientID}, "redirect_uri": {redirect}, "response_type": {"code"}, "scope": {"openid profile offline_access"},
		"state": {"st"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {"https://carrel.test/mcp"}}
	for k, v := range extra {
		q[k] = v
	}
	return "/accounts/authorize?" + q.Encode()
}

func whoamiWith(app *App, token string) (int, string) {
	w := requestApp(app, "POST", "/v1/tools/whoami", "{}", map[string]string{"Host": "carrel.test", "Content-Type": "application/json", "Authorization": "Bearer " + token})
	return w.Code, w.Body.String()
}

// An MCP client registers itself, the person signs in on a page that names
// it, and its token works at Carrel's MCP endpoint. A portal's token does
// not. A second client needs the person's yes even with a session.
func TestCarrelAuthSignsAnMCPClientIn(t *testing.T) {
	app, portal := providerSite(t)
	_, _, body := opGet(app, "/.well-known/oauth-protected-resource/mcp", "")
	if !strings.Contains(body, `"authorization_servers":["https://carrel.test/accounts"]`) {
		t.Fatalf("protected resource: %s", body)
	}
	_, _, body = opGet(app, "/.well-known/oauth-authorization-server/accounts", "")
	if !strings.Contains(body, `"registration_endpoint":"https://carrel.test/accounts/register"`) || !strings.Contains(body, `"client_id_metadata_document_supported":true`) {
		t.Fatalf("metadata: %s", body)
	}
	register := func(redirect string) (int, D) {
		return postJSON(app, "/accounts/register", D{"client_name": "Claude Code", "redirect_uris": []any{redirect}}, "")
	}
	if code, out := register("https://evil.test/cb"); code != 400 {
		t.Fatalf("a public redirect: %d %v", code, out)
	}
	code, reg := register("http://127.0.0.1/callback")
	if code != 201 {
		t.Fatalf("register: %d %v", code, reg)
	}
	id := str(reg["client_id"])
	verifier, challenge := pkce()
	redirect := "http://127.0.0.1:43123/callback"
	if to := follow(app, mcpQuery(id, redirect, challenge, url.Values{"resource": {"https://other.test/mcp"}}), ""); to.Query().Get("error") != "invalid_request" {
		t.Fatalf("another resource: %s", to.String())
	}
	_, to, _ := opGet(app, mcpQuery(id, redirect, challenge, nil), "")
	_, _, page := opGet(app, to.RequestURI(), "")
	if !strings.Contains(page, "Sign in to Claude Code") || !strings.Contains(page, "this computer") {
		t.Fatalf("sign-in page: %s", page)
	}
	_, back, session := passwordSignIn(t, app, mcpQuery(id, redirect, challenge, nil), "correct horse battery")
	if back.Host != "127.0.0.1:43123" {
		t.Fatalf("back: %s", back.String())
	}
	code, tokens := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {redirect}, "client_id": {id}, "code_verifier": {verifier}, "resource": {"https://carrel.test/mcp"}}, nil)
	if code != 200 {
		t.Fatalf("token: %d %v", code, tokens)
	}
	if code, out := whoamiWith(app, str(tokens["access_token"])); code != 200 || !strings.Contains(out, `"alice"`) {
		t.Fatalf("whoami with the MCP token: %d %s", code, out)
	}
	if code, out := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {str(tokens["refresh_token"])}, "client_id": {id}}, nil); code != 200 {
		t.Fatalf("refresh: %d %v", code, out)
	} else if code, _ := whoamiWith(app, str(out["access_token"])); code != 200 {
		t.Fatalf("whoami with the refreshed token: %d", code)
	}
	// The portal's token names the portal only.
	pid, psecret := str(obj(portal["client"])["client_id"]), str(portal["client_secret"])
	_, pback, _ := passwordSignIn(t, app, authorizeQuery(pid, nil), "correct horse battery")
	_, ptokens := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {pback.Query().Get("code")}, "redirect_uri": {"https://rp.test/cb"}}, map[string]string{"Authorization": "Basic " + b64std(pid+":"+psecret)})
	if code, _ := whoamiWith(app, str(ptokens["access_token"])); code == 200 {
		t.Fatal("a portal token works at Carrel's MCP endpoint")
	}
	// The same client with the session: no page. Another client: a yes first.
	if to := follow(app, mcpQuery(id, redirect, challenge, nil), session); to.Host != "127.0.0.1:43123" || to.Query().Get("code") == "" {
		t.Fatalf("again with a session: %s", to.String())
	}
	_, other := register("http://localhost/cb")
	oid := str(other["client_id"])
	if to := follow(app, mcpQuery(oid, "http://localhost:9/cb", challenge, url.Values{"prompt": {"none"}}), session); to.Query().Get("error") != "consent_required" {
		t.Fatalf("prompt=none without a yes: %s", to.String())
	}
	_, to, _ = opGet(app, mcpQuery(oid, "http://localhost:9/cb", challenge, nil), session)
	if _, _, page := opGet(app, to.RequestURI(), session); !strings.Contains(page, `name="consent"`) || !strings.Contains(page, "acts as alice") {
		t.Fatalf("consent page: %s", page)
	}
	w := requestApp(app, "POST", to.RequestURI(), url.Values{"consent": {"1"}}.Encode(), map[string]string{"Host": "carrel.test", "Origin": "https://carrel.test", "Content-Type": "application/x-www-form-urlencoded", "Cookie": session + "; " + testBrowser})
	cb, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 303 {
		t.Fatalf("consent: %d %s", w.Code, w.Body)
	}
	if _, back, _ := opGet(app, cb.RequestURI(), ""); back.Host != "localhost:9" || back.Query().Get("code") == "" {
		t.Fatalf("after consent: %s", back.String())
	}
}

// A client_id that is an https URL is read from its metadata document, which
// must name itself and keep its redirects on its host or this computer.
func TestCarrelAuthReadsClientMetadataDocuments(t *testing.T) {
	app, _ := providerSite(t)
	docs := map[string]string{}
	fetched := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(docs[r.URL.Path]))
	}))
	t.Cleanup(srv.Close)
	saved := metadataClient
	metadataClient = srv.Client
	t.Cleanup(func() { metadataClient = saved })
	doc := func(path string, d D) string {
		id := srv.URL + path
		d["client_id"] = id
		docs[path] = string(encoded(d))
		return id
	}
	good := doc("/good", D{"client_name": "Claude Code", "redirect_uris": []any{"http://localhost/callback"}})
	wrongID := srv.URL + "/wrong-id"
	docs["/wrong-id"] = `{"client_id":"https://elsewhere.test/x","redirect_uris":["http://localhost/callback"]}`
	elsewhere := doc("/elsewhere", D{"redirect_uris": []any{"https://evil.test/cb"}})
	big := doc("/big", D{"client_name": strings.Repeat("x", 6000), "redirect_uris": []any{"http://localhost/callback"}})
	_, challenge := pkce()
	_, to, _ := opGet(app, mcpQuery(good, "http://localhost:5555/callback", challenge, nil), "")
	if _, _, page := opGet(app, to.RequestURI(), ""); !strings.Contains(page, "Sign in to Claude Code") {
		t.Fatalf("good document: %s %s", to.String(), page)
	}
	for _, id := range []string{wrongID, elsewhere, big, "https://carrel.test/", "http://127.0.0.1/x"} {
		redirect := "http://localhost:5555/callback"
		if id == elsewhere {
			redirect = "https://evil.test/cb"
		}
		if code, to, _ := opGet(app, mcpQuery(id, redirect, challenge, nil), ""); code == 302 && to.Path == "/accounts/signin" {
			t.Fatalf("%s: accepted", id)
		}
	}
	if fault := metadataURLFault("https://a.test/x/../y"); fault == "" {
		t.Fatal("dot segments")
	}
	var out D
	_ = json.Unmarshal([]byte(docs["/good"]), &out)

	// Only the authorize step fetches: the token endpoint reads the cache.
	before := fetched
	for i := range 5 {
		id := doc("/token"+strconv.Itoa(i), D{"redirect_uris": []any{"http://localhost/callback"}})
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}, "client_id": {id}}
		requestApp(app, "POST", "/accounts/oauth/token", form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	}
	if fetched != before {
		t.Fatalf("the token endpoint fetched %d documents", fetched-before)
	}
}
