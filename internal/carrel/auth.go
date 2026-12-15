package carrel

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var scopes = []string{"openid", "profile", "email", "offline_access"}

const clientTTL = 86400 * 90

// A registration lives a day until its first token exchange extends it to
// clientTTL, so registrations nobody uses cannot fill maxClients.
const registrationTTL = 86400
const maxClients = 10000

// refreshGrace keeps a rotated refresh token usable for a short window. Several
// client processes can share one stored credential; the one that loses a race
// still holds the previous token and would otherwise be signed out.
// The issued response is held in process memory only (never in the database)
// and is dropped on expiry, revoke or restart.
const refreshGrace = 60 * time.Second

type rotated struct {
	client  string
	tokens  D
	expires time.Time
}

type IdentityVerifier interface {
	Verify(context.Context, string) (D, error)
}
type IssuerUnavailable struct{ error }
type Verifier struct {
	Issuer, Audience string
	JWKS             string
	HTTP             *http.Client
	// OIDC and endpoints are set for member tokens (NewVerifier) only.
	OIDC      OIDCConfig
	endpoints *endpoints
	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	loaded    time.Time
}

func NewVerifier(issuer string, oidc OIDCConfig, ep *endpoints) *Verifier {
	oidc = oidc.WithDefaults()
	return &Verifier{Issuer: issuer, Audience: oidc.Audience, OIDC: oidc, endpoints: ep, HTTP: &http.Client{Timeout: 8 * time.Second, CheckRedirect: noRedirect}}
}
func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if key := v.keys[kid]; key != nil && time.Since(v.loaded) < 300*time.Second {
		return key, nil
	}
	if v.keys[kid] == nil && time.Since(v.loaded) < 5*time.Second {
		return nil, errors.New("unknown signing key")
	}
	jwksURL := v.JWKS
	if jwksURL == "" {
		jwksURL = v.endpoints.url(v.Issuer, "jwks_uri")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", jwksURL, nil)
	if err != nil {
		return nil, err
	}
	r, err := v.HTTP.Do(req)
	if err != nil {
		return nil, IssuerUnavailable{err}
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, IssuerUnavailable{fmt.Errorf("issuer returned %d", r.StatusCode)}
	}
	var jwks struct {
		Keys []struct{ Kid, Kty, N, E, Alg, Use string }
	}
	if err = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&jwks); err != nil {
		return nil, IssuerUnavailable{err}
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || (k.Alg != "" && k.Alg != "RS256") || (k.Use != "" && k.Use != "sig") {
			continue
		}
		n, en := base64.RawURLEncoding.DecodeString(k.N)
		ex, ee := base64.RawURLEncoding.DecodeString(k.E)
		if en != nil || ee != nil || len(ex) > 4 {
			continue
		}
		exponent := 0
		for _, b := range ex {
			exponent = exponent*256 + int(b)
		}
		if exponent < 3 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exponent}
	}
	v.keys = keys
	v.loaded = time.Now()
	if keys[kid] == nil {
		return nil, errors.New("unknown signing key")
	}
	return keys[kid], nil
}

// Verify checks the token signature, issuer, audience and identity claims. The requested resource (/mcp or
// /mcp/read-only) is deliberately not checked: the upstream issuer mints the tokens and sets no resource claim, so
// /mcp/read-only is a tool filter, not a credential boundary.
func (v *Verifier) Verify(ctx context.Context, token string) (D, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) { return v.key(ctx, str(t.Header["kid"])) }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(v.Audience), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithLeeway(10*time.Second))
	if err != nil {
		return nil, err
	}
	// azp names the client; a provider that follows RFC 9068 without azp
	// names it in client_id instead.
	client, ok := claims["azp"]
	if !ok {
		client = claims["client_id"]
	}
	if claims["iat"] == nil || claims["sub"] == nil || client != v.OIDC.ClientID {
		return nil, errors.New("missing identity or wrong authorized party")
	}
	if iss, err := claims.GetIssuer(); err != nil || !sameIssuer(iss, v.Issuer) {
		return nil, errors.New("wrong issuer")
	}
	who, err := v.OIDC.identity(D(claims))
	if err != nil {
		return nil, err
	}
	// exp lets a long-lived request (the event stream) end when the token
	// does, so a member removed upstream loses access with their next token.
	if exp, err := claims.GetExpirationTime(); err == nil && exp != nil {
		who["exp"] = exp.Unix()
	}
	return who, nil
}

