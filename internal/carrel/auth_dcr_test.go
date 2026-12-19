package carrel

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// geminiRedirects are what the Gemini app registers in one request (#1661).
var geminiRedirects = []string{
	"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-0a1b2c",
	"https://oauth-redirect.googleusercontent.com/a/user_bound_custom-mcp-0a1b2c",
	"https://oauth-redirect-sandbox.googleusercontent.com/r/user_bound_custom-mcp-0a1b2c",
	"https://oauth-redirect-sandbox.googleusercontent.com/a/user_bound_custom-mcp-0a1b2c",
	"https://oauth-redirect-test.googleusercontent.com/r/user_bound_custom-mcp-0a1b2c",
	"https://oauth-redirect-test.googleusercontent.com/a/user_bound_custom-mcp-0a1b2c",
}

func register(t *testing.T, o *OAuth, body D) (int, D) {
	t.Helper()
	r := httptest.NewRequest("POST", "https://carrel.test/oauth/register", strings.NewReader(string(encoded(body))))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	o.ServeHTTP(w, r)
	var out D
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestGeminiRegistersItsPerPersonRedirects(t *testing.T) {
	p, _ := fixture(t)
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test"}
	for _, method := range []string{"", "none", "client_secret_basic", "client_secret_post"} {
		body := D{"redirect_uris": geminiRedirects, "client_name": "Gemini"}
		if method != "" {
			body["token_endpoint_auth_method"] = method
		}
		code, out := register(t, o, body)
		if code != 201 {
			t.Fatal(method, code, out)
		}
		secret := str(out["client_secret"])
		if (method == "client_secret_basic" || method == "client_secret_post") != (secret != "") {
			t.Fatal("secret for", method, out)
		}
		row := p.Store.OAuthGet("client", str(out["client_id"]))
		if secret != "" && (row["secret"] == secret || row["secret"] != digest(secret)) {
			t.Fatal("the secret is kept in clear", row)
		}
	}
}

func TestRegistrationRefusesWhatTheConsentPageCannotName(t *testing.T) {
	p, _ := fixture(t)
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test"}
	eleven := append(append([]string{}, geminiRedirects...), geminiRedirects[:5]...)
	for _, uris := range [][]string{
		eleven,
		{"https://evil.test/cb"},
		{"https://oauth-redirect.googleusercontent.com/r/other-id"},
		{"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1?x=1"},
		{"https://oauth-redirect.googleusercontent.com:443/r/user_bound_custom-mcp-1"},
		{"https://oauth-redirect-prod.googleusercontent.com/r/user_bound_custom-mcp-1"},
		{"https://evil.test/oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1"},
		{"http://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-1"},
		{"http://evil.test/cb"},
		{"https://user@evil.test/cb"},
		{"https://evil.test/cb#frag"},
		{"https://under_score.test/cb"},
		{"https://203.0.113.9/cb"},
		{"https://localhost/cb"},
		{"https://carrel.test/oauth/callback"},
		{"myapp://cb"},
		{"javascript:alert(1)"},
		{"https://evil.test:99999/cb"},
		{"https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-" + strings.Repeat("a", 520)},
	} {
		if code, out := register(t, o, D{"redirect_uris": uris}); code != 400 {
			t.Fatal("registered", uris, out)
		}
	}
	// Loopback keeps its old rule: no length cap.
	if code, _ := register(t, o, D{"redirect_uris": []string{"http://localhost:1234/cb?s=" + strings.Repeat("a", 600)}}); code != 201 {
		t.Fatal("a long loopback redirect refused")
	}
	if code, _ := register(t, o, D{"redirect_uris": geminiRedirects[:1], "token_endpoint_auth_method": "private_key_jwt"}); code != 400 {
		t.Fatal("an unsupported auth method registered")
	}
}

// A confidential client proves itself the way it registered, at the token
// and revocation endpoints; a public one sends no secret.
func TestConfidentialClientsSendTheirSecret(t *testing.T) {
	p, _ := fixture(t)
	o := &OAuth{Store: p.Store, Origin: "https://carrel.test"}
	cid := map[string]string{}
	secret := map[string]string{}
	for _, m := range []string{"none", "client_secret_basic", "client_secret_post"} {
		_, out := register(t, o, D{"redirect_uris": geminiRedirects, "token_endpoint_auth_method": m})
		cid[m], secret[m] = str(out["client_id"]), str(out["client_secret"])
	}
	revoke := func(form url.Values, user, pass string) int {
		r := httptest.NewRequest("POST", "https://carrel.test/oauth/revoke", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if user != "" {
			r.SetBasicAuth(url.QueryEscape(user), url.QueryEscape(pass))
		}
		w := httptest.NewRecorder()
		o.ServeHTTP(w, r)
		return w.Code
	}
	tok := url.Values{"token": {"nothing"}}
	with := func(kv ...string) url.Values {
		v := url.Values{"token": {"nothing"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	for _, c := range []struct {
		form       url.Values
		user, pass string
		want       int
	}{
		{with("client_id", cid["none"]), "", "", 200},
		{with("client_id", cid["none"], "client_secret", "x"), "", "", 400},
		{tok, cid["client_secret_basic"], secret["client_secret_basic"], 200},
		{tok, cid["client_secret_basic"], "wrong", 401},
		{with("client_id", cid["client_secret_basic"], "client_secret", secret["client_secret_basic"]), "", "", 400},
		{with("client_id", cid["client_secret_basic"]), "", "", 400},
		{with("client_id", cid["client_secret_post"], "client_secret", secret["client_secret_post"]), "", "", 200},
		{with("client_id", cid["client_secret_post"], "client_secret", "wrong"), "", "", 400},
		{tok, cid["client_secret_post"], secret["client_secret_post"], 401},
		{with("client_id", cid["client_secret_basic"]), cid["client_secret_post"], secret["client_secret_post"], 401},
		{tok, cid["none"], "", 401},
	} {
		if got := revoke(c.form, c.user, c.pass); got != c.want {
			t.Fatal(c.form, c.user, got, "want", c.want)
		}
	}
}

func TestConsentPageNamesWhereTheSignInGoes(t *testing.T) {
	w := httptest.NewRecorder()
	consentPage(w, nil, "WinLab", "Gemini", geminiRedirects[0], "nonce", false)
	body := w.Body.String()
	if !strings.Contains(body, "<strong>oauth-redirect.googleusercontent.com</strong>") || !strings.Contains(body, "別人傳來的連結請按取消") {
		t.Fatal("an unknown destination without its host or the warning", body)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "https://oauth-redirect.googleusercontent.com") {
		t.Fatal(csp)
	}
	w = httptest.NewRecorder()
	consentPage(w, nil, "WinLab", "Codex", "http://localhost:1234/cb", "nonce", true)
	if body := w.Body.String(); strings.Contains(body, "別人傳來") || !strings.Contains(body, "這台電腦上的程式") {
		t.Fatal("a known destination", body)
	}
	o := &OAuth{Origin: "https://carrel.test", Hosted: []string{"https://chatgpt.com/connector_platform/oauth/callback"}}
	if !o.allowedRedirect(o.Hosted[0]) || o.allowedRedirect(geminiRedirects[0]) {
		t.Fatal("allowedRedirect")
	}
}
