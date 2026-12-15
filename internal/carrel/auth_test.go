package carrel

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestJWTSignatureIssuerAudienceAndMembership(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"keys": []D{{"kid": "test", "kty": "RSA", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB"}}})
	}))
	defer issuer.Close()
	v := NewVerifier(issuer.URL, testOIDC, nil)
	base := D{"iss": issuer.URL, "aud": "carrel-mcp", "azp": "carrel-mcp", "sub": "alice", "iat": time.Now().Unix(), "exp": time.Now().Unix() + 300, "preferred_username": "alice", "groups": []any{"/lab-member/master", "/winlab-projects/shared"}}
	sign := func(c D, k *rsa.PrivateKey) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims(c))
		token.Header["kid"] = "test"
		s, err := token.SignedString(k)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if who, err := v.Verify(context.Background(), sign(base, key)); err != nil || who["sub"] != "alice" || who["exp"] != base["exp"] {
		t.Fatalf("%v %v", who, err)
	}
	for _, change := range []D{{"aud": "wrong"}, {"azp": "wrong"}, {"iss": "https://evil.test"}, {"exp": 1}, {"iat": nil}, {"groups": []any{"/winlab-admin/child"}}, {"groups": []any{"/lab-member/alumni"}}, {"groups": "winlab-admin"}} {
		if _, err := v.Verify(context.Background(), sign(merge(base, change), key)); err == nil {
			t.Fatalf("accepted %v", change)
		}
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := v.Verify(context.Background(), sign(base, other)); err == nil {
		t.Fatal("accepted wrong signing key")
	}
	claims := merge(base, D{"groups": []any{"/winlab-admin"}})
	if who, err := v.Verify(context.Background(), sign(claims, key)); err != nil || !boolean(who["admin"]) {
		t.Fatal(who, err)
	}
}
func authRequest(o *OAuth, path string, data url.Values) *httptest.ResponseRecorder {
	method := "GET"
	var body string
	if data != nil {
		method = "POST"
		body = data.Encode()
	}
	r := httptest.NewRequest(method, "https://carrel.test"+path, strings.NewReader(body))
	if data != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	w := httptest.NewRecorder()
	o.ServeHTTP(w, r)
	return w
}
func TestOfflineRefreshRotationAndOutage(t *testing.T) {
	for _, mode := range []string{"new", "same", "omitted", "unavailable", "revoked", "nonoffline-zero"} {
		t.Run(mode, func(t *testing.T) {
			p, _ := fixture(t)
			s := p.Store
			client := D{"client_id": "desktop", "client_name": "Codex", "redirect_uris": []any{"http://localhost:1234/cb"}}
			s.OAuthPut("client", "desktop", client, clientTTL)
			s.OAuthPut("refresh", digest("old"), D{"client": "desktop", "offline": true}, 1800)
			issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "unavailable" {
					jsonResponse(w, 503, D{"error": "unavailable"})
					return
				}
				if mode == "revoked" {
					jsonResponse(w, 400, D{"error": "invalid_grant"})
					return
				}
				tokens := D{"access_token": "access", "refresh_token": "new", "refresh_expires_in": 0, "expires_in": 300, "scope": "openid profile offline_access"}
				if mode == "same" {
					tokens["refresh_token"] = "old"
				}
				if mode == "omitted" {
					delete(tokens, "refresh_token")
				}
				if mode == "nonoffline-zero" {
					tokens["scope"] = "openid profile"
				}
				jsonResponse(w, 200, tokens)
			}))
			defer issuer.Close()
			o := &OAuth{Store: s, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
			w := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"old"}})
			expected := 200
			if mode == "unavailable" || mode == "nonoffline-zero" {
				expected = 503
			}
			if mode == "revoked" {
				expected = 400
			}
			if w.Code != expected {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			// The issuer sent a refresh token: the old one went, a Carrel
			// grant stands for the new (#1664).
			oldExists := s.OAuthGet("refresh", digest("old")) != nil
			if oldExists != (mode == "unavailable" || mode == "nonoffline-zero") {
				t.Fatalf("old credential lifecycle: %v", oldExists)
			}
			if expected == 200 {
				rows := s.Rows("SELECT expires FROM oauth WHERE kind='client' AND id='desktop'")
				if num(rows[0]["expires"]) != 0 {
					t.Fatal("offline client has fixed expiry")
				}
				issued := str(decode(w.Body.String())["refresh_token"])
				if (mode == "new" || mode == "same") && (s.OAuthGet(grantKind, digest(issued)) == nil || issued == "new" || issued == "old") {
					t.Fatal("rotation missing", issued)
				}
				// A legacy token the issuer did not replace is wrapped too.
				if mode == "omitted" && (issued == "" || issued == "old" || s.OAuthGet(grantKind, digest(issued)) == nil) {
					t.Fatal("the legacy token was not wrapped", issued)
				}
			}
		})
	}
}
func TestRotatedRefreshTokenReplaysWithinGrace(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	s.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
	s.OAuthPut("client", "other", D{"client_id": "other"}, 0)
	s.OAuthPut("refresh", digest("old"), D{"client": "desktop", "offline": true}, 0)
	calls := 0
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		jsonResponse(w, 200, D{"access_token": "access", "refresh_token": "new", "refresh_expires_in": 0, "expires_in": 300, "scope": "openid offline_access"})
	}))
	defer issuer.Close()
	o := &OAuth{Store: s, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
	refresh := func(cid, token string) *httptest.ResponseRecorder {
		return authRequest(o, "/oauth/token", url.Values{"client_id": {cid}, "grant_type": {"refresh_token"}, "refresh_token": {token}})
	}
	first := refresh("desktop", "old")
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body)
	}
	w := refresh("desktop", "old")
	if w.Code != 200 || w.Body.String() != first.Body.String() || strings.Contains(w.Body.String(), `"refresh_token":"new"`) || calls != 1 {
		t.Fatal("racing refresh not replayed", w.Code, w.Body, calls)
	}
	if w := refresh("other", "old"); w.Code != 400 {
		t.Fatal("replay crossed clients", w.Code)
	}
	o.replay[digest("old")] = rotated{client: "desktop", tokens: D{"refresh_token": "new"}, expires: time.Now().Add(-time.Second)}
	if w := refresh("desktop", "old"); w.Code != 400 {
		t.Fatal("expired grace accepted", w.Code)
	}
	o.remember(digest("old"), "desktop", D{"refresh_token": "new"})
	if w := authRequest(o, "/oauth/revoke", url.Values{"client_id": {"desktop"}, "token": {"new"}}); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := refresh("desktop", "old"); w.Code != 400 {
		t.Fatal("revoked token still replayed", w.Code)
	}
}
func TestCodeExchangeIsBoundToClientRedirectAndPKCE(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	verifier := strings.Repeat("x", 50)
	client := D{"client_id": "desktop", "redirect_uris": []any{"http://localhost:1234/cb"}}
	s.OAuthPut("client", "desktop", client, clientTTL)
	s.OAuthPut("client", "other", merge(client, D{"client_id": "other"}), clientTTL)
	s.OAuthPut("code", digest("code"), D{"client": "desktop", "redirect": "http://localhost:1234/cb", "challenge": challenge(verifier)}, 120)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("code_verifier") != verifier {
			t.Error("wrong upstream verifier")
		}
		jsonResponse(w, 200, D{"access_token": "access", "refresh_token": "refresh", "refresh_expires_in": 0, "scope": "offline_access"})
	}))
	defer issuer.Close()
	o := &OAuth{Store: s, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
	base := url.Values{"client_id": {"desktop"}, "grant_type": {"authorization_code"}, "code": {"code"}, "code_verifier": {verifier}, "redirect_uri": {"http://localhost:1234/cb"}}
	for _, change := range [][2]string{{"client_id", "other"}, {"redirect_uri", "http://localhost:9999/other"}, {"code_verifier", strings.Repeat("z", 50)}} {
		values := url.Values{}
		for k, v := range base {
			values[k] = append([]string{}, v...)
		}
		values.Set(change[0], change[1])
		if w := authRequest(o, "/oauth/token", values); w.Code != 400 {
			t.Fatal(w.Code, w.Body)
		}
	}
	w := authRequest(o, "/oauth/token", base)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if s.OAuthGet("code", digest("code")) != nil {
		t.Fatal("authorization code replay possible")
	}
	if w := authRequest(o, "/oauth/token", base); w.Code != 400 {
		t.Fatal("consumed code accepted")
	}
	s.PurgeOAuth()
	if issued := str(decode(w.Body.String())["refresh_token"]); s.OAuthGet(grantKind, digest(issued)) == nil {
		t.Fatal("offline refresh missing")
	}
}
func TestOAuthRedirectAndConsentBoundaries(t *testing.T) {
	o := &OAuth{Hosted: []string{"https://chatgpt.com/connector_platform/oauth/callback"}}
	for _, s := range []string{"http://localhost:1234/cb", "http://127.0.0.1:3/cb", "http://[::1]:9/cb", o.Hosted[0]} {
		if !o.allowedRedirect(s) {
			t.Fatal("valid callback refused", s)
		}
	}
	for _, s := range []string{"https://evil.test/cb", "http://localhost/cb", "http://user@localhost:1234/cb", "http://localhost:1/cb#token", "http://localhost:99999/", "http://[::1%25zone]:8/"} {
		if o.allowedRedirect(s) {
			t.Fatal("unsafe callback accepted", s)
		}
	}
	w := httptest.NewRecorder()
	consentPage(w, nil, "WinLab", `<script>alert(1)</script>`, "http://[::1]:1234/cb", "nonce", true)
	if !strings.Contains(w.Body.String(), "<span>WinLab</span>") || !strings.Contains(w.Body.String(), "WinLab 帳號") {
		t.Fatal("the organization is missing from the consent page")
	}
	if strings.Contains(w.Body.String(), "<script>") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "http://[::1]:1234") {
		t.Fatal("unsafe consent page")
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "font-src 'self'") || strings.Contains(csp, "script-src") {
		t.Fatal("consent page CSP", csp)
	}
}

