package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// A site with no issuer signs people in itself: Carrel accounts with
// passkeys. Carrel is then its own issuer at <origin>/accounts. The OAuth
// flows (the home page, an agent's authorization, the console) run as they
// do with an external issuer; only three steps go here instead of over HTTP:
// the sign-in page (authorizeURL), the token endpoint (upstream) and the
// token check (localVerifier). A site with an issuer never reaches this file.
//
// Accounts live in the site table, so the schema does not change:
//
//	site(account, <sub>)            the account: username, state, admin, passkeys
//	site(account_name, <username>)  the name, kept for good so nobody reuses it
//
// Tokens are opaque and stored, so each check reads the account: revoking
// one (account_revoke) ends its web session and its agents' tokens at their next call.

const (
	accountKind      = "account"
	accountNameKind  = "account_name"
	localAccessTTL   = 900
	localRefreshTTL  = 30 * 24 * 3600
	accountInviteTTL = 48 * 3600
	// maxPendingAccounts bounds sign-ups waiting for an admin.
	maxPendingAccounts = 20
	// pendingAccountTTL is how long a sign-up waits for an admin before it
	// is dropped and its name is free again; one address holds at most one
	// waiting sign-up (#1554).
	pendingAccountTTL = 24 * 3600
)

// Account states. invited has no passkey yet; pending signed up and waits
// for an admin; revoked may not sign in; rejected keeps the name taken.
const (
	accountInvited  = "invited"
	accountPending  = "pending"
	accountActive   = "active"
	accountRevoked  = "revoked"
	accountRejected = "rejected"
)

// account is a stored account as webauthn sees it.
type account struct{ D }

func (a account) WebAuthnID() []byte          { return []byte(str(a.D["sub"])) }
func (a account) WebAuthnName() string        { return str(a.D["username"]) }
func (a account) WebAuthnDisplayName() string { return str(a.D["username"]) }
func (a account) WebAuthnCredentials() []webauthn.Credential {
	var creds []webauthn.Credential
	_ = json.Unmarshal([]byte(str(a.D["passkeys"])), &creds)
	return creds
}

func (a account) setCredentials(creds []webauthn.Credential) {
	b, err := json.Marshal(creds)
	must(err)
	a.D["passkeys"] = string(b)
}

// publicAccount is an account without its passkeys.
func publicAccount(a D) D {
	return D{"sub": a["sub"], "username": a["username"], "name": a["name"], "email": a["email"], "state": a["state"], "admin": boolean(a["admin"]), "password": str(a["password"]) != "", "groups": groupsOf(a), "root": a["username"] == rootAccount, "created_at": a["created_at"]}
}

func accountGet(s *Store, sub string) D {
	if sub == "" {
		return nil
	}
	return s.SiteGet(accountKind, sub)
}

func accountByName(s *Store, name string) D {
	n := s.SiteGet(accountNameKind, name)
	if n == nil {
		return nil
	}
	return accountGet(s, str(n["sub"]))
}

// accountsOpen says whether the site takes sign-ins: an active admin exists.
// Until the first invitation is redeemed the site has no sign-in and no
// sign-up, as before accounts existed.
func accountsOpen(s *Store) bool {
	for _, a := range s.SiteRows(accountKind) {
		if a["state"] == accountActive && boolean(a["admin"]) {
			return true
		}
	}
	return false
}

// expirePending drops sign-ups no admin approved within pendingAccountTTL,
// with their names, so the people behind them may sign up again.
func expirePending(tx *Store) {
	for _, a := range tx.SiteRows(accountKind) {
		if a["state"] == accountPending && time.Now().Unix()-int64(integer(a["created_at"])) > pendingAccountTTL {
			tx.SiteRemove(accountKind, str(a["sub"]))
			tx.SiteRemove(accountNameKind, str(a["username"]))
		}
	}
}

func countAccounts(s *Store, state string) int {
	n := 0
	for _, a := range s.SiteRows(accountKind) {
		if a["state"] == state {
			n++
		}
	}
	return n
}

// newAccount stores a fresh account. The caller holds a transaction.
func newAccount(tx *Store, sub, name, state string, admin bool) account {
	if !portalUsername.MatchString(name) {
		fail("invalid", "A username is 1 to 64 lower-case letters, digits, dots, dashes or underscores, starting with a letter or digit", D{"recovery": "revise_request"})
	}
	if tx.SiteGet(accountNameKind, name) != nil || name == rootAccount {
		fail("conflict", "That username is taken", D{"recovery": "revise_request"})
	}
	if sub == "" {
		sub = "acct-" + random(16)
	}
	a := account{D{"sub": sub, "username": name, "state": state, "admin": admin, "created_at": time.Now().Unix(), "passkeys": "[]"}}
	tx.SitePut(accountNameKind, name, D{"sub": a.D["sub"]})
	tx.SitePut(accountKind, str(a.D["sub"]), a.D)
	return a
}

