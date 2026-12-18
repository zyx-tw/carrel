package carrel

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/zitadel/oidc/v3/pkg/oidc"
	"github.com/zitadel/oidc/v3/pkg/op"
)

// Carrel Auth (#1615, PLAN 3.4): a site with no issuer is an OpenID
// Provider at <origin>/accounts. zitadel/oidc runs the protocol; this file is
// its storage, kept in Carrel's own tables:
//
//	site(op_client, <client_id>)   a client an admin registered
//	site(op_key, signing|crypto)   the signing key and the token encryption key
//	oauth(op_auth, <id>)           an authorization request, until its code is used
//	oauth(op_code, <digest>)       a code, naming its request
//	oauth(op_access, <digest>)     an access token
//	oauth(op_refresh, <digest>)    a refresh token
//	oauth(op_session, <digest>)    a browser's sign-in at /accounts, for single sign-on
//
// It runs beside the passkey sign-in of accounts.go: Carrel's own sign-in
// still uses that, and moves onto the provider in a later release.

const (
	opClientKind    = "op_client"
	opKeyKind       = "op_key"
	opAuthKind      = "op_auth"
	opCodeKind      = "op_code"
	opAccessKind    = "op_access"
	opRefreshKind   = "op_refresh"
	opSessionKind   = "op_session"
	opAuthTTL       = 600
	opCodeTTL       = 120
	opAccessTTL     = 900
	opRefreshTTL    = 30 * 24 * 3600
	opSessionTTL    = 12 * 3600
	opIDTokenTTL    = time.Hour
	opSessionCookie = "__Host-carrel_accounts"
	// opBrowserCookie ties an authorization request to the browser that
	// started it: only that browser signs in to it and takes its code.
	opBrowserCookie = "__Host-carrel_browser"
	// scopeGroups asks for the groups claim: group names, admins included.
	scopeGroups = "groups"
)

// authProvider is Carrel Auth's OpenID Provider.
type authProvider struct {
	store  *Store
	origin string
	issuer string
	op     *op.Provider
	// hosted are the https redirect URIs a dynamic client may register,
	// beside loopback http (Config.HostedRedirects).
	hosted []string
	theme  *theme
	// fetches counts metadata fetches in the current minute.
	fetchMu           sync.Mutex
	fetchMinute       int64
	fetchesThisMinute int
}

func newProvider(store *Store, origin string) *authProvider {
	p := &authProvider{store: store, origin: origin, issuer: origin + "/accounts"}
	var key [32]byte
	b, err := hex.DecodeString(str(p.keyRow("crypto", func() D {
		k := make([]byte, 32)
		_, err := rand.Read(k)
		must(err)
		return D{"key": hex.EncodeToString(k)}
	})["key"]))
	if err != nil || len(b) != 32 {
		panic("carrel: op_key crypto is not 32 bytes")
	}
	copy(key[:], b)
	p.op, err = op.NewProvider(&op.Config{
		CryptoKey:             key,
		CodeMethodS256:        true,
		AuthMethodPost:        true,
		GrantTypeRefreshToken: true,
		SupportedClaims:       []string{"sub", "aud", "exp", "iat", "iss", "auth_time", "nonce", "amr", "azp", "preferred_username", "name", "email", "email_verified", "groups"},
		SupportedScopes:       []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail, oidc.ScopeOfflineAccess, scopeGroups},
		// RFC 9207: the issuer goes with every authorization response.
		AuthorizationResponseIssParameterSupported: true,
	}, &opStorage{p}, op.StaticIssuer(p.issuer), op.WithLogger(slog.Default()))
	must(err)
	return p
}

// keyRow reads site(op_key, id), making it with make the first time.
func (p *authProvider) keyRow(id string, make func() D) D {
	var row D
	p.store.Transaction(func(tx *Store) {
		row = tx.SiteGet(opKeyKind, id)
		if row == nil {
			row = make()
			tx.SitePut(opKeyKind, id, row)
		}
	})
	return row
}

// signing is the RS256 key ID tokens are signed with.
func (p *authProvider) signing() (*rsa.PrivateKey, string) {
	row := p.keyRow("signing", func() D {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		must(err)
		der := x509.MarshalPKCS1PrivateKey(k)
		return D{"pem": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})), "kid": randomID()}
	})
	block, _ := pem.Decode([]byte(str(row["pem"])))
	if block == nil {
		panic("carrel: op_key signing is not PEM")
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	must(err)
	return k, str(row["kid"])
}