type OAuth struct {
	Store                    *Store
	Origin, Issuer, ClientID string
	Hosted                   []string
	Verifier                 IdentityVerifier
	// endpoints finds the provider's authorize, token and revoke URLs;
	// nil uses Keycloak's paths under Issuer.
	endpoints *endpoints
	// Console finishes browser console logins (console.go).
	Console func(http.ResponseWriter, *http.Request, D, string)
	HTTP    *http.Client
	// ClientSecretFile, when set, makes Carrel a confidential client: the
	// secret is sent with every token and revocation request.
	ClientSecretFile string
	// Organization names whose accounts sign in, on the consent page.
	Organization string
	// Theme is the look of the site's pages, nil for the default.
	Theme *theme
	// Product is the main site (no_machines): its home is the product page.
	Product bool
	// Orgs is the organizations section of the product home, or nil.
	Orgs func() string
	// local is Carrel as its own issuer, on a site with no issuer.
	local    *localIssuer
	locks    [64]sync.Mutex
	replayMu sync.Mutex
	// fetchMu guards the minute's metadata document fetches (oauth_cimd.go).
	fetchMu                        sync.Mutex
	fetchMinute, fetchesThisMinute int64
	replay                         map[string]rotated
}

// replayed returns the response already issued for a refresh token rotated
// within refreshGrace. Callers hold the client lock, so a racing request waits
// for the rotation to finish before it looks here.
func (o *OAuth) replayed(key, cid string) D {
	o.replayMu.Lock()
	defer o.replayMu.Unlock()
	now := time.Now()
	for k, v := range o.replay {
		if now.After(v.expires) {
			delete(o.replay, k)
		}
	}
	if v, ok := o.replay[key]; ok && v.client == cid {
		return v.tokens
	}
	return nil
}
func (o *OAuth) remember(key, cid string, tokens D) {
	o.replayMu.Lock()
	defer o.replayMu.Unlock()
	if o.replay == nil {
		o.replay = map[string]rotated{}
	}
	o.replay[key] = rotated{client: cid, tokens: tokens, expires: time.Now().Add(refreshGrace)}
}
func (o *OAuth) forget(refresh string) {
	o.replayMu.Lock()
	defer o.replayMu.Unlock()
	delete(o.replay, digest(refresh))
	for k, v := range o.replay {
		if v.tokens["refresh_token"] == refresh {
			delete(o.replay, k)
		}
	}
}

// geminiRelay is the Gemini app's redirect: Google's relay with a per-person
// id, so no hosted list can name it (#1661,
// developers.google.com/connected-apps/mcp/oauth).
var geminiRelay = regexp.MustCompile(`^https://oauth-redirect(?:-sandbox|-test)?\.googleusercontent\.com/[ra]/user_bound_custom-mcp-[A-Za-z0-9_-]+$`)

// registrable is a redirect an MCP client may register: a hosted or loopback
// one, or the Gemini relay. Anything else stays exact-match only: Carrel
// starts machines, so a sign-in never goes to an address nobody set up.
func (o *OAuth) registrable(s string) bool {
	return o.allowedRedirect(s) || len(s) <= 512 && geminiRelay.MatchString(s)
}

// knownRedirect is a destination the operator set up or this machine's
// loopback: the consent page warns about every other one.
func (o *OAuth) knownRedirect(s string) bool { return o.allowedRedirect(s) }