// endAccountTokens drops every token of an account and its pending
// invitations: after a revoke, or when a new passkey replaces the old.
func endAccountTokens(tx *Store, sub string) {
	tx.Exec("DELETE FROM oauth WHERE kind IN ('local_access','local_refresh','local_code','account_invite','op_access','op_refresh','op_session','op_consent') AND json_extract(data,'$.sub')=?", sub)
}

// inviteAccount gives an account a one-time link to set up a passkey,
// creating the account when the name is new. A new link replaces the old one
// and, once used, the passkeys the account had.
func inviteAccount(tx *Store, origin, name string, admin bool) D {
	a := accountByName(tx, name)
	if a == nil {
		a = newAccount(tx, "", name, accountInvited, admin).D
	} else if a["state"] == accountPending {
		// A sign-up nobody approved yet may be anyone's: the invite takes the
		// name over, and the sign-up's passkey goes (review of 2026-12-07).
		a["state"] = accountInvited
		a["passkeys"] = "[]"
		delete(a, "signup_from")
		tx.SitePut(accountKind, str(a["sub"]), a)
	}
	tx.Exec("DELETE FROM oauth WHERE kind='account_invite' AND json_extract(data,'$.sub')=?", a["sub"])
	token := random(32)
	// An existing account becomes an admin only when the link is used, so the
	// old passkey and its tokens never hold admin.
	tx.OAuthPut("account_invite", digest(token), D{"sub": a["sub"], "admin": admin}, accountInviteTTL)
	return D{"account": publicAccount(a), "invite_url": origin + "/accounts/invite#" + token, "expires_in": accountInviteTTL}
}

// InviteAccount is carrel -invite-account: the way to the first admin, and
// back in when the last admin lost their passkey.
func InviteAccount(store *Store, cfg Config, name string, admin bool) (result D, err error) {
	if cfg.Issuer != "" {
		return nil, errors.New("this site signs people in with its issuer; add them there")
	}
	defer func() {
		if r := recover(); r != nil {
			if f, ok := r.(Failure); ok {
				err = errors.New(str(obj(f.Result["error"])["message"]))
				return
			}
			panic(r)
		}
	}()
	store.Transaction(func(tx *Store) { result = inviteAccount(tx, strings.TrimRight(cfg.Origin, "/"), name, admin) })
	return result, nil
}

// rootAccount is the site's own account (#1627): the install makes it with
// the root password, an admin for good. No tool or page revokes it, invites
// it anew or takes it out of admins; only the control plane host sets its
// password (carrel -root-password). Nobody else may take the name.
const rootAccount = "root"

// SetRootPassword is carrel -root-password: it makes the root account, or
// gives it a new password, active and an admin. secret is a password, or with
// hashed the root password's SHA-crypt hash ($6$ or $5$) from the install.
// A new password ends the account's sessions and tokens.
func SetRootPassword(store *Store, cfg Config, secret string, hashed bool) (result D, err error) {
	if cfg.Issuer != "" {
		return nil, errors.New("this site signs people in with its issuer, which has no root account")
	}
	hash := secret
	if hashed {
		if !isShaCrypt(secret) {
			return nil, errors.New("the hash is a SHA-crypt string, $6$ or $5$, as openssl passwd -6 makes")
		}
	} else {
		if f := passwordFault(secret); f != "" {
			return nil, errors.New(f)
		}
		hash = hashPassword(secret)
	}
	store.Transaction(func(tx *Store) {
		a := accountByName(tx, rootAccount)
		if a == nil {
			a = D{"sub": "acct-" + random(16), "username": rootAccount, "created_at": time.Now().Unix(), "passkeys": "[]"}
			tx.SitePut(accountNameKind, rootAccount, D{"sub": a["sub"]})
		} else if !boolean(a["root"]) {
			// An account named root from before the name was kept may be
			// anyone's: what its holder gave it goes.
			for _, k := range []string{"signup_from", "groups", "name", "email"} {
				delete(a, k)
			}
		}
		// The password is root's only way in: a passkey has no owner to vouch for it.
		a["passkeys"], a["root"] = "[]", true
		endAccountTokens(tx, str(a["sub"]))
		a["password"], a["state"], a["admin"] = hash, accountActive, true
		tx.SitePut(accountKind, str(a["sub"]), a)
		result = D{"account": publicAccount(a)}
	})
	return result, nil
}

// localIssuer is Carrel as its own issuer.
type localIssuer struct {
	store        *Store
	trustedProxy string
	origin       string
	issuer       string
	clientID     string
	organization string
	wa           *webauthn.WebAuthn
	// provider is Carrel Auth's OpenID Provider (provider.go); its requests
	// sign in on the same page.
	provider *authProvider
}