// The main site names no organization: the page shows Carrel alone.
func TestConsentPageWithoutOrganization(t *testing.T) {
	w := httptest.NewRecorder()
	consentPage(w, nil, "", "agent", "http://localhost:1234/cb", "nonce", true)
	if body := w.Body.String(); strings.Contains(body, "WinLab") || !strings.Contains(body, "<header><span>Carrel</span></header>") {
		t.Fatal("consent page without an organization", body)
	}
	empty := ""
	if (Config{}).OrganizationName() != "WinLab" || (Config{Organization: &empty}).OrganizationName() != "" {
		t.Fatal("OrganizationName")
	}
}
func TestOAuthIssuerOutageDoesNotInvalidateLogin(t *testing.T) {
	p, _ := fixture(t)
	p.Store.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
	p.Store.OAuthPut("refresh", digest("refresh"), D{"client": "desktop", "offline": true}, 0)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"access_token": "access", "refresh_token": "next", "refresh_expires_in": 0, "scope": "offline_access"})
	}))
	defer issuer.Close()
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{err: IssuerUnavailable{errors.New("offline")}}}
	w := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"refresh"}})
	if w.Code != 503 || p.Store.OAuthGet("refresh", digest("refresh")) == nil {
		t.Fatal("issuer outage discarded login", w.Code, w.Body)
	}
}