func (o *OAuth) allowedRedirect(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Fragment != "" {
		return false
	}
	if contains(o.Hosted, s) {
		return true
	}
	return u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1") && u.Port() != "" && matches(`^[0-9]+$`, u.Port()) && integer(u.Port()) > 0 && integer(u.Port()) <= 65535
}
func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(encoded(value), '\n'))
}
func oauthError(w http.ResponseWriter, code string, status int) {
	w.Header().Set("Cache-Control", "no-store")
	jsonResponse(w, status, D{"error": code})
}
func secureEqual(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func (o *OAuth) upstream(ctx context.Context, endpoint string, values url.Values) (D, int, error) {
	if o.local != nil {
		d, status := o.local.endpoint(endpoint, values)
		return d, status, nil
	}
	target, _ := o.endpoints.lookup(o.Issuer, endpoint)
	if o.ClientSecretFile != "" {
		secret, err := os.ReadFile(o.ClientSecretFile)
		if err != nil || strings.TrimSpace(string(secret)) == "" {
			return nil, 0, errors.New("oidc client secret unreadable")
		}
		values.Set("client_secret", strings.TrimSpace(string(secret)))
	}
	req, err := http.NewRequestWithContext(ctx, "POST", target, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r, err := o.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, r.StatusCode, err
	}
	d := D{}
	if len(data) > 0 {
		err = json.Unmarshal(data, &d)
	}
	return d, r.StatusCode, err
}

// providerError is an OAuth error code as RFC 6749 section 5.2 spells its own.
var providerError = regexp.MustCompile(`^[a-z0-9_.-]{1,64}$`)

// refusedExchange logs that the provider gave no tokens (#1493). The member
// gets a 503 with no reason, and the reason is in the provider's own log: this
// line says when to look, with the provider's status and error code. Never the
// body, which can hold a token, or error_description, which can name a member.
// A member who went away before the provider answered was refused nothing.
func refusedExchange(grant string, tokens D, status int, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	code, _ := tokens["error"].(string)
	if !providerError.MatchString(code) {
		code = ""
	}
	args := []any{"grant", grant, "status", status, "provider_error", code}
	if err != nil {
		args = append(args, "error", exchangeError(err))
	}
	slog.Warn("token_exchange_refused", args...)
}

// exchangeError is err as a short line for the log. Go quotes what a broken
// reply held (its first line, a header) in the error, and a broken provider
// can put anything there: the line says that it was malformed, not what it was.
func exchangeError(err error) string {
	text := err.Error()
	if i := strings.Index(text, "malformed "); i >= 0 {
		text = text[:i] + "malformed reply"
	}
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}
func (o *OAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if p := recover(); p != nil {
			logPanic("oauth", p, "path", r.URL.Path)
			oauthError(w, "temporarily_unavailable", 503)
		}
	}()
	o.Store.PurgeOAuth()
	path, method := r.URL.Path, r.Method
	if strings.HasPrefix(path, "/.well-known/oauth-protected-resource") && method == "GET" {
		o.protectedResource(w, path)
		return
	}
	if (path == "/.well-known/oauth-authorization-server" || path == "/.well-known/openid-configuration") && method == "GET" {
		o.serverMetadata(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case path == "/oauth/register" && method == "POST":
		o.register(w, r)
	case path == "/oauth/authorize" && method == "GET":
		o.authorize(w, r)
	case path == "/oauth/callback" && method == "GET":
		o.callback(w, r)
	case path == "/oauth/consent" && method == "POST":
		o.consent(w, r)
	case path == "/oauth/token" && method == "POST":
		o.withClient(w, r, func(client D) { o.exchange(w, r, client, o.Origin+"/mcp", o.Origin+"/oauth/callback") })
	case path == "/oauth/revoke" && method == "POST":
		o.withClient(w, r, func(client D) { o.revoke(w, r, client) })
	default:
		oauthError(w, "invalid_request", 404)
	}
}
func (o *OAuth) protectedResource(w http.ResponseWriter, path string) {
	resource := o.Origin + "/mcp"
	if path == "/.well-known/oauth-protected-resource/mcp/read-only" {
		resource += "/read-only"
	}
	server := o.Origin
	// A site that is its own OpenID Provider sends MCP clients there (#1615).
	if o.local != nil && o.local.provider != nil {
		server = o.local.provider.issuer
	}
	jsonResponse(w, 200, D{"resource": resource, "authorization_servers": []string{server}, "scopes_supported": scopes, "bearer_methods_supported": []string{"header"}})
}
func (o *OAuth) serverMetadata(w http.ResponseWriter) {
	jsonResponse(w, 200, D{"issuer": o.Origin, "authorization_endpoint": o.Origin + "/oauth/authorize", "token_endpoint": o.Origin + "/oauth/token", "registration_endpoint": o.Origin + "/oauth/register", "revocation_endpoint": o.Origin + "/oauth/revoke", "revocation_endpoint_auth_methods_supported": clientAuthMethods, "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": clientAuthMethods, "authorization_response_iss_parameter_supported": true, "client_id_metadata_document_supported": true, "scopes_supported": scopes})
}
func (o *OAuth) register(w http.ResponseWriter, r *http.Request) {
	o.locks[0].Lock()
	defer o.locks[0].Unlock()
	if integer(o.Store.Rows("SELECT count(*) AS n FROM oauth WHERE kind='client'")[0]["n"]) >= maxClients {
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	var data D
	if json.NewDecoder(r.Body).Decode(&data) != nil {
		oauthError(w, "invalid_request", 400)
		return
	}
	redirects, ok := data["redirect_uris"].([]any)
	// Gemini registers 6 at once (#1661).
	if !ok || len(redirects) < 1 || len(redirects) > 10 {
		oauthError(w, "invalid_redirect_uri", 400)
		return
	}
	for _, u := range redirects {
		value, ok := u.(string)
		if !ok || !o.registrable(value) {
			oauthError(w, "invalid_redirect_uri", 400)
			return
		}
	}
	method := textAt(data, "token_endpoint_auth_method", "none")
	if method != "none" && method != "client_secret_basic" && method != "client_secret_post" {
		oauthError(w, "invalid_client_metadata", 400)
		return
	}
	name := []rune(textAt(data, "client_name", "MCP client"))
	if len(name) > 100 {
		name = name[:100]
	}
	c := D{"client_id": "carrel-" + random(24), "redirect_uris": redirects, "client_name": string(name), "token_endpoint_auth_method": method, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}}
	out := D{}
	for k, v := range c {
		out[k] = v
	}
	// A confidential client gets a secret once; only its digest is kept.
	if method != "none" {
		secret := random(32)
		c["secret"] = digest(secret)
		out["client_secret"], out["client_secret_expires_at"] = secret, 0
	}
	o.Store.OAuthPut("client", str(c["client_id"]), c, registrationTTL)
	jsonResponse(w, 201, out)
}
func (o *OAuth) authorize(w http.ResponseWriter, r *http.Request) {
	resource := o.Origin + "/mcp"
	callback := o.Origin + "/oauth/callback"
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		oauthError(w, "invalid_request", 400)
		return
	}
	// The request is checked before its client: a malformed one must not
	// spend a metadata document fetch (#1663).
	res := q.Get("resource")
	if len(q["resource"]) > 1 || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || !matches(`^[A-Za-z0-9_-]{43}$`, q.Get("code_challenge")) || (res != "" && res != resource && res != resource+"/read-only") || len(q.Get("state")) > 4096 {
		oauthError(w, "invalid_request", 400)
		return
	}
	c := o.oauthClient(r.Context(), q.Get("client_id"), true)
	if c == nil || !documentRedirect(c, q.Get("redirect_uri")) {
		oauthError(w, "invalid_client", 400)
		return
	}
	state, cookie := random(32), random(32)
	// The client's challenge is checked here, at /oauth/token; the issuer
	// gets Carrel's own, from the browser's cookie, so the database never
	// holds the verifier that redeems the issuer's code (#1664).
	txn := D{"client": c["client_id"], "name": c["client_name"], "redirect": q.Get("redirect_uri"), "state": q.Get("state"), "challenge": q.Get("code_challenge"), "carrel_pkce": true, "cookie": digest(cookie)}
	o.Store.OAuthPut("state", state, txn, 600)
	params := url.Values{"client_id": {o.ClientID}, "redirect_uri": {callback}, "response_type": {"code"}, "scope": {strings.Join(scopes, " ")}, "state": {state}, "code_challenge": {challenge(upstreamVerifier(cookie))}, "code_challenge_method": {"S256"}}
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: cookie, MaxAge: 600, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
	http.Redirect(w, r, o.authorizeURL(params), 302)
}