func newLocalIssuer(store *Store, origin, clientID, organization, trustedProxy string) *localIssuer {
	u, err := url.Parse(origin)
	must(err)
	wa, err := webauthn.New(&webauthn.Config{RPID: u.Hostname(), RPDisplayName: "Carrel", RPOrigins: []string{origin}})
	must(err)
	return &localIssuer{store: store, trustedProxy: trustedProxy, origin: origin, issuer: origin + "/accounts", clientID: clientID, organization: organization, wa: wa}
}

// endpoint answers what upstream would send to an external issuer.
func (l *localIssuer) endpoint(name string, v url.Values) (D, int) {
	switch name {
	case "token_endpoint":
		return l.token(v)
	case "revocation_endpoint":
		l.store.Exec("DELETE FROM oauth WHERE kind IN ('local_access','local_refresh') AND id=?", digest(v.Get("token")))
		return D{}, 200
	}
	return D{"error": "invalid_request"}, 400
}

func (l *localIssuer) token(v url.Values) (D, int) {
	refused := D{"error": "invalid_grant"}
	if v.Get("client_id") != l.clientID {
		return D{"error": "invalid_client"}, 401
	}
	var sub string
	switch v.Get("grant_type") {
	case "authorization_code":
		c := l.store.OAuthPop("local_code", digest(v.Get("code")))
		if c == nil || v.Get("redirect_uri") != str(c["redirect"]) || !secureEqual(challenge(v.Get("code_verifier")), str(c["challenge"])) {
			return refused, 400
		}
		sub = str(c["sub"])
	case "refresh_token":
		r := l.store.OAuthPop("local_refresh", digest(v.Get("refresh_token")))
		if r == nil {
			return refused, 400
		}
		sub = str(r["sub"])
	default:
		return D{"error": "unsupported_grant_type"}, 400
	}
	if a := accountGet(l.store, sub); a == nil || a["state"] != accountActive {
		return refused, 400
	}
	access, refresh := random(32), random(32)
	exp := time.Now().Unix() + localAccessTTL
	l.store.Transaction(func(tx *Store) {
		tx.OAuthPut("local_access", digest(access), D{"sub": sub, "exp": exp}, localAccessTTL)
		tx.OAuthPut("local_refresh", digest(refresh), D{"sub": sub}, localRefreshTTL)
	})
	return D{"access_token": access, "token_type": "Bearer", "expires_in": localAccessTTL, "refresh_token": refresh, "refresh_expires_in": localRefreshTTL, "scope": "openid profile"}, 200
}

// localVerifier checks a token Carrel issued, and the account behind it.
type localVerifier struct {
	store *Store
	// provider issues the tokens MCP clients get from Carrel Auth (#1615).
	provider *authProvider
}

func (v localVerifier) Verify(_ context.Context, token string) (D, error) {
	t := v.store.OAuthGet("local_access", digest(token))
	if t == nil && v.provider != nil {
		t = v.provider.carrelToken(token)
	}
	if t == nil {
		return nil, errors.New("unknown token")
	}
	a := accountGet(v.store, str(t["sub"]))
	if a == nil || a["state"] != accountActive {
		return nil, errNoMembership
	}
	return D{"sub": a["sub"], "username": a["username"], "admin": boolean(a["admin"]), "projects": accountProjects(v.store, a), "exp": int64(integer(t["exp"]))}, nil
}

// routes serves the sign-in, sign-up and invitation pages and their
// passkey steps.
func (l *localIssuer) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /accounts/signin", l.signinPage)
	mux.HandleFunc("POST /accounts/signin", l.signinPost)
	mux.HandleFunc("GET /accounts/signup", l.signupPage)
	mux.HandleFunc("POST /accounts/signup", l.json(l.signup))
	// The token is in the fragment, which no request carries: the page
	// posts it, so access logs and Referer never hold it (#1554).
	mux.HandleFunc("GET /accounts/invite", l.invitePage)
	mux.HandleFunc("POST /accounts/invite", l.json(l.invite))
	// Links made before the fragment move there.
	mux.HandleFunc("GET /accounts/invite/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, "/accounts/invite#"+url.PathEscape(r.PathValue("token")), 303)
	})
}

// json runs a passkey step: a same-origin JSON request, answered in JSON.
// A step fails with a message the page shows.
func (l *localIssuer) json(step func(r *http.Request, body D) D) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r, l.origin) || r.Header.Get("Content-Type") != "application/json" {
			jsonResponse(w, 403, D{"error": "forbidden"})
			return
		}
		var body D
		data, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || json.Unmarshal(data, &body) != nil {
			jsonResponse(w, 400, D{"message": "The request was not understood. Reload the page."})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		var out D
		if p := attemptLogged("account_step", func() { out = step(r, body) }); p != nil {
			msg := "Something went wrong. Reload the page and try again."
			if f, ok := p.(Failure); ok {
				msg = str(obj(f.Result["error"])["message"])
			}
			jsonResponse(w, 400, D{"message": msg})
			return
		}
		if id := str(out["_session"]); id != "" {
			setProviderSession(w, id)
			delete(out, "_session")
		}
		jsonResponse(w, 200, out)
	}
}