// A refused exchange leaves one line with the provider's status and error
// code, and nothing a provider's answer can smuggle in (#1493).
func TestOAuthRefusedExchangeIsLoggedWithoutItsBody(t *testing.T) {
	p, _ := fixture(t)
	p.Store.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
	answer := D{"error": "not_allowed", "error_description": "Offline tokens not allowed for alice", "refresh_token": "leaked-refresh"}
	status := 400
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, status, answer)
	}))
	defer issuer.Close()
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
	exchange := func() string {
		var logs bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		defer slog.SetDefault(old)
		p.Store.OAuthPut("refresh", digest("held-refresh"), D{"client": "desktop", "offline": true}, 0)
		w := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"held-refresh"}})
		if w.Code != 503 || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
			t.Fatal("refused exchange", w.Code, w.Body)
		}
		return logs.String()
	}
	line := exchange()
	if strings.Count(line, "token_exchange_refused") != 1 || !strings.Contains(line, "status=400") || !strings.Contains(line, "provider_error=not_allowed") || !strings.Contains(line, "grant=refresh_token") {
		t.Fatal("log line", line)
	}
	for _, secret := range []string{"alice", "Offline tokens", "leaked-refresh", "held-refresh"} {
		if strings.Contains(line, secret) {
			t.Fatal("log line holds", secret, line)
		}
	}
	// An error code that is no code is not copied, and tokens without an access token are a refusal too.
	answer = D{"error": "held-refresh leaked here"}
	if line = exchange(); !strings.Contains(line, `provider_error=""`) || strings.Contains(line, "leaked") {
		t.Fatal("unsafe error code", line)
	}
	status, answer = 200, D{"refresh_token": "leaked-refresh"}
	if line = exchange(); !strings.Contains(line, "status=200") || strings.Contains(line, "leaked") {
		t.Fatal("no access token", line)
	}
	// invalid_grant is the member's own answer, passed on as it is: no line.
	status, answer = 400, D{"error": "invalid_grant"}
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	p.Store.OAuthPut("refresh", digest("held-refresh"), D{"client": "desktop", "offline": true}, 0)
	if w := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"held-refresh"}}); w.Code != 400 || logs.Len() != 0 {
		t.Fatal("invalid_grant", w.Code, logs.String())
	}
}
func TestOAuthRefusedExchangeLogsNoPartOfABrokenReply(t *testing.T) {
	// A reply that is no HTTP: Go's error quotes its first line.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// After the request: bytes that arrive before one are no reply
			// to it, and net/http logs their first line itself.
			_, _ = conn.Read(make([]byte, 4096))
			_, _ = conn.Write([]byte("leaked-in-the-first-line\r\n\r\n"))
			_ = conn.Close()
		}
	}()
	p, _ := fixture(t)
	p.Store.OAuthPut("client", "desktop", D{"client_id": "desktop"}, 0)
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test", Issuer: "http://" + listener.Addr().String(), ClientID: "carrel-mcp", HTTP: http.DefaultClient, Verifier: testVerifier{who: person("alice", false)}}
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	p.Store.OAuthPut("refresh", digest("held-refresh"), D{"client": "desktop", "offline": true}, 0)
	if w := authRequest(o, "/oauth/token", url.Values{"client_id": {"desktop"}, "grant_type": {"refresh_token"}, "refresh_token": {"held-refresh"}}); w.Code != 503 {
		t.Fatal("broken reply", w.Code, w.Body)
	}
	if line := logs.String(); !strings.Contains(line, "token_exchange_refused") || !strings.Contains(line, "malformed reply") || strings.Contains(line, "leaked") {
		t.Fatal("log line", line)
	}
	if text := exchangeError(errors.New(strings.Repeat("x", 500))); len(text) != 200 {
		t.Fatal("a long error is not cut", len(text))
	}
	// The member went away: nothing was refused, so nothing is logged.
	logs.Reset()
	refusedExchange("refresh_token", nil, 0, fmt.Errorf("Post: %w", context.Canceled))
	if logs.Len() != 0 {
		t.Fatal("a cancelled request was logged", logs.String())
	}
}
func TestOAuthStatePersistenceAcrossDatabaseReopen(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	path := str(s.Rows("PRAGMA database_list")[0]["file"])
	s.OAuthPut("client", "client", D{"client_id": "client"}, 0)
	s.OAuthPut("refresh", digest("opaque-token"), D{"client": "client", "offline": true}, 0)
	must(s.DB.Close())
	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.DB.Close()
	reopened.PurgeOAuth()
	if reopened.OAuthGet("client", "client") == nil || reopened.OAuthGet("refresh", digest("opaque-token")) == nil {
		t.Fatal("login did not survive reopen")
	}
	var data D
	must(json.Unmarshal(encoded(reopened.OAuthGet("refresh", digest("opaque-token"))), &data))
	if data["client"] != "client" {
		t.Fatal(data)
	}
}