// authorizeURL is the provider's authorization endpoint with params, kept
// apart from any query the endpoint already has.
func (o *OAuth) authorizeURL(params url.Values) string {
	if o.local != nil {
		return o.local.issuer + "/signin?" + params.Encode()
	}
	u := o.endpoints.url(o.Issuer, "authorization_endpoint")
	if strings.Contains(u, "?") {
		return u + "&" + params.Encode()
	}
	return u + "?" + params.Encode()
}

// badIss refuses an authorization response whose iss is not the issuer
// (RFC 9207). A response without iss passes unless the provider's discovery
// says it sends one.
func (o *OAuth) badIss(q url.Values) bool {
	if !q.Has("iss") {
		return o.endpoints.issParamRequired()
	}
	return !sameIssuer(q.Get("iss"), o.Issuer)
}
func (o *OAuth) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	txn := o.Store.OAuthPop("state", q.Get("state"))
	cookie, _ := r.Cookie(oauthCookie)
	value := ""
	if cookie != nil {
		value = cookie.Value
	}
	if txn == nil || !secureEqual(str(txn["cookie"]), digest(value)) || o.badIss(q) {
		o.signInFailed(w, 400)
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		provider := q.Get("error")
		if !providerError.MatchString(provider) {
			provider = ""
		}
		slog.Warn("oauth_issuer_error", "provider_error", provider, "retried", txn["retried"] != nil)
		// A sign-in session the issuer lost, as after its restart, ends here
		// once: asked again with prompt=login, the issuer starts afresh. A
		// person who chose deny (access_denied) is not asked again (#1554);
		// the lost session comes back as temporarily_unavailable instead.
		if txn["retried"] == nil && provider != "access_denied" {
			o.retrySignIn(w, r, txn)
			return
		}
		if txn["redirect"] != nil {
			o.toClient(w, r, txn, url.Values{"error": {"access_denied"}})
			return
		}
		o.signInFailed(w, 200)
		return
	}
	if txn["home"] != nil {
		o.signedIn(w, r, txn, q.Get("code"))
		return
	}
	if txn["console"] != nil && o.Console != nil {
		o.Console(w, r, txn, q.Get("code"))
		return
	}
	consent := random(32)
	txn["code"] = q.Get("code")
	o.Store.OAuthPut("consent", consent, txn, 300)
	consentPage(w, o.Theme, o.Organization, str(txn["name"]), str(txn["redirect"]), consent, o.knownRedirect(str(txn["redirect"])))
}
func (o *OAuth) consent(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		oauthError(w, "invalid_request", 400)
		return
	}
	txn := o.Store.OAuthPop("consent", r.PostForm.Get("consent"))
	cookie, _ := r.Cookie(oauthCookie)
	value := ""
	if cookie != nil {
		value = cookie.Value
	}
	if r.Header.Get("Origin") != o.Origin || txn == nil || !secureEqual(str(txn["cookie"]), digest(value)) {
		o.signInFailed(w, 400)
		return
	}
	out := url.Values{}
	if r.PostForm.Get("allow") == "yes" {
		code := str(txn["code"])
		if txn["carrel_pkce"] == true {
			// The client gets a Carrel code; the issuer's, with Carrel's
			// verifier, is sealed under it (#1664).
			code = random(32)
			sealed := sealGrant(code, string(encoded(D{"code": txn["code"], "verifier": upstreamVerifier(value)})))
			txn = merge(without(txn, "code"), D{"sealed": sealed})
		}
		o.Store.OAuthPut("code", digest(code), txn, 120)
		out.Set("code", code)
	} else {
		out.Set("error", "access_denied")
	}
	o.toClient(w, r, txn, out)
}