// ceremony keeps a passkey step's state between its two requests.
func (l *localIssuer) ceremony(session *webauthn.SessionData, extra D) string {
	b, err := json.Marshal(session)
	must(err)
	id := random(32)
	l.store.OAuthPut("passkey", digest(id), merge(extra, D{"session": string(b)}), 300)
	return id
}

func (l *localIssuer) takeCeremony(id string) (D, webauthn.SessionData) {
	c := l.store.OAuthPop("passkey", digest(id))
	var session webauthn.SessionData
	if c == nil || json.Unmarshal([]byte(str(c["session"])), &session) != nil {
		fail("expired", "This step took too long. Try again.")
	}
	return c, session
}

func credentialBytes(body D) []byte {
	b, err := json.Marshal(body["credential"])
	must(err)
	return b
}

// authorization is the request a client sent to /accounts/signin. Only
// Carrel's own callback may receive a code.
func (l *localIssuer) authorization(q url.Values) (D, bool) {
	if id := q.Get("request"); id != "" && l.provider != nil {
		if a := l.provider.authRequest(id); a != nil && !a.Done() {
			return D{"request": id}, true
		}
		return nil, false
	}
	if q.Get("client_id") != l.clientID || q.Get("redirect_uri") != l.origin+"/oauth/callback" || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || !matches(`^[A-Za-z0-9_-]{43}$`, q.Get("code_challenge")) || q.Get("state") == "" || len(q.Get("state")) > 4096 {
		return nil, false
	}
	return D{"redirect": q.Get("redirect_uri"), "state": q.Get("state"), "challenge": q.Get("code_challenge")}, true
}

func (l *localIssuer) signinPage(w http.ResponseWriter, r *http.Request) {
	txn, ok := l.authorization(r.URL.Query())
	if a := l.provider.authRequest(str(txn["request"])); ok && a != nil {
		if !l.provider.bound(r, a) {
			ok = false
		}
	}
	if a := l.provider.authRequest(str(txn["request"])); ok && a != nil {
		// A browser that signed in here already goes straight back.
		if next, done := l.provider.resume(w, r, a); done {
			if next != "" {
				http.Redirect(w, r, next, 303)
			}
			return
		}
	}
	if !ok {
		accountPage(w, 400, l.organization, "Sign in", `<div class="hero"><h1 class="headline">Sign in</h1><p class="subtitle">This sign-in link is not valid. Start again from the home page.</p></div><a class="btn outline" href="/">Go home</a>`)
		return
	}
	if !accountsOpen(l.store) {
		accountPage(w, 200, l.organization, "Sign in", `<div class="hero"><h1 class="headline">Sign in</h1><p class="subtitle">This site has no accounts yet. Its admin creates the first one on the server.</p></div>`)
		return
	}
	if a := l.provider.authRequest(str(txn["request"])); a != nil {
		// Signed in, but this client needs the person's yes first.
		if s := l.provider.reusable(r, a); s != nil {
			l.consentPage(w, r, a, s)
			return
		}
	}
	l.signinForm(w, r, 200, "")
}

// consentPage asks a signed-in person to let a client an admin did not
// register sign them in. The page names the client and where it returns.
func (l *localIssuer) consentPage(w http.ResponseWriter, r *http.Request, a *opAuthRequest, s D) {
	name, where := l.provider.clientLine(r.Context(), a)
	who := str(accountGet(l.store, str(s["sub"]))["username"])
	accountPage(w, 200, l.organization, "Sign in", `<div class="hero"><h1 class="headline">Sign in to `+html.EscapeString(name)+`</h1>`+
		`<p class="subtitle">It returns to `+html.EscapeString(where)+` and acts as `+html.EscapeString(who)+`.</p></div>`+
		`<form method="post"><input type="hidden" name="consent" value="1"><button class="btn default">Continue</button></form>`)
}