func TestOAuthLimitsEachClientAddressSeparately(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	from := func(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip} }
	for range oauthRequestsPerMinute {
		requestApp(app, "GET", "/oauth/authorize", "", from("203.0.113.7"))
	}
	if w := requestApp(app, "GET", "/oauth/authorize", "", from("203.0.113.7")); w.Code != 429 {
		t.Fatalf("the noisy address was not limited: %d", w.Code)
	}
	if w := requestApp(app, "GET", "/oauth/authorize", "", from("198.51.100.9")); w.Code == 429 {
		t.Fatal("another address was locked out")
	}
	// Only the gateway's header counts: a direct caller cannot pick its address.
	direct := httptest.NewRequest("GET", "https://carrel.test/oauth/authorize", nil)
	direct.RemoteAddr = "10.200.3.10:4000"
	direct.Header.Set("X-Forwarded-For", "198.51.100.9")
	if got := clientIP(direct, "10.200.0.2"); got != "10.200.3.10" {
		t.Fatalf("trusted a header from %s", got)
	}
	// A site behind another gateway names it in trusted_proxy.
	direct.RemoteAddr = "10.10.10.200:4000"
	if got := clientIP(direct, "10.10.10.200"); got != "198.51.100.9" {
		t.Fatalf("the configured proxy's header was not used: %s", got)
	}
}

