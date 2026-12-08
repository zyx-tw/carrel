package carrel

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// page writes one of the site's signed-out pages, centered in the column.
// organization is the text label in the trail (Config.OrganizationName).
func page(w http.ResponseWriter, status int, organization, title, body string) {
	pageWith(w, status, organization, title, body, "")
}

// pageWith is page with a script of the site's own, for the passkey pages
// (accounts.go). The script may call the site; nothing else may load.
func pageWith(w http.ResponseWriter, status int, organization, title, body, script string) {
	writePage(w, organization, sitePage{Status: status, Title: title, Main: body, MainClass: "spotlight", Script: script})
}

// tagline says what Carrel is, under its name.
const tagline = "Carrel lends lab machines to your AI agent."

// home is the page at / with no session. An organization's site shows its
// name, Install and Sign in in the middle of the page; the main site is the
// product page (productHome). status, when set, replaces Sign in after a
// sign-in.
func (o *OAuth) home(w http.ResponseWriter, status string) {
	if o.Product {
		o.productHome(w, status, nil)
		return
	}
	action := `<a class="btn outline" href="/signin">Sign in</a>`
	if status != "" {
		action = `<p class="muted" role="status">` + status + `</p>`
	}
	writePage(w, o.Organization, sitePage{Title: "Carrel", MainClass: "spotlight", Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="hero"><h1 class="headline">Carrel</h1><p class="subtitle">` + tagline + `</p></div>` +
			`<div class="actions">` + installMenu(o.Origin, true) + action + `</div>`})
}

// productHome is the main site's home: what Carrel is, how an agent uses it,
// and Install. who is the signed-in person, or nil.
func (o *OAuth) productHome(w http.ResponseWriter, status string, who D) {
	nav := navLink("/signin", "Sign in", false)
	if who != nil {
		nav = ""
		if boolean(who["admin"]) {
			nav = navLink("/admin", "Admin", false)
		}
		nav += signOutLink
	}
	note := ""
	if status != "" {
		note = `<p class="muted" role="status">` + status + `</p>`
	}
	steps := []string{
		"Add Carrel to your agent with Install. It signs you in once.",
		"Ask for a machine in your own words. The agent picks the size and starts it.",
		"Work on it over SSH, publish a port or a name, and take snapshots.",
		"Give it back when you are done. Your lab's quota decides how much you hold.",
	}
	var how strings.Builder
	for i, s := range steps {
		fmt.Fprintf(&how, `<li class="row"><span class="n num">%d</span><span class="grow">%s</span></li>`, i+1, s)
	}
	writePage(w, "", sitePage{Title: "Carrel", Nav: nav, Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="hero"><h1 class="headline">Carrel</h1><p class="subtitle">` + tagline + `</p></div>` +
			`<div class="groups">` +
			`<section aria-labelledby="install"><h2 class="section-title" id="install"><span class="name">Install</span></h2><div class="actions">` + installMenu(o.Origin, true) + `</div>` + note + `</section>` +
			`<section aria-labelledby="how"><h2 class="section-title" id="how"><span class="name">How it works</span></h2><ol class="rows steps">` + how.String() + `</ol></section>` +
			`</div>`})
}

// statusPage says what happened and the way out (ui.zyx.tw status-page).
func (o *OAuth) statusPage(w http.ResponseWriter, status int, title, command, action string) {
	cmd := ""
	if command != "" {
		cmd = `<p class="cmd"><span aria-hidden="true">$ </span>` + html.EscapeString(command) + `</p>`
	}
	page(w, status, o.Organization, title, `<div class="status-page"><div>`+cmd+`<h1 class="headline">`+html.EscapeString(title)+`</h1></div>`+action+`</div>`)
}

// notFound is the page for any path the site does not serve.
func (o *OAuth) notFound(w http.ResponseWriter) {
	o.statusPage(w, 404, "Not found", "", `<a class="btn outline" href="/">Go home</a>`)
}

// signInFailed is the page for a sign-in that did not finish, with a way to
// start again.
func (o *OAuth) signInFailed(w http.ResponseWriter, status int) {
	o.statusPage(w, status, "Sign-in failed", "", `<a class="btn default" href="/signin">Try again</a>`)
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