// signinForm is the sign-in page with message in its status line.
func (l *localIssuer) signinForm(w http.ResponseWriter, r *http.Request, status int, message string) {
	// A client an admin did not register is named, with where it returns:
	// signing in is the person's yes to it.
	head := `<div class="hero"><h1 class="headline">Sign in</h1></div>`
	if txn, ok := l.authorization(r.URL.Query()); ok {
		if a := l.provider.authRequest(str(txn["request"])); a != nil {
			if name, where := l.provider.clientLine(r.Context(), a); name != "" {
				head = `<div class="hero"><h1 class="headline">Sign in to ` + html.EscapeString(name) + `</h1><p class="subtitle">It returns to ` + html.EscapeString(where) + `.</p></div>`
			}
		}
	}
	// The form posts to this address, with its query, also without script.
	accountPage(w, status, l.organization, "Sign in", head+
		`<form data-step="password" method="post"><label for="username">Username</label>`+
		`<span class="field"><input id="username" name="username" required maxlength="64" autocomplete="username" autocapitalize="none" spellcheck="false"></span>`+
		`<label for="password">Password</label><span class="field"><input id="password" name="password" type="password" required maxlength="256" autocomplete="current-password"></span>`+
		`<button class="btn default">Sign in</button></form>`+
		`<div class="actions"><button class="btn outline" data-step="signin">Sign in with a passkey</button>`+
		`<a class="btn ghost" href="/accounts/signup">Sign up</a></div><p class="muted" role="status">`+html.EscapeString(message)+`</p>`)
}