func TestOAuthRegistrationsAreBoundedPerAddressAndExpireUnused(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	body := `{"redirect_uris": ["http://localhost:33418/callback"]}`
	headers := map[string]string{"Content-Type": "application/json", "X-Forwarded-For": "203.0.113.7"}
	var last *httptest.ResponseRecorder
	for range registrationsPerHour {
		if last = requestApp(app, "POST", "/oauth/register", body, headers); last.Code != 201 {
			t.Fatalf("registration refused: %d %s", last.Code, last.Body.String())
		}
	}
	if w := requestApp(app, "POST", "/oauth/register", body, headers); w.Code != 429 {
		t.Fatalf("registrations from one address are unbounded: %d", w.Code)
	}
	var client D
	must(json.Unmarshal(last.Body.Bytes(), &client))
	row := p.Store.Rows("SELECT expires FROM oauth WHERE kind='client' AND id=?", client["client_id"])[0]
	if left := num(row["expires"]) - float64(time.Now().Unix()); left > registrationTTL || left < registrationTTL-60 {
		t.Fatalf("an unused registration lives %v s", left)
	}
}

// The read-only endpoint advertises its own resource, so authorize and token
// must accept it as well as /mcp, and still refuse any other value.
func TestOAuthAcceptsReadOnlyResource(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	verifier := strings.Repeat("x", 50)
	s.OAuthPut("client", "desktop", D{"client_id": "desktop", "redirect_uris": []any{"http://localhost:1234/cb"}}, clientTTL)
	s.OAuthPut("code", digest("code"), D{"client": "desktop", "redirect": "http://localhost:1234/cb", "challenge": challenge(verifier)}, 120)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, D{"access_token": "access", "refresh_token": "refresh", "refresh_expires_in": 0, "scope": "offline_access"})
	}))
	defer issuer.Close()
	o := &OAuth{Store: s, Origin: "https://carrel.test", Issuer: issuer.URL, ClientID: "carrel-mcp", HTTP: issuer.Client(), Verifier: testVerifier{who: person("alice", false)}}
	w := authRequest(o, "/.well-known/oauth-protected-resource/mcp/read-only", nil)
	var meta D
	must(json.Unmarshal(w.Body.Bytes(), &meta))
	resource := str(meta["resource"])
	if resource != "https://carrel.test/mcp/read-only" {
		t.Fatal(resource)
	}
	authorize := func(res string) int {
		q := url.Values{"client_id": {"desktop"}, "redirect_uri": {"http://localhost:1234/cb"}, "response_type": {"code"}, "code_challenge_method": {"S256"}, "code_challenge": {challenge(verifier)}, "state": {"s"}, "resource": {res}}
		return authRequest(o, "/oauth/authorize?"+q.Encode(), nil).Code
	}
	if code := authorize(resource); code != 302 {
		t.Fatal("authorize refused the read-only resource", code)
	}
	if code := authorize("https://carrel.test/mcp/other"); code != 400 {
		t.Fatal("authorize accepted an unknown resource", code)
	}
	repeated := "/oauth/authorize?client_id=desktop&redirect_uri=http%3A%2F%2Flocalhost%3A1234%2Fcb&response_type=code&code_challenge_method=S256&code_challenge=" + challenge(verifier) + "&state=s&resource=" + url.QueryEscape(resource) + "&resource=" + url.QueryEscape(resource)
	if code := authRequest(o, repeated, nil).Code; code != 400 {
		t.Fatal("authorize accepted a repeated resource", code)
	}
	malformed := repeated[:strings.LastIndex(repeated, "&resource=")] + "&resource=%zz"
	if code := authRequest(o, malformed, nil).Code; code != 400 {
		t.Fatal("authorize accepted a malformed second resource", code)
	}
	base := url.Values{"client_id": {"desktop"}, "grant_type": {"authorization_code"}, "code": {"code"}, "code_verifier": {verifier}, "redirect_uri": {"http://localhost:1234/cb"}}
	if w := authRequest(o, "/oauth/token", withValue(base, "resource", "https://carrel.test/mcp/other")); w.Code != 400 {
		t.Fatal("token accepted an unknown resource", w.Code)
	}
	if w := authRequest(o, "/oauth/token", withValue(base, "resource", resource)); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
}

func withValue(values url.Values, key, value string) url.Values {
	out := url.Values{}
	for k, v := range values {
		out[k] = append([]string{}, v...)
	}
	out.Set(key, value)
	return out
}
