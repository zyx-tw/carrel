package carrel

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// homeStyle adds the home page's parts to the consent page's look.
const homeStyle = consentStyle + `
header { top: 1rem; left: 1rem; }
main { align-items: flex-start; padding: 6rem 1.5rem; }
section { width: 100%; max-width: 40rem; display: flex; flex-direction: column; align-items: flex-start; gap: 1.5rem; }
section > div { display: flex; flex-direction: column; gap: .25rem; }
p { color: var(--muted-foreground); }
pre { width: 100%; padding: .75rem 1rem; border: 1px solid var(--border); border-radius: 1rem; background: var(--muted);
  font: .875rem/1.5rem ui-monospace, SFMono-Regular, Menlo, monospace; text-align: left; white-space: pre-wrap; overflow-wrap: anywhere; user-select: all; }
a.button { display: inline-flex; align-items: center; height: 2.5rem; padding: 0 1rem; border-radius: 1rem; background: var(--primary);
  color: var(--primary-foreground); font-weight: 500; text-decoration: none; }
a.button:hover { background: color-mix(in oklch, var(--primary) 90%, transparent); }
a.button:focus-visible { outline: none; box-shadow: 0 0 0 3px color-mix(in oklch, var(--ring) 50%, transparent); }
form[data-step] { max-width: 24rem; align-items: stretch; gap: .75rem; text-align: left; }
label { font-weight: 500; }
input { height: 2.5rem; padding: 0 .75rem; border: 1px solid var(--border); border-radius: .75rem; background: var(--background);
  color: var(--foreground); font: inherit; }
input:focus-visible { outline: none; box-shadow: 0 0 0 3px color-mix(in oklch, var(--ring) 50%, transparent); }
p[role=status]:empty { display: none; }
section > a:not(.button) { display: inline-block; padding: .5rem 0; margin: -.5rem 0; color: var(--muted-foreground); }
`

// page writes one of the site's own pages: the header names the organization
// (Config.OrganizationName) before Carrel, as on the consent page.
func page(w http.ResponseWriter, status int, organization, title, body string) {
	pageWith(w, status, organization, title, body, "")
}

// pageWith is page with a script of the site's own, for the passkey pages
// (accounts.go). The script may call the site; nothing else may load.
func pageWith(w http.ResponseWriter, status int, organization, title, body, script string) {
	sum := sha256.Sum256([]byte(homeStyle))
	csp := "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; font-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'"
	head := ""
	if script != "" {
		csp += "; script-src 'self'; connect-src 'self'"
		head = `<script type="module" src="` + html.EscapeString(script) + `"></script>`
	}
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	header := "<span>Carrel</span>"
	if organization != "" {
		header = "<span>" + html.EscapeString(organization) + `</span><span aria-hidden="true">/</span><span>Carrel</span>`
	}
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title><style>%s</style>%s</head><body><header>%s</header><main><section>%s</section></main></body></html>`,
		html.EscapeString(title), homeStyle, head, header, body)
}

// home is the page at /: what Carrel is, how an agent connects, and a
// sign-in that tells the person whether they may use this site. status, when
// set, replaces the sign-in button after a sign-in.
func (o *OAuth) home(w http.ResponseWriter, status string) {
	action := `<a class="button" href="/signin">Sign in</a>`
	if status != "" {
		action = "<p>" + status + "</p>"
	}
	page(w, 200, o.Organization, "Carrel", `<div><h1>Carrel</h1><p>Carrel lends lab machines to your AI agent.</p></div>`+
		`<pre aria-label="Add Carrel to Claude Code">claude mcp add --transport http carrel `+html.EscapeString(strings.TrimRight(o.Origin, "/"))+`/mcp</pre>`+action)
}

// notFound is the page for any path the site does not serve.
func (o *OAuth) notFound(w http.ResponseWriter) {
	page(w, 404, o.Organization, "Not found", `<div><h1>Not found</h1><p>There is no page at this address.</p></div><a class="button" href="/">Home</a>`)
}

// signInFailed is the page for a sign-in that did not finish, in the
// site's look, with a way to start again.
func (o *OAuth) signInFailed(w http.ResponseWriter, status int) {
	page(w, status, o.Organization, "Sign-in failed", `<div><h1>Sign-in failed</h1><p>The sign-in did not finish. Try again.</p></div><a class="button" href="/signin">Try again</a>`)
}

// signIn sends the browser to the issuer. The callback comes back through
// /oauth/callback, which hands it to signedIn.
func (o *OAuth) signIn(w http.ResponseWriter, r *http.Request) {
	state, cookie, verifier := random(32), random(32), random(48)
	o.Store.OAuthPut("state", state, D{"home": true, "verifier": verifier, "cookie": digest(cookie)}, 600)
	params := url.Values{"client_id": {o.ClientID}, "redirect_uri": {o.Origin + "/oauth/callback"}, "response_type": {"code"}, "scope": {strings.Join(scopes, " ")}, "state": {state}, "code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"}}
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: cookie, MaxAge: 600, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
	http.Redirect(w, r, o.authorizeURL(params), 302)
}

// signedIn exchanges the code. A member gets a session (web_session.go) and
// the site's pages; anyone else sees on the home page why not. The tokens are
// never shown.
func (o *OAuth) signedIn(w http.ResponseWriter, r *http.Request, txn D, code string) {
	body := url.Values{"client_id": {o.ClientID}, "grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {str(txn["verifier"])}, "redirect_uri": {o.Origin + "/oauth/callback"}}
	tokens, status, err := o.upstream(r.Context(), "token_endpoint", body)
	access, _ := tokens["access_token"].(string)
	if err != nil || status != 200 || access == "" {
		refusedExchange("authorization_code", tokens, status, err)
		o.home(w, "Sign-in failed. Try again.")
		return
	}
	_, err = o.Verifier.Verify(r.Context(), access)
	switch {
	case errors.Is(err, errNoMembership):
		o.home(w, "Signed in. An admin has to approve your account before you can use this site.")
	case err != nil:
		o.home(w, "Sign-in failed. Try again.")
	default:
		// A member gets a session and lands on the site's own pages.
		o.startSession(w, r, tokens)
		http.Redirect(w, r, "/", 303)
	}
}