// signinPost takes a sign-in step as JSON from the page's script, or the
// password form as a plain form post from a browser without it.
func (l *localIssuer) signinPost(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		l.json(l.signin)(w, r)
		return
	}
	if !sameOrigin(r, l.origin) {
		jsonResponse(w, 403, D{"error": "forbidden"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if r.ParseForm() != nil {
		l.signinForm(w, r, 400, "The request was not understood. Reload the page.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var out D
	body := D{"query": r.URL.RawQuery, "username": r.PostForm.Get("username"), "password": r.PostForm.Get("password")}
	if r.PostForm.Get("consent") == "1" {
		body = D{"query": r.URL.RawQuery, "consent": true}
	}
	if p := attemptLogged("account_step", func() { out = l.signin(r, body) }); p != nil {
		msg := "Something went wrong. Reload the page and try again."
		if f, ok := p.(Failure); ok {
			msg = str(obj(f.Result["error"])["message"])
		}
		l.signinForm(w, r, 400, msg)
		return
	}
	if id := str(out["_session"]); id != "" {
		setProviderSession(w, id)
	}
	http.Redirect(w, r, str(out["redirect"]), 303)
}

// signin is the passkey sign-in: options first, then the browser's answer,
// which earns a code for the client's callback.
func (l *localIssuer) signin(r *http.Request, body D) D {
	if boolean(body["consent"]) {
		return l.consented(r, body)
	}
	if body["password"] != nil {
		q, err := url.ParseQuery(str(body["query"]))
		txn, ok := l.authorization(q)
		if err != nil || !ok {
			fail("invalid", "This sign-in link is not valid. Start again from the home page.")
		}
		a := accountByName(l.store, strings.TrimSpace(str(body["username"])))
		hash := ""
		if a != nil {
			hash = str(a["password"])
		}
		// One answer for a wrong name and a wrong password, after the same work.
		if !checkPassword(hash, str(body["password"])) {
			fail("refused", "The username or password is wrong.")
		}
		// The install's crypt hash gives way to argon2id at the first sign-in.
		if isShaCrypt(hash) {
			upgraded := hashPassword(str(body["password"]))
			l.store.Transaction(func(tx *Store) {
				if b := accountGet(tx, str(a["sub"])); b != nil && b["password"] == hash {
					b["password"] = upgraded
					tx.SitePut(accountKind, str(b["sub"]), b)
				}
			})
		}
		return l.signedIn(r, account{a}, txn, "pwd")
	}
	if body["credential"] == nil {
		q, err := url.ParseQuery(str(body["query"]))
		txn, ok := l.authorization(q)
		if err != nil || !ok {
			fail("invalid", "This sign-in link is not valid. Start again from the home page.")
		}
		options, session, err := l.wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
		must(err)
		return D{"ceremony": l.ceremony(session, txn), "options": options}
	}
	txn, session := l.takeCeremony(str(body["ceremony"]))
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credentialBytes(body))
	if err != nil {
		fail("invalid", "The passkey answer was not understood. Try again.")
	}
	var found account
	_, cred, err := l.wa.ValidatePasskeyLogin(func(_, handle []byte) (webauthn.User, error) {
		a := accountGet(l.store, string(handle))
		if a == nil {
			return nil, errors.New("no such account")
		}
		found = account{a}
		return found, nil
	}, session, parsed)
	if err != nil {
		fail("refused", "That passkey is not for an account here.")
	}
	l.store.Transaction(func(tx *Store) {
		a := accountGet(tx, str(found.D["sub"]))
		if a == nil {
			fail("refused", "That passkey is not for an account here.")
		}
		creds := account{a}.WebAuthnCredentials()
		for i := range creds {
			if string(creds[i].ID) == string(cred.ID) {
				creds[i].Authenticator.SignCount = cred.Authenticator.SignCount
			}
		}
		account{a}.setCredentials(creds)
		tx.SitePut(accountKind, str(a["sub"]), a)
		found = account{a}
	})
	return l.signedIn(r, found, txn, "hwk")
}

// signedIn finishes a sign-in: a provider request goes back to its client
// with a session here, and Carrel's own sign-in gets a code.
// consented is the yes from the consent page, by a browser whose session
// may answer the request.
func (l *localIssuer) consented(r *http.Request, body D) D {
	q, err := url.ParseQuery(str(body["query"]))
	txn, ok := l.authorization(q)
	a := l.provider.authRequest(str(txn["request"]))
	if err != nil || !ok || a == nil || !l.provider.bound(r, a) {
		fail("invalid", "This sign-in link is not valid. Start again from the site you came from.")
	}
	s := l.provider.reusable(r, a)
	if s == nil {
		fail("expired", "Your sign-in ended. Start again from the site you came from.")
	}
	sub := str(s["sub"])
	l.store.Transaction(func(tx *Store) { l.provider.consent(tx, a, sub) })
	if !l.provider.complete(a.id, sub, int64(integer(s["auth_time"])), stringList(s["amr"])) {
		fail("expired", "This sign-in took too long. Start again from the site you came from.")
	}
	return D{"redirect": l.provider.callbackURL(r.Context(), a.id)}
}

func (l *localIssuer) signedIn(r *http.Request, found account, txn D, method string) D {
	switch found.D["state"] {
	case accountActive:
	case accountPending:
		fail("pending", "An admin has to approve your account before you can sign in.")
	default:
		fail("revoked", "This account may not sign in. Ask your admin.")
	}
	if id := str(txn["request"]); id != "" {
		// Only the browser that started the request signs in to it.
		if a := l.provider.authRequest(id); a == nil || !l.provider.bound(r, a) {
			fail("invalid", "This sign-in was started in another browser. Start again from the site you came from.")
		}
		now := time.Now().Unix()
		// amr values from RFC 8176: hwk for a passkey, pwd for a password.
		amr := []string{method}
		if !l.provider.complete(id, str(found.D["sub"]), now, amr) {
			fail("expired", "This sign-in took too long. Start again from the site you came from.")
		}
		// The page named a client an admin did not register: signing in there is the yes.
		if a := l.provider.authRequest(id); a != nil && l.provider.needsConsent(r.Context(), a, str(found.D["sub"])) {
			l.store.Transaction(func(tx *Store) { l.provider.consent(tx, a, str(found.D["sub"])) })
		}
		return D{"redirect": l.provider.callbackURL(r.Context(), id), "_session": l.provider.startSession(str(found.D["sub"]), now, amr)}
	}
	code := random(32)
	l.store.OAuthPut("local_code", digest(code), D{"sub": found.D["sub"], "redirect": txn["redirect"], "challenge": txn["challenge"]}, 60)
	return D{"redirect": str(txn["redirect"]) + "?" + url.Values{"code": {code}, "state": {str(txn["state"])}, "iss": {l.issuer}}.Encode()}
}

func (l *localIssuer) signupPage(w http.ResponseWriter, r *http.Request) {
	if !accountsOpen(l.store) {
		accountPage(w, 200, l.organization, "Sign up", `<div class="hero"><h1 class="headline">Sign up</h1><p class="subtitle">This site has no accounts yet. Its admin creates the first one on the server.</p></div>`)
		return
	}
	accountPage(w, 200, l.organization, "Sign up", `<div class="hero"><h1 class="headline">Sign up</h1></div><form data-step="signup"><label for="username">Username</label>`+
		`<span class="field"><input id="username" name="username" required maxlength="64" autocomplete="username" autocapitalize="none" spellcheck="false"></span>`+
		`<button class="btn default">Create passkey</button></form><p class="muted" role="status"></p>`)
}

// signup makes a pending account with a passkey. An admin approves it.
func (l *localIssuer) signup(r *http.Request, body D) D {
	if body["credential"] == nil {
		name := str(body["username"])
		if !accountsOpen(l.store) {
			fail("closed", "This site does not take sign-ups yet.")
		}
		if !portalUsername.MatchString(name) {
			fail("invalid", "Use lower-case letters, digits, dots, dashes or underscores.")
		}
		l.store.Transaction(expirePending)
		if l.store.SiteGet(accountNameKind, name) != nil || name == rootAccount {
			fail("conflict", "That username is taken.")
		}
		u := account{D{"sub": "acct-" + random(16), "username": name, "passkeys": "[]"}}
		return l.beginRegistration(u, D{"sub": u.D["sub"], "username": name})
	}
	c, session := l.takeCeremony(str(body["ceremony"]))
	u := account{D{"sub": c["sub"], "username": c["username"], "passkeys": "[]"}}
	cred := l.finishRegistration(u, session, body)
	from := digest("signup:" + clientIP(r, l.trustedProxy))
	l.store.Transaction(func(tx *Store) {
		expirePending(tx)
		if countAccounts(tx, accountPending) >= maxPendingAccounts {
			fail("busy", "Too many sign-ups are waiting for an admin. Try again later.")
		}
		for _, p := range tx.SiteRows(accountKind) {
			if p["state"] == accountPending && p["signup_from"] == from {
				fail("busy", "A sign-up from this address is already waiting for an admin. Try again once they answer it, or after a day.")
			}
		}
		// The passkey names the sub it was made for.
		a := newAccount(tx, str(c["sub"]), str(c["username"]), accountPending, false)
		a.D["signup_from"] = from
		a.setCredentials([]webauthn.Credential{*cred})
		tx.SitePut(accountKind, str(a.D["sub"]), a.D)
	})
	return D{"message": "Your account is waiting for an admin. Sign in once they approve it."}
}

// invitePage is the same page for every link: the token stays in the
// fragment until the button posts it.
func (l *localIssuer) invitePage(w http.ResponseWriter, r *http.Request) {
	accountPage(w, 200, l.organization, "Invitation", `<div class="hero"><h1 class="headline">Invitation</h1></div>`+
		`<div class="actions"><button class="btn default" data-step="invite">Create passkey</button></div>`+
		`<form data-step="invite-password" method="post"><label for="password">Or choose a password</label>`+
		`<span class="field"><input id="password" name="password" type="password" required minlength="12" maxlength="256" autocomplete="new-password"></span>`+
		`<button class="btn outline">Set password</button></form><p class="muted" role="status"></p>`)
}

func (l *localIssuer) invited(token string) D {
	i := l.store.OAuthGet("account_invite", digest(token))
	if i == nil {
		return nil
	}
	return accountGet(l.store, str(i["sub"]))
}

// invite sets up the passkey an invitation was for. It replaces any passkey
// the account had and activates it, unless an admin revoked it.
func (l *localIssuer) invite(r *http.Request, body D) D {
	token := str(body["token"])
	a := l.invited(token)
	if a == nil {
		fail("expired", "This link has expired or was used. Ask your admin for a new one.")
	}
	if body["password"] != nil {
		pw := str(body["password"])
		if f := passwordFault(pw); f != "" {
			fail("invalid", f)
		}
		hash := hashPassword(pw)
		l.store.Transaction(func(tx *Store) {
			i := tx.OAuthPop("account_invite", digest(token))
			a := accountGet(tx, str(a["sub"]))
			if i == nil || a == nil {
				fail("expired", "This link has expired or was used. Ask your admin for a new one.")
			}
			if boolean(i["admin"]) {
				a["admin"] = true
			}
			endAccountTokens(tx, str(a["sub"]))
			a["password"] = hash
			if a["state"] != accountRevoked {
				a["state"] = accountActive
			}
			tx.SitePut(accountKind, str(a["sub"]), a)
		})
		return D{"message": "Your password is set.", "next": "/signin"}
	}
	if body["credential"] == nil {
		u := account{D{"sub": a["sub"], "username": a["username"], "passkeys": "[]"}}
		return l.beginRegistration(u, D{"sub": a["sub"]})
	}
	c, session := l.takeCeremony(str(body["ceremony"]))
	if c["sub"] != a["sub"] {
		fail("expired", "This step took too long. Try again.")
	}
	cred := l.finishRegistration(account{D{"sub": a["sub"], "username": a["username"], "passkeys": "[]"}}, session, body)
	l.store.Transaction(func(tx *Store) {
		i := tx.OAuthPop("account_invite", digest(token))
		a := accountGet(tx, str(c["sub"]))
		if i == nil || a == nil {
			fail("expired", "This link has expired or was used. Ask your admin for a new one.")
		}
		if boolean(i["admin"]) {
			a["admin"] = true
		}
		endAccountTokens(tx, str(a["sub"]))
		account{a}.setCredentials([]webauthn.Credential{*cred})
		if a["state"] != accountRevoked {
			a["state"] = accountActive
		}
		tx.SitePut(accountKind, str(a["sub"]), a)
	})
	return D{"message": "Your passkey is ready.", "next": "/signin"}
}

func (l *localIssuer) beginRegistration(u account, extra D) D {
	options, session, err := l.wa.BeginRegistration(u,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{ResidentKey: protocol.ResidentKeyRequirementRequired, UserVerification: protocol.VerificationRequired}),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation))
	must(err)
	return D{"ceremony": l.ceremony(session, extra), "options": options}
}

func (l *localIssuer) finishRegistration(u account, session webauthn.SessionData, body D) *webauthn.Credential {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credentialBytes(body))
	if err != nil {
		fail("invalid", "The passkey answer was not understood. Try again.")
	}
	cred, err := l.wa.CreateCredential(u, session, parsed)
	if err != nil {
		fail("refused", "The passkey could not be checked. Try again.")
	}
	return cred
}