// toClient sends the browser back to the MCP client with out, its state and
// this site as the issuer.
func (o *OAuth) toClient(w http.ResponseWriter, r *http.Request, txn D, out url.Values) {
	out.Set("state", str(txn["state"]))
	out.Set("iss", o.Origin)
	separator := "?"
	if strings.Contains(str(txn["redirect"]), "?") {
		separator = "&"
	}
	http.Redirect(w, r, str(txn["redirect"])+separator+out.Encode(), 302)
}

// retrySignIn asks the issuer once more for the same sign-in, with
// prompt=login so it does not resume a session it no longer has.
func (o *OAuth) retrySignIn(w http.ResponseWriter, r *http.Request, txn D) {
	state := random(32)
	txn["retried"] = true
	o.Store.OAuthPut("state", state, txn, 600)
	// An MCP sign-in sends Carrel's own challenge (#1664), a home or
	// console sign-in its own verifier's; one started before #1664 still
	// sends the client's.
	pkce := str(txn["challenge"])
	switch {
	case txn["carrel_pkce"] == true:
		cookie, _ := r.Cookie(oauthCookie)
		value := ""
		if cookie != nil {
			value = cookie.Value
		}
		pkce = challenge(upstreamVerifier(value))
	case pkce == "":
		pkce = challenge(str(txn["verifier"]))
	}
	params := url.Values{"client_id": {o.ClientID}, "redirect_uri": {o.Origin + "/oauth/callback"}, "response_type": {"code"}, "scope": {strings.Join(scopes, " ")}, "state": {state}, "code_challenge": {pkce}, "code_challenge_method": {"S256"}, "prompt": {"login"}}
	http.Redirect(w, r, o.authorizeURL(params), 302)
}

// withClient parses the form, serialises on the client's lock and runs next
// for a registered client.
func (o *OAuth) withClient(w http.ResponseWriter, r *http.Request, next func(client D)) {
	if r.ParseForm() != nil {
		oauthError(w, "invalid_request", 400)
		return
	}
	q := r.PostForm
	cid, secret, basic := q.Get("client_id"), q.Get("client_secret"), false
	if id, pass, ok := r.BasicAuth(); ok {
		// RFC 6749 2.3.1: both parts are form-encoded inside Basic.
		id, e1 := url.QueryUnescape(id)
		pass, e2 := url.QueryUnescape(pass)
		if e1 != nil || e2 != nil || cid != "" && cid != id || q.Has("client_secret") {
			basicRefused(w)
			return
		}
		cid, secret, basic = id, pass, true
		r.PostForm.Set("client_id", id)
	}
	hash := sha256.Sum256([]byte(cid))
	o.locks[int(hash[0])%len(o.locks)].Lock()
	defer o.locks[int(hash[0])%len(o.locks)].Unlock()
	client := o.oauthClient(r.Context(), cid, false)
	if client == nil || !clientAuthenticated(client, secret, basic) {
		// RFC 6749 5.2: a client that tried Basic gets 401 and a challenge.
		if basic {
			basicRefused(w)
			return
		}
		oauthError(w, "invalid_client", 400)
		return
	}
	next(client)
}