// routes mounts the provider under /accounts, beside the passkey pages
// there, and its RFC 8414 metadata at the host's root.
func (p *authProvider) routes(mux *http.ServeMux) {
	stripped := http.StripPrefix("/accounts", p.op)
	// Tokens and claims are never cached (RFC 6749 5.1, OIDC Core 5.3.2).
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/accounts/oauth/token", "/accounts/userinfo", "/accounts/oauth/introspect":
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Pragma", "no-cache")
		}
		stripped.ServeHTTP(w, r)
	})
	mux.Handle("/accounts/", inner)
	mux.Handle("/accounts/authorize", p.bindBrowser(inner))
	// Every method: zitadel answers a POST to the callback too.
	mux.HandleFunc("/accounts/authorize/callback", func(w http.ResponseWriter, r *http.Request) {
		if a := p.authRequest(r.URL.Query().Get("id")); a == nil || !p.bound(r, a) {
			accountPage(w, 400, p.theme, "Sign in", `<div class="hero"><h1 class="headline">Sign in</h1><p class="subtitle">This sign-in was started in another browser. Start again from the site you came from.</p></div>`)
			return
		}
		inner.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /accounts/register", p.register)
	mux.HandleFunc("GET /accounts/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server/accounts", p.discovery)
}

// discovery is zitadel's document with what Carrel adds to it: dynamic
// registration and Client ID Metadata Documents, for public clients.
func (p *authProvider) discovery(w http.ResponseWriter, r *http.Request) {
	c := op.CreateDiscoveryConfig(op.ContextWithIssuer(r.Context(), p.issuer), p.op, p.op.Storage())
	c.RegistrationEndpoint = p.issuer + "/register"
	c.ClientIDMetadataDocumentSupported = true
	if !slices.Contains(c.TokenEndpointAuthMethodsSupported, oidc.AuthMethodNone) {
		c.TokenEndpointAuthMethodsSupported = append(c.TokenEndpointAuthMethodsSupported, oidc.AuthMethodNone)
	}
	jsonResponse(w, 200, c)
}

type browserKey struct{}
type resourceKey struct{}

// bindBrowser gives the browser a random cookie, once, and hands its digest
// to CreateAuthRequest through the context.
func (p *authProvider) bindBrowser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		value := ""
		if c, err := r.Cookie(opBrowserCookie); err == nil && len(c.Value) == 32 {
			value = c.Value
		} else {
			value = random(24)
			http.SetCookie(w, &http.Cookie{Name: opBrowserCookie, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		}
		// zitadel drops resource (RFC 8707): it rides the context to
		// CreateAuthRequest, which makes it the token's audience.
		_ = r.ParseForm()
		ctx := context.WithValue(r.Context(), browserKey{}, digest(value))
		ctx = context.WithValue(ctx, resourceKey{}, r.Form["resource"])
		// Only the authorize step, which is rate limited, fetches a new
		// Client ID Metadata Document; the other endpoints read the cache.
		ctx = context.WithValue(ctx, fetchKey{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// bound reports whether r comes from the browser that started a.
func (p *authProvider) bound(r *http.Request, a *opAuthRequest) bool {
	c, err := r.Cookie(opBrowserCookie)
	return err == nil && str(a.D["browser"]) != "" && secureEqual(digest(c.Value), str(a.D["browser"]))
}

// callbackURL is where a finished sign-in sends the browser back to.
func (p *authProvider) callbackURL(ctx context.Context, id string) string {
	return op.AuthCallbackURL(p.op)(op.ContextWithIssuer(ctx, p.issuer), id)
}

// authRequest is a stored request, or nil.
func (p *authProvider) authRequest(id string) *opAuthRequest {
	if p == nil || id == "" {
		return nil
	}
	d := p.store.OAuthGet(opAuthKind, id)
	if d == nil {
		return nil
	}
	return &opAuthRequest{id: id, D: d}
}

// complete binds a request to the account that signed in.
func (p *authProvider) complete(id, sub string, authTime int64, amr []string) bool {
	done := false
	p.store.Transaction(func(tx *Store) {
		d := tx.OAuthGet(opAuthKind, id)
		if d == nil {
			return
		}
		d["sub"], d["auth_time"], d["amr"], d["done"] = sub, authTime, amr, true
		tx.OAuthPut(opAuthKind, id, d, opAuthTTL)
		done = true
	})
	return done
}

// fail sends an error to the client of a request, as the protocol says.
func (p *authProvider) fail(w http.ResponseWriter, r *http.Request, a *opAuthRequest, err error) {
	r = r.WithContext(op.ContextWithIssuer(r.Context(), p.issuer))
	op.AuthRequestError(w, r, a, err, p.op)
}

// The browser's session at the provider.

// session is the account a browser signed in with, while it may still sign
// in: an account that is no longer active has no session.
func (p *authProvider) session(r *http.Request) D {
	c, err := r.Cookie(opSessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	s := p.store.OAuthGet(opSessionKind, digest(c.Value))
	if s == nil {
		return nil
	}
	if a := accountGet(p.store, str(s["sub"])); a == nil || a["state"] != accountActive {
		return nil
	}
	return s
}

// startSession is the cookie value of a new session for sub.
func (p *authProvider) startSession(sub string, authTime int64, amr []string) string {
	id := random(32)
	p.store.OAuthPut(opSessionKind, digest(id), D{"sub": sub, "auth_time": authTime, "amr": amr}, opSessionTTL)
	return id
}

func setProviderSession(w http.ResponseWriter, id string) {
	http.SetCookie(w, &http.Cookie{Name: opSessionCookie, Value: id, Path: "/", MaxAge: opSessionTTL, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
}

// resume answers a request from the browser's session when it may: no
// prompt asks for a sign-in, the sign-in is fresh enough for max_age, and an
// id_token_hint names the same account. It returns the redirect, or "" when
// the person has to sign in. With prompt=none that is an error for the client.
func (p *authProvider) resume(w http.ResponseWriter, r *http.Request, a *opAuthRequest) (string, bool) {
	s := p.reusable(r, a)
	if s != nil && !p.needsConsent(r.Context(), a, str(s["sub"])) {
		p.complete(a.id, str(s["sub"]), int64(integer(s["auth_time"])), stringList(s["amr"]))
		return p.callbackURL(r.Context(), a.id), true
	}
	if slices.Contains(a.prompt(), oidc.PromptNone) {
		if s != nil {
			p.fail(w, r, a, (&oidc.Error{ErrorType: "consent_required", Description: "The person has not approved this client"}))
		} else {
			p.fail(w, r, a, oidc.ErrLoginRequired())
		}
		return "", true
	}
	return "", false
}

// reusable is the browser's session when it may answer a without a new
// sign-in: no prompt asks for one, the sign-in is fresh enough for max_age,
// and an id_token_hint names the same account. Otherwise nil.
func (p *authProvider) reusable(r *http.Request, a *opAuthRequest) D {
	s := p.session(r)
	if s == nil || slices.Contains(a.prompt(), oidc.PromptLogin) || slices.Contains(a.prompt(), oidc.PromptSelectAccount) {
		return nil
	}
	// max_age 0 asks for a new sign-in, like prompt=login.
	if age := a.D["max_age"]; age != nil && (integer(age) == 0 || time.Now().Unix()-int64(integer(s["auth_time"])) > int64(integer(age))) {
		return nil
	}
	if str(a.D["hint_sub"]) != "" && str(a.D["hint_sub"]) != str(s["sub"]) {
		return nil
	}
	return s
}

func stringList(v any) []string {
	out := []string{}
	switch l := v.(type) {
	case []string:
		return l
	case []any:
		for _, x := range l {
			out = append(out, str(x))
		}
	}
	return out
}

// opAuthRequest is a stored authorization request.
type opAuthRequest struct {
	id string
	D
}

func (a *opAuthRequest) GetID() string    { return a.id }
func (a *opAuthRequest) GetACR() string   { return "" }
func (a *opAuthRequest) GetAMR() []string { return stringList(a.D["amr"]) }

// GetAudience is the client, and the resource it asked for: a token for
// Carrel's MCP endpoint names it, and one for the portal does not.
func (a *opAuthRequest) GetAudience() []string {
	if r := str(a.D["resource"]); r != "" {
		return []string{str(a.D["client_id"]), r}
	}
	return []string{str(a.D["client_id"])}
}
func (a *opAuthRequest) GetClientID() string    { return str(a.D["client_id"]) }
func (a *opAuthRequest) GetNonce() string       { return str(a.D["nonce"]) }
func (a *opAuthRequest) GetRedirectURI() string { return str(a.D["redirect_uri"]) }
func (a *opAuthRequest) GetScopes() []string    { return stringList(a.D["scopes"]) }
func (a *opAuthRequest) GetState() string       { return str(a.D["state"]) }
func (a *opAuthRequest) GetSubject() string     { return str(a.D["sub"]) }
func (a *opAuthRequest) Done() bool             { return boolean(a.D["done"]) }
func (a *opAuthRequest) prompt() []string       { return stringList(a.D["prompt"]) }
func (a *opAuthRequest) GetResponseMode() oidc.ResponseMode {
	return oidc.ResponseMode(str(a.D["response_mode"]))
}
func (a *opAuthRequest) GetResponseType() oidc.ResponseType {
	return oidc.ResponseType(str(a.D["response_type"]))
}
func (a *opAuthRequest) GetAuthTime() time.Time {
	return time.Unix(int64(integer(a.D["auth_time"])), 0)
}
func (a *opAuthRequest) GetCodeChallenge() *oidc.CodeChallenge {
	if str(a.D["challenge"]) == "" {
		return nil
	}
	return &oidc.CodeChallenge{Challenge: str(a.D["challenge"]), Method: oidc.CodeChallengeMethod(str(a.D["challenge_method"]))}
}

// opTokenRequest is what a refresh token carries.
type opTokenRequest struct{ D }

func (t *opTokenRequest) GetAMR() []string            { return stringList(t.D["amr"]) }
func (t *opTokenRequest) GetAudience() []string       { return stringList(t.D["aud"]) }
func (t *opTokenRequest) GetClientID() string         { return str(t.D["client_id"]) }
func (t *opTokenRequest) GetScopes() []string         { return stringList(t.D["scopes"]) }
func (t *opTokenRequest) GetSubject() string          { return str(t.D["sub"]) }
func (t *opTokenRequest) SetCurrentScopes(s []string) { t.D["scopes"] = s }
func (t *opTokenRequest) GetAuthTime() time.Time {
	return time.Unix(int64(integer(t.D["auth_time"])), 0)
}

// opClient is a client an admin registered.
type opClient struct{ D }

func (c opClient) GetID() string          { return str(c.D["client_id"]) }
func (c opClient) RedirectURIs() []string { return stringList(c.D["redirect_uris"]) }
func (c opClient) PostLogoutRedirectURIs() []string {
	return stringList(c.D["post_logout_redirect_uris"])
}
func (c opClient) ApplicationType() op.ApplicationType {
	if c.AuthMethod() == oidc.AuthMethodNone {
		return op.ApplicationTypeNative
	}
	return op.ApplicationTypeWeb
}
func (c opClient) AuthMethod() oidc.AuthMethod { return oidc.AuthMethod(str(c.D["auth_method"])) }
func (c opClient) ResponseTypes() []oidc.ResponseType {
	return []oidc.ResponseType{oidc.ResponseTypeCode}
}
func (c opClient) GrantTypes() []oidc.GrantType {
	return []oidc.GrantType{oidc.GrantTypeCode, oidc.GrantTypeRefreshToken}
}
func (c opClient) LoginURL(id string) string {
	return "/accounts/signin?" + url.Values{"request": {id}}.Encode()
}
func (c opClient) AccessTokenType() op.AccessTokenType  { return op.AccessTokenTypeBearer }
func (c opClient) IDTokenLifetime() time.Duration       { return opIDTokenTTL }
func (c opClient) DevMode() bool                        { return false }
func (c opClient) IsScopeAllowed(s string) bool         { return s == scopeGroups }
func (c opClient) IDTokenUserinfoClaimsAssertion() bool { return false }
func (c opClient) ClockSkew() time.Duration             { return 0 }
func (c opClient) RestrictAdditionalIdTokenScopes() func([]string) []string {
	return func(s []string) []string { return s }
}
func (c opClient) RestrictAdditionalAccessTokenScopes() func([]string) []string {
	return func(s []string) []string { return s }
}

// opStorage is op.Storage over Carrel's tables.
type opStorage struct{ p *authProvider }

var errUnknownClient = errors.New("no client has this id")

func (s *opStorage) Health(context.Context) error { return nil }

func (s *opStorage) GetClientByClientID(ctx context.Context, id string) (op.Client, error) {
	c := s.p.client(ctx, id)
	if c == nil {
		return nil, oidc.ErrInvalidClient().WithParent(errUnknownClient)
	}
	return opClient{c}, nil
}

func (s *opStorage) AuthorizeClientIDSecret(_ context.Context, id, secret string) error {
	c := s.p.store.SiteGet(opClientKind, id)
	if c == nil || str(c["secret_sha256"]) == "" || !secureEqual(digest(secret), str(c["secret_sha256"])) {
		return oidc.ErrInvalidClient().WithDescription("The client id or secret is wrong")
	}
	return nil
}

func (s *opStorage) CreateAuthRequest(ctx context.Context, r *oidc.AuthRequest, hintSub string) (op.AuthRequest, error) {
	browser, _ := ctx.Value(browserKey{}).(string)
	if browser == "" {
		return nil, oidc.ErrServerError().WithDescription("authorization request without a browser")
	}
	c := s.p.client(ctx, r.ClientID)
	if c == nil {
		return nil, oidc.ErrInvalidClient()
	}
	// The only resources here are Carrel's own MCP endpoints.
	resources, _ := ctx.Value(resourceKey{}).([]string)
	resource := ""
	switch {
	case len(resources) > 1:
		return nil, oidc.ErrInvalidRequest().WithDescription("Send at most one resource")
	case len(resources) == 1:
		resource = resources[0]
		if resource != s.p.origin+"/mcp" && resource != s.p.origin+"/mcp/read-only" {
			return nil, oidc.ErrInvalidRequest().WithDescription("resource is %s/mcp or none", s.p.origin)
		}
	}
	// zitadel/oidc does not require PKCE: a public client must use S256.
	if (opClient{c}).AuthMethod() == oidc.AuthMethodNone && (r.CodeChallenge == "" || r.CodeChallengeMethod != oidc.CodeChallengeMethodS256) {
		return nil, oidc.ErrInvalidRequest().WithDescription("A public client sends code_challenge with code_challenge_method S256")
	}
	d := D{
		"client_id": r.ClientID, "redirect_uri": r.RedirectURI, "scopes": []string(r.Scopes), "state": r.State,
		"nonce": r.Nonce, "response_type": string(r.ResponseType), "response_mode": string(r.ResponseMode),
		"challenge": r.CodeChallenge, "challenge_method": string(r.CodeChallengeMethod),
		"prompt": []string(r.Prompt), "hint_sub": hintSub, "browser": browser, "resource": resource,
	}
	if r.MaxAge != nil {
		d["max_age"] = int64(*r.MaxAge)
	}
	id := random(24)
	s.p.store.OAuthPut(opAuthKind, id, d, opAuthTTL)
	return &opAuthRequest{id: id, D: d}, nil
}

func (s *opStorage) AuthRequestByID(_ context.Context, id string) (op.AuthRequest, error) {
	if a := s.p.authRequest(id); a != nil {
		return a, nil
	}
	return nil, errors.New("no such authorization request")
}

// AuthRequestByCode takes the code out as it reads it, so two exchanges
// of one code cannot both pass.
func (s *opStorage) AuthRequestByCode(_ context.Context, code string) (op.AuthRequest, error) {
	c := s.p.store.OAuthPop(opCodeKind, digest(code))
	if c == nil {
		return nil, errors.New("no such code")
	}
	a := s.p.authRequest(str(c["id"]))
	if a == nil {
		return nil, errors.New("no such code")
	}
	return a, nil
}

// SaveAuthCode keeps one code per request: a second callback gets none.
func (s *opStorage) SaveAuthCode(_ context.Context, id, code string) error {
	var err error
	s.p.store.Transaction(func(tx *Store) {
		a := tx.OAuthGet(opAuthKind, id)
		if a == nil || boolean(a["coded"]) {
			err = errors.New("this sign-in already returned its code")
			return
		}
		a["coded"] = true
		tx.OAuthPut(opAuthKind, id, a, opAuthTTL)
		tx.OAuthPut(opCodeKind, digest(code), D{"id": id}, opCodeTTL)
	})
	return err
}

// DeleteAuthRequest runs once a code is exchanged: the request and its
// code go, so a code works once.
func (s *opStorage) DeleteAuthRequest(_ context.Context, id string) error {
	s.p.store.Transaction(func(tx *Store) {
		tx.OAuthPop(opAuthKind, id)
		tx.Exec("DELETE FROM oauth WHERE kind=? AND json_extract(data,'$.id')=?", opCodeKind, id)
	})
	return nil
}

// tokenRequest flattens what a token is issued for.
func tokenRequest(r op.TokenRequest) D {
	d := D{"sub": r.GetSubject(), "aud": r.GetAudience(), "scopes": r.GetScopes()}
	if i, ok := r.(op.IDTokenRequest); ok {
		d["client_id"], d["auth_time"], d["amr"] = i.GetClientID(), i.GetAuthTime().Unix(), i.GetAMR()
	}
	return d
}

func (s *opStorage) access(tx *Store, req D, refresh string) (string, time.Time) {
	if cid := str(req["client_id"]); cid != "" {
		s.p.keepDynamic(tx, cid)
	}
	id := random(32)
	exp := time.Now().Add(opAccessTTL * time.Second)
	tx.OAuthPut(opAccessKind, digest(id), merge(req, D{"exp": exp.Unix(), "refresh": refresh}), opAccessTTL)
	return id, exp
}

func (s *opStorage) CreateAccessToken(_ context.Context, r op.TokenRequest) (id string, exp time.Time, err error) {
	if !accountActiveSub(s.p.store, r.GetSubject()) {
		return "", time.Time{}, oidc.ErrInvalidGrant()
	}
	s.p.store.Transaction(func(tx *Store) { id, exp = s.access(tx, tokenRequest(r), "") })
	return id, exp, nil
}

// CreateAccessAndRefreshTokens issues a pair. A refresh token is used once:
// the old one goes with the access tokens it made.
func (s *opStorage) CreateAccessAndRefreshTokens(_ context.Context, r op.TokenRequest, current string) (access, refresh string, exp time.Time, err error) {
	if !accountActiveSub(s.p.store, r.GetSubject()) {
		return "", "", time.Time{}, oidc.ErrInvalidGrant()
	}
	req := tokenRequest(r)
	refresh = random(32)
	s.p.store.Transaction(func(tx *Store) {
		if current != "" {
			old := tx.OAuthPop(opRefreshKind, digest(current))
			if old == nil {
				err = op.ErrInvalidRefreshToken
				return
			}
			tx.Exec("DELETE FROM oauth WHERE kind=? AND json_extract(data,'$.refresh')=?", opAccessKind, digest(current))
			req = merge(old, D{"scopes": r.GetScopes()})
		}
		tx.OAuthPut(opRefreshKind, digest(refresh), req, opRefreshTTL)
		access, exp = s.access(tx, req, digest(refresh))
	})
	if err != nil {
		return "", "", time.Time{}, err
	}
	return access, refresh, exp, nil
}

func (s *opStorage) TokenRequestByRefreshToken(_ context.Context, refresh string) (op.RefreshTokenRequest, error) {
	t := s.p.store.OAuthGet(opRefreshKind, digest(refresh))
	if t == nil || !accountActiveSub(s.p.store, str(t["sub"])) {
		return nil, op.ErrInvalidRefreshToken
	}
	return &opTokenRequest{t}, nil
}

// TerminateSession ends what an account has at a client, and its browser
// sessions here: zitadel's end_session handler does not clear the cookie,
// so the session row goes and the cookie points at nothing.
func (s *opStorage) TerminateSession(_ context.Context, sub, clientID string) error {
	s.p.store.Transaction(func(tx *Store) {
		tx.Exec("DELETE FROM oauth WHERE kind IN (?,?) AND json_extract(data,'$.sub')=? AND json_extract(data,'$.client_id')=?", opAccessKind, opRefreshKind, sub, clientID)
		tx.Exec("DELETE FROM oauth WHERE kind=? AND json_extract(data,'$.sub')=?", opSessionKind, sub)
	})
	return nil
}

func (s *opStorage) GetRefreshTokenInfo(_ context.Context, clientID, token string) (string, string, error) {
	t := s.p.store.OAuthGet(opRefreshKind, digest(token))
	if t == nil || str(t["client_id"]) != clientID {
		return "", "", op.ErrInvalidRefreshToken
	}
	return str(t["sub"]), token, nil
}

// RevokeToken drops a refresh token with its access tokens, or one access
// token, when it belongs to the client asking.
func (s *opStorage) RevokeToken(_ context.Context, token, _, clientID string) *oidc.Error {
	s.p.store.Transaction(func(tx *Store) {
		if t := tx.OAuthGet(opRefreshKind, digest(token)); t != nil && str(t["client_id"]) == clientID {
			tx.OAuthPop(opRefreshKind, digest(token))
			tx.Exec("DELETE FROM oauth WHERE kind=? AND json_extract(data,'$.refresh')=?", opAccessKind, digest(token))
			return
		}
		if t := tx.OAuthGet(opAccessKind, digest(token)); t != nil && str(t["client_id"]) == clientID {
			tx.OAuthPop(opAccessKind, digest(token))
		}
	})
	return nil
}

type opSigningKey struct {
	key *rsa.PrivateKey
	id  string
}

func (k opSigningKey) SignatureAlgorithm() jose.SignatureAlgorithm { return jose.RS256 }
func (k opSigningKey) Key() any                                    { return k.key }
func (k opSigningKey) ID() string                                  { return k.id }

type opPublicKey struct {
	key *rsa.PublicKey
	id  string
}

func (k opPublicKey) ID() string                         { return k.id }
func (k opPublicKey) Algorithm() jose.SignatureAlgorithm { return jose.RS256 }
func (k opPublicKey) Use() string                        { return "sig" }
func (k opPublicKey) Key() any                           { return k.key }

func (s *opStorage) SigningKey(context.Context) (op.SigningKey, error) {
	k, id := s.p.signing()
	return opSigningKey{k, id}, nil
}

func (s *opStorage) SignatureAlgorithms(context.Context) ([]jose.SignatureAlgorithm, error) {
	return []jose.SignatureAlgorithm{jose.RS256}, nil
}

func (s *opStorage) KeySet(context.Context) ([]op.Key, error) {
	k, id := s.p.signing()
	return []op.Key{opPublicKey{&k.PublicKey, id}}, nil
}

// userinfo fills the claims the scopes allow, from the account.
func (s *opStorage) userinfo(info *oidc.UserInfo, sub string, scopes []string) error {
	a := accountGet(s.p.store, sub)
	if a == nil || a["state"] != accountActive {
		return errors.New("the account may not sign in")
	}
	info.Subject = sub
	for _, scope := range scopes {
		switch scope {
		case oidc.ScopeProfile:
			info.PreferredUsername = str(a["username"])
			info.Name = str(a["name"])
			if info.Name == "" {
				info.Name = str(a["username"])
			}
		case oidc.ScopeEmail:
			if e := str(a["email"]); e != "" {
				info.Email = e
				// An admin typed it; nothing confirmed it.
				info.EmailVerified = false
			}
		case scopeGroups:
			info.AppendClaims("groups", groupsOf(a))
		}
	}
	return nil
}

func (s *opStorage) SetUserinfoFromScopes(context.Context, *oidc.UserInfo, string, string, []string) error {
	return nil
}

func (s *opStorage) SetUserinfoFromRequest(_ context.Context, info *oidc.UserInfo, r op.IDTokenRequest, scopes []string) error {
	return s.userinfo(info, r.GetSubject(), scopes)
}

func (s *opStorage) SetUserinfoFromToken(_ context.Context, info *oidc.UserInfo, tokenID, sub, _ string) error {
	t := s.p.store.OAuthGet(opAccessKind, digest(tokenID))
	if t == nil || str(t["sub"]) != sub {
		return errors.New("the access token is not valid")
	}
	return s.userinfo(info, sub, stringList(t["scopes"]))
}

func (s *opStorage) SetIntrospectionFromToken(_ context.Context, r *oidc.IntrospectionResponse, tokenID, sub, clientID string) error {
	t := s.p.store.OAuthGet(opAccessKind, digest(tokenID))
	if t == nil || str(t["sub"]) != sub || !accountActiveSub(s.p.store, sub) {
		return errors.New("the access token is not valid")
	}
	// Only the client the token was issued to, or one in its audience, learns about it.
	if !slices.Contains(stringList(t["aud"]), clientID) && str(t["client_id"]) != clientID {
		return errors.New("the access token is not for this client")
	}
	var info oidc.UserInfo
	if err := s.userinfo(&info, sub, stringList(t["scopes"])); err != nil {
		return err
	}
	r.SetUserInfo(&info)
	r.Scope = stringList(t["scopes"])
	r.ClientID = str(t["client_id"])
	r.Audience = stringList(t["aud"])
	r.Expiration = oidc.FromTime(time.Unix(int64(integer(t["exp"])), 0))
	return nil
}

// GetPrivateClaimsFromScopes puts the groups in the ID token too, as
// clients that read only the ID token expect.
func (s *opStorage) GetPrivateClaimsFromScopes(_ context.Context, sub, _ string, scopes []string) (map[string]any, error) {
	if !slices.Contains(scopes, scopeGroups) {
		return nil, nil
	}
	a := accountGet(s.p.store, sub)
	if a == nil || a["state"] != accountActive {
		return nil, errors.New("the account may not sign in")
	}
	return map[string]any{"groups": groupsOf(a)}, nil
}

func (s *opStorage) GetKeyByIDAndClientID(context.Context, string, string) (*jose.JSONWebKey, error) {
	return nil, errors.New("JWT client authentication is not supported")
}

func (s *opStorage) ValidateJWTProfileScopes(context.Context, string, []string) ([]string, error) {
	return nil, errors.New("the JWT profile grant is not supported")
}

func accountActiveSub(s *Store, sub string) bool {
	a := accountGet(s, sub)
	return a != nil && a["state"] == accountActive
}

// Admin-registered clients.

var clientAuthMethods = []string{string(oidc.AuthMethodBasic), string(oidc.AuthMethodPost), string(oidc.AuthMethodNone)}

// redirectFault says what is wrong with a registered redirect URI, or "":
// a sentence that names it as {uri}.
func redirectFault(u string) string {
	p, err := url.Parse(u)
	switch {
	case err != nil || p.Host == "" || p.Fragment != "" || p.User != nil:
		return "{uri} is not an absolute URL without a fragment"
	case p.Scheme == "https":
		return ""
	case p.Scheme == "http" && (p.Hostname() == "localhost" || p.Hostname() == "127.0.0.1" || p.Hostname() == "::1"):
		return ""
	}
	return "{uri} uses https, or http on a loopback address"
}

func publicClient(c D) D {
	return D{"client_id": c["client_id"], "name": c["name"], "redirect_uris": c["redirect_uris"], "post_logout_redirect_uris": c["post_logout_redirect_uris"], "auth_method": c["auth_method"], "created_at": c["created_at"], "by": c["by"]}
}

var clientTools = []string{"client_list", "client_create", "client_delete"}

// clientTool runs a client tool on a site that is its own issuer.
func (e *Execution) clientTool(tool string, a, w D) D {
	e.requireAccounts()
	switch tool {
	case "client_list":
		out := []D{}
		for _, c := range e.S.SiteRows(opClientKind) {
			out = append(out, publicClient(c))
		}
		slices.SortFunc(out, func(x, y D) int { return strings.Compare(str(x["name"]), str(y["name"])) })
		return D{"clients": out, "issuer": strings.TrimRight(e.P.Config.Origin, "/") + "/accounts"}
	case "client_delete":
		id := str(a["client_id"])
		c := e.S.SiteGet(opClientKind, id)
		if c == nil {
			return D{"client_id": id, "changed": false}
		}
		if boolean(a["dry_run"]) {
			return D{"dry_run": true, "client": publicClient(c)}
		}
		e.S.Transaction(func(tx *Store) {
			tx.SiteRemove(opClientKind, id)
			tx.Exec("DELETE FROM oauth WHERE kind IN (?,?,?) AND json_extract(data,'$.client_id')=?", opAccessKind, opRefreshKind, opAuthKind, id)
		})
		return D{"client": publicClient(c), "changed": true}
	}
	name := strings.TrimSpace(str(a["name"]))
	if name == "" || len(name) > 64 {
		fail("invalid", "name is 1 to 64 characters", D{"recovery": "revise_request"})
	}
	method := str(a["auth_method"])
	if method == "" {
		method = string(oidc.AuthMethodBasic)
	}
	if !slices.Contains(clientAuthMethods, method) {
		fail("invalid", "auth_method is client_secret_basic, client_secret_post or none", D{"recovery": "revise_request"})
	}
	uris, logout := stringList(a["redirect_uris"]), stringList(a["post_logout_redirect_uris"])
	if len(uris) == 0 || len(uris) > 10 || len(logout) > 10 {
		fail("invalid", "Give 1 to 10 redirect_uris and at most 10 post_logout_redirect_uris", D{"recovery": "revise_request"})
	}
	for _, u := range append(slices.Clone(uris), logout...) {
		if f := redirectFault(u); f != "" {
			failSaying("invalid", "", f, D{"uri": u}, D{"recovery": "revise_request"})
		}
	}
	c := D{"client_id": "carrel-" + randomID()[:16], "name": name, "redirect_uris": uris, "post_logout_redirect_uris": logout, "auth_method": method, "created_at": time.Now().Unix(), "by": w["username"]}
	if boolean(a["dry_run"]) {
		return D{"dry_run": true, "client": publicClient(merge(c, D{"client_id": nil}))}
	}
	out := D{"client": publicClient(c), "issuer": strings.TrimRight(e.P.Config.Origin, "/") + "/accounts"}
	if method != string(oidc.AuthMethodNone) {
		secret := random(32)
		c["secret_sha256"] = digest(secret)
		out["client_secret"] = secret
		out["next_action"] = "Give the client its secret now: Carrel keeps only its digest and cannot show it again."
	}
	e.S.SitePut(opClientKind, str(c["client_id"]), c)
	return out
}