// accountPage is page with the passkey script.
func accountPage(w http.ResponseWriter, status int, organization, title, body string) {
	pageWith(w, status, organization, title, body, "/web/accounts.js?v="+webVersion)
}

// accountTools are the admin tools of Carrel accounts. A site with an issuer
// refuses them and names where people are added instead.
var accountTools = []string{"account_list", "account_create", "account_approve", "account_reject", "account_revoke"}

func (e *Execution) requireAccounts() {
	if e.P.Config.Issuer != "" {
		where := e.P.Config.Issuer
		if c := e.P.Config; c.KeycloakURL != "" && c.KeycloakRealm != "" {
			where = strings.TrimRight(c.KeycloakURL, "/") + "/admin/" + url.PathEscape(c.KeycloakRealm) + "/console/"
		}
		fail("unsupported", "This site signs people in with its issuer; add them to its groups there", D{"issuer_admin_url": where, "recovery": "use_issuer"})
	}
}

// accountTool runs an account tool. Each change but account_create is
// idempotent: asking for the state an account is in already succeeds.
func (e *Execution) accountTool(tool string, a, w D) D {
	e.requireAccounts()
	if tool == "account_list" {
		e.Transaction(func(tx *Execution) { expirePending(tx.S) })
		out := []D{}
		for _, acct := range e.S.SiteRows(accountKind) {
			out = append(out, publicAccount(acct))
		}
		slices.SortFunc(out, func(x, y D) int { return strings.Compare(str(x["username"]), str(y["username"])) })
		return D{"accounts": out}
	}
	name := str(a["username"])
	if name == rootAccount {
		fail("conflict", "root is the site's own account: no tool changes it. Its password is set on the control plane host with carrel -root-password", D{"recovery": "revise_request"})
	}
	if tool == "account_create" {
		if boolean(a["dry_run"]) {
			if acct := accountByName(e.S, name); acct != nil {
				return D{"dry_run": true, "account": publicAccount(acct), "replaces_passkeys": true}
			}
			return D{"dry_run": true, "account": D{"username": name, "state": accountInvited, "admin": boolean(a["admin"])}}
		}
		display, email := strings.TrimSpace(str(a["name"])), strings.TrimSpace(str(a["email"]))
		if len(display) > 128 || (email != "" && !matches(`^[^@\s]{1,64}@[^@\s]{1,255}$`, email)) {
			fail("invalid", "name is at most 128 characters and email is one address", D{"recovery": "revise_request"})
		}
		var out D
		e.S.Transaction(func(tx *Store) {
			out = inviteAccount(tx, strings.TrimRight(e.P.Config.Origin, "/"), name, boolean(a["admin"]))
			// The provider's profile and email claims (#1615).
			acct := accountByName(tx, name)
			if display != "" {
				acct["name"] = display
			}
			if email != "" {
				acct["email"] = email
			}
			tx.SitePut(accountKind, str(acct["sub"]), acct)
			out["account"] = publicAccount(acct)
		})
		return out
	}
	acct := accountByName(e.S, name)
	if acct == nil {
		fail("not_found", "No account has that username", D{"recovery": "use_account_list"})
	}
	// approve lets in a pending sign-up or a revoked account; one that never
	// set up a passkey goes back to waiting for its invitation.
	from, to := map[string][]string{
		"account_approve": {accountPending, accountRevoked},
		"account_reject":  {accountPending},
		"account_revoke":  {accountActive, accountInvited, accountPending},
	}[tool], map[string]string{"account_approve": accountActive, "account_reject": accountRejected, "account_revoke": accountRevoked}[tool]
	if tool == "account_approve" && acct["state"] == accountRevoked && len((account{acct}).WebAuthnCredentials()) == 0 {
		to = accountInvited
	}
	state := str(acct["state"])
	if state == to {
		return D{"account": publicAccount(acct), "changed": false}
	}
	if !slices.Contains(from, state) {
		fail("conflict", fmt.Sprintf("The account is %s, so %s does not apply", state, tool), D{"state": state, "recovery": "use_account_list"})
	}
	if tool == "account_revoke" && acct["sub"] == w["sub"] {
		fail("conflict", "You cannot revoke your own account", D{"recovery": "revise_request"})
	}
	if boolean(a["dry_run"]) {
		return D{"dry_run": true, "account": merge(publicAccount(acct), D{"state": to})}
	}
	e.S.Transaction(func(tx *Store) {
		acct = accountGet(tx, str(acct["sub"]))
		if acct == nil {
			fail("not_found", "No such account", D{"recovery": "use_account_list"})
		}
		acct["state"] = to
		tx.SitePut(accountKind, str(acct["sub"]), acct)
		if to == accountRevoked || to == accountRejected {
			endAccountTokens(tx, str(acct["sub"]))
		}
	})
	return D{"account": publicAccount(acct), "changed": true}
}