func basicRefused(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="carrel"`)
	oauthError(w, "invalid_client", 401)
}

// clientAuthenticated checks the secret of a confidential client, sent the
// way it registered; a public client sends none.
func clientAuthenticated(client D, secret string, basic bool) bool {
	switch str(client["token_endpoint_auth_method"]) {
	case "client_secret_basic":
		return basic && secret != "" && secureEqual(digest(secret), str(client["secret"]))
	case "client_secret_post":
		return !basic && secret != "" && secureEqual(digest(secret), str(client["secret"]))
	default:
		return !basic && secret == ""
	}
}
func (o *OAuth) revoke(w http.ResponseWriter, r *http.Request, client D) {
	q := r.PostForm
	cid := q.Get("client_id")
	token := q.Get("token")
	kind, txn, upstream := o.refreshGrant(token)
	// A token rotated within the grace window stands for its successor,
	// which a refresh may still replay: revoke that one (#1664).
	// It may have rotated again since: follow the chain to the live one.
	target, seen := token, []string{}
	for i := 0; txn == nil && i < 8; i++ {
		replayed := o.replayed(digest(target), cid)
		if replayed == nil {
			break
		}
		seen = append(seen, target)
		target = str(replayed["refresh_token"])
		kind, txn, upstream = o.refreshGrant(target)
	}

	if txn != nil && txn["client"] == cid {
		// A provider that publishes no revocation endpoint has nothing to
		// revoke upstream; the local record still goes.
		if _, ok := o.endpoints.lookup(o.Issuer, "revocation_endpoint"); !ok {
			o.Store.OAuthPop(kind, digest(target))
			o.forget(token)
			o.forget(target)
			for _, t := range seen {
				o.forget(t)
			}
			jsonResponse(w, 200, D{})
			return
		}
		// The issuer's token, never the Carrel one it stands for (#1664).
		_, status, err := o.upstream(r.Context(), "revocation_endpoint", url.Values{"client_id": {o.ClientID}, "token": {upstream}, "token_type_hint": {"refresh_token"}})
		if err != nil || status != 200 {
			oauthError(w, "temporarily_unavailable", 503)
			return
		}
		o.Store.OAuthPop(kind, digest(target))
	}
	o.forget(token)
	o.forget(target)
	for _, t := range seen {
		o.forget(t)
	}
	jsonResponse(w, 200, D{})
	return
}
func (o *OAuth) exchange(w http.ResponseWriter, r *http.Request, client D, resource, callback string) {
	q := r.PostForm
	cid := q.Get("client_id")
	if res, ok := q["resource"]; ok && (len(res) != 1 || res[0] != resource && res[0] != resource+"/read-only") {
		oauthError(w, "invalid_client", 400)
		return
	}
	grant := q.Get("grant_type")
	body := url.Values{"client_id": {o.ClientID}, "grant_type": {grant}}
	kind, key := "", ""
	var txn D
	switch grant {
	case "authorization_code":
		kind = "code"
		code, verifier := q.Get("code"), q.Get("code_verifier")
		key = digest(code)
		txn = o.Store.OAuthGet(kind, key)
		if txn == nil || txn["client"] != cid || q.Get("redirect_uri") != str(txn["redirect"]) || !matches(`^[A-Za-z0-9._~-]{43,128}$`, verifier) || !secureEqual(challenge(verifier), str(txn["challenge"])) {
			// Why, without the values: an unknown or used code, or one this client cannot redeem.
			reason := "code_unknown_or_used"
			if txn != nil {
				reason = "client_redirect_or_verifier_mismatch"
			}
			slog.Warn("oauth_exchange_refused", "grant", grant, "reason", reason)
			oauthError(w, "invalid_grant", 400)
			return
		}
		upstreamCode, upstreamVerifier := code, verifier
		if txn["sealed"] != nil {
			plain, ok := openGrant(code, str(txn["sealed"]))
			sealed := D{}
			if ok {
				sealed = decode(plain)
			}
			if str(sealed["code"]) == "" {
				oauthError(w, "invalid_grant", 400)
				return
			}
			upstreamCode, upstreamVerifier = str(sealed["code"]), str(sealed["verifier"])
		}
		body.Set("code", upstreamCode)
		body.Set("code_verifier", upstreamVerifier)
		body.Set("redirect_uri", callback)
	case "refresh_token":
		token := q.Get("refresh_token")
		key = digest(token)
		if tokens := o.replayed(key, cid); tokens != nil {
			w.Header().Set("Pragma", "no-cache")
			jsonResponse(w, 200, tokens)
			return
		}
		var upstream string
		kind, txn, upstream = o.refreshGrant(token)
		if txn == nil || txn["client"] != cid {
			oauthError(w, "invalid_grant", 400)
			return
		}
		body.Set("refresh_token", upstream)
	default:
		oauthError(w, "unsupported_grant_type", 400)
		return
	}
	tokens, status, err := o.upstream(r.Context(), "token_endpoint", body)
	if err == nil && status == 400 && tokens["error"] == "invalid_grant" {
		// A refresh token that expired is routine: no line. A code the issuer
		// refuses is usually a consent page left open past its code lifespan.
		if kind == "code" {
			slog.Warn("oauth_exchange_refused", "grant", grant, "reason", "issuer_refused")
		}
		o.Store.OAuthPop(kind, key)
		oauthError(w, "invalid_grant", 400)
		return
	}
	access, ok := tokens["access_token"].(string)
	if err != nil || status != 200 || !ok || access == "" {
		refusedExchange(grant, tokens, status, err)
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	if _, err = o.Verifier.Verify(r.Context(), access); err != nil {
		var unavailable IssuerUnavailable
		if errors.As(err, &unavailable) {
			oauthError(w, "temporarily_unavailable", 503)
		} else {
			args := []any{"grant", grant, "reason", "token_not_accepted"}
			if errors.Is(err, errNoMembership) {
				args = append(args, "detail", err.Error())
			}
			slog.Warn("oauth_exchange_refused", args...)
			oauthError(w, "invalid_grant", 400)
		}
		return
	}
	scope := fallback(tokens, "scope", "")
	if tokens["scope"] == nil && boolean(txn["offline"]) {
		scope = "offline_access"
	}
	scopeText, ok := scope.(string)
	if !ok {
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	offline := contains(strings.Fields(scopeText), "offline_access")
	ttl := intAt(tokens, "refresh_expires_in", 1800)
	refresh, ok := tokens["refresh_token"].(string)
	if tokens["refresh_token"] != nil && !ok {
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	if refresh != "" && (ttl < 0 || (ttl == 0 && !offline)) {
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	// The client gets a Carrel token for the issuer's (#1664), a new one
	// whenever the issuer sends one; the one it presented then goes.
	issued := ""
	o.Store.Transaction(func(tx *Store) {
		// A legacy token the issuer did not replace is wrapped as it is, so
		// the raw one stops working here.
		if refresh == "" && kind == "refresh" {
			// The same token keeps its own deadline, or none.
			refresh, ttl = body.Get("refresh_token"), 0
			if rows := tx.Rows("SELECT expires FROM oauth WHERE kind=? AND id=?", kind, key); len(rows) > 0 && num(rows[0]["expires"]) > 0 {
				ttl = max(1, int(num(rows[0]["expires"]))-int(time.Now().Unix()))
			}
		}
		if refresh != "" {
			issued = issueGrant(tx, cid, refresh, offline, ttl)
		}
		if grant == "authorization_code" || refresh != "" {
			tx.Exec("DELETE FROM oauth WHERE kind=? AND id=?", kind, key)
		}
		duration := clientTTL
		if offline {
			duration = 0
		}
		// A metadata document's client stays its document's, kept in its
		// cache, not as a registration.
		if client["metadata_document"] == true {
			keepMetadataClient(tx, client, offline)
		} else {
			tx.OAuthPut("client", cid, client, duration)
		}
	})
	if issued != "" {
		tokens["refresh_token"] = issued
	}
	if grant == "refresh_token" && issued != "" {
		o.remember(key, cid, tokens)
	}
	w.Header().Set("Pragma", "no-cache")
	jsonResponse(w, 200, tokens)
}

// consentStyle is the look of the pages served without the console's
// script: ui.zyx.tw's tokens (zyx-tw/ui registry/zyx/styles/globals.css),
// written out because these pages load no stylesheet. A theme's own
// stylesheet follows it (theme.inline); the organization's name is a text
// label in the corner. Maple Mono
// (SIL OFL 1.1) and a Noto Sans TC subset for the consent page's Chinese
// come from the site itself.
const consentStyle = `
@font-face { font-family: "Maple Mono NF CN"; src: url(/fonts/MapleMonoNFCN-Regular.woff2) format("woff2"); font-weight: 400; font-display: swap; }
@font-face { font-family: "Maple Mono NF CN"; src: url(/fonts/MapleMonoNFCN-SemiBold.woff2) format("woff2"); font-weight: 500 600; font-display: swap; }
@font-face { font-family: "Noto Sans TC"; src: url(/fonts/noto-sans-tc-consent.woff2) format("woff2"); font-weight: 100 900; font-display: swap; }
:root { color-scheme: light; font-family: var(--font); font-size: 16px; line-height: var(--leading-body);
  --font: "Maple Mono NF CN", "Noto Sans TC", ui-monospace, monospace; --leading-body: 1.625rem;
  --background: oklch(0.993 0.001 90); --foreground: oklch(0.24 0.012 60); --muted: oklch(0.962 0.002 90); --muted-foreground: oklch(0.5 0.01 70);
  --primary: oklch(0.24 0.012 60); --primary-foreground: oklch(0.993 0.001 90); --border: oklch(0.24 0.012 60 / 12%); --input: oklch(0.24 0.012 60 / 18%);
  --ring: oklch(0.24 0.012 60); --radius-control: 10px; --gutter: .75rem;
  --shadow-window: 0 1px 2px oklch(0.24 0.012 60 / 6%), 0 8px 24px oklch(0.24 0.012 60 / 8%); --ease: cubic-bezier(0.22, 1, 0.36, 1); }
* { box-sizing: border-box; margin: 0; }
body { background: var(--background); color: var(--foreground); }
header { position: fixed; top: var(--gutter); left: var(--gutter); display: flex; gap: .5rem; padding: .5rem; color: var(--muted-foreground); }
header span:last-child { color: var(--foreground); }
main { min-height: 100svh; display: flex; align-items: center; justify-content: center; padding: 5rem 1.5rem; }
form { width: 100%; max-width: 42rem; display: flex; flex-direction: column; align-items: center; gap: 3rem; text-align: center; }
h1 { font-size: 1.5rem; line-height: 2rem; font-weight: 500; }
.text { display: flex; flex-direction: column; gap: 1rem; color: var(--muted-foreground); overflow-wrap: anywhere; }
strong { color: var(--foreground); font-weight: 500; }
.actions { display: flex; gap: .75rem; }
button { height: 2.5rem; padding: 0 1rem; border: 1px solid var(--input); border-radius: var(--radius-control); background: var(--background);
  color: var(--foreground); font: inherit; font-weight: 500; cursor: pointer; transition: background-color 150ms var(--ease); outline: 2px solid transparent; outline-offset: 2px; }
button:hover { background: var(--muted); }
button.primary { border-color: transparent; background: var(--primary); color: var(--primary-foreground); }
button.primary:hover { background: color-mix(in oklch, var(--primary) 88%, transparent); }
button:focus-visible { box-shadow: 0 0 0 3px color-mix(in oklch, var(--ring) 25%, transparent); }
`

// consentPage asks the person to let an agent in. organization names whose
// accounts sign in here (Config.OrganizationName); empty shows Carrel alone.
// t is the site's theme, nil for the default.
func consentPage(w http.ResponseWriter, t *theme, organization, name, redirect, nonce string, known bool) {
	u, err := url.Parse(redirect)
	must(err)
	host := u.Hostname()
	if u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		panic("invalid callback")
	}
	if strings.Contains(host, ":") {
		if net.ParseIP(host) == nil {
			panic("invalid callback host")
		}
	} else if !matches(`^[A-Za-z0-9.-]+$`, host) {
		panic("invalid callback host")
	}
	style := t.inline(consentStyle)
	sum := sha256.Sum256([]byte(style))
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'; font-src 'self'; form-action 'self' "+u.Scheme+"://"+u.Host+"; frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("Referrer-Policy", "strict-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Where the code goes, in the person's words: a client registered by
	// anyone names itself, so the destination is what they can check.
	destination := "這台電腦上的程式"
	if u.Scheme == "https" {
		destination = "<strong>" + html.EscapeString(host) + "</strong>"
	}
	warning := ""
	if !known {
		warning = "只有你剛在這個 app 按下連接時才允許，別人傳來的連結請按取消。"
	}
	header, revoke := "<span>Carrel</span>", ""
	if organization != "" {
		org := html.EscapeString(organization)
		header = "<span>" + org + `</span><span aria-hidden="true">/</span><span>Carrel</span>`
		revoke = "你可以在 " + org + " 帳號的應用程式頁面撤銷存取。"
	}
	fmt.Fprintf(w, `<!doctype html><html lang="zh-Hant"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>連接 Carrel</title><style>%s</style></head><body><header>%s</header><main><form method="post" action="/oauth/consent" aria-labelledby="title"><h1 id="title">連接 Carrel</h1><div class="text"><p>允許 <strong>%s</strong> 以你的帳號權限管理 Carrel 資源。</p><p>登入結果會送到 %s。%s</p><p>登入會持續保留，關閉瀏覽器後仍可使用。%s</p></div><input type="hidden" name="consent" value="%s"><div class="actions"><button name="allow" value="no">取消</button><button class="primary" name="allow" value="yes">允許</button></div></form></main></body></html>`, style, header, html.EscapeString(name), destination, warning, revoke, html.EscapeString(nonce))
}
