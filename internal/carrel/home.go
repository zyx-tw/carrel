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
// t is the site's theme, nil for the default.
func page(w http.ResponseWriter, status int, t *theme, title, body string) {
	pageWith(w, status, t, title, body, "")
}

// pageWith is page with a script of the site's own, for the passkey pages
// (accounts.go). The script may call the site; nothing else may load.
func pageWith(w http.ResponseWriter, status int, t *theme, title, body, script string) {
	writePage(w, t, sitePage{Status: status, Title: title, Main: body, MainClass: "spotlight", Script: script})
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
	writePage(w, o.Theme, sitePage{Title: "Carrel", MainClass: "spotlight", Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="hero"><h1 class="headline">Carrel</h1><p class="subtitle">` + tagline + `</p></div>` +
			`<div class="actions">` + installMenu(o.Origin, true) + action + `</div>`})
}

// productHome is the main site's home: what Carrel is, how an agent uses it,
// and Install. who is the signed-in person, or nil.
func (o *OAuth) productHome(w http.ResponseWriter, status string, who D) {
	nav := productNav(who, "/")
	orgs := ""
	if o.Orgs != nil {
		orgs = o.Orgs()
	}
	note := ""
	if status != "" {
		note = `<p class="muted" role="status">` + status + `</p>`
	}
	writePage(w, o.Theme, sitePage{English: true, Title: "Carrel", Nav: nav, MainClass: "home", Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="first"><div class="hero"><h1 class="headline">Carrel</h1><p class="subtitle">` + tagline + `</p></div>` +
			`<div class="actions">` + installMenu(o.Origin, true) + `</div>` + note + `</div>` +
			`<div class="groups">` + howItWorks + orgs + `</div>`})
}

// statusPage says what happened and the way out (ui.zyx.tw status-page).
func (o *OAuth) statusPage(w http.ResponseWriter, status int, title, command, action string) {
	cmd := ""
	if command != "" {
		cmd = `<p class="cmd"><span aria-hidden="true">$ </span>` + html.EscapeString(command) + `</p>`
	}
	id := ""
	if v := w.Header().Get(requestIDHeader); v != "" && status >= 500 {
		id = `<p class="sub">Error ID ` + html.EscapeString(v) + `</p>`
	}
	page(w, status, o.Theme, title, `<div class="status-page"><div>`+cmd+`<h1 class="headline">`+html.EscapeString(title)+`</h1>`+id+`</div>`+action+`</div>`)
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
// /oauth/callback, which hands it to signedIn. next is the site's page the
// person was on, where signedIn sends them back (#1934).
func (o *OAuth) signIn(w http.ResponseWriter, r *http.Request) {
	state, cookie, verifier := random(32), random(32), random(48)
	o.Store.OAuthPut("state", state, D{"home": true, "verifier": verifier, "cookie": digest(cookie), "next": localPath(r.URL.Query().Get("next"))}, 600)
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
		// A member gets a session and lands back on the page they were on.
		o.startSession(w, r, tokens)
		next := localPath(str(txn["next"]))
		if next == "" {
			next = "/"
		}
		http.Redirect(w, r, next, 303)
	}
}

// sessionTurn is one exchange in the How it works session: the prompt, the
// tool the agent calls and its answer.
type sessionTurn struct{ Prompt, Tool, Input, Output, Reply string }

// session is How it works: one conversation with Carrel, the same turns as
// the agent-session demo on ui.zyx.tw.
var session = []sessionTurn{
	{"Start a small machine called sandbox", "carrel machine_create", `name: "sandbox", size: "small"`, "running: 2 vCPU, 4 GB, 20 GB", "sandbox is up, and your SSH key is on it."},
	{"Install nginx on it", "Bash", `ssh sandbox "sudo apt install -y nginx"`, "nginx 1.26 is active (running)", "nginx is serving on port 80."},
	{"Give it a public name", "carrel domain_create", `machine: "sandbox", sub: "demo", target_port: 80`, "https://demo.lab.example is ready", "It is live at https://demo.lab.example."},
	{"Take a snapshot before I change anything", "carrel snapshot_create", `machine: "sandbox", name: "before"`, "before saved", "Saved. Ask me to roll back to it any time."},
}

// howItWorks is the main site's How it works: the session in a terminal
// window (ui.zyx.tw agent-session). Without the script, or under reduced
// motion, it shows the whole session; home.js plays it turn by turn.
var howItWorks = func() string {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<section aria-labelledby="how"><h2 class="section-title" id="how"><span class="name">How it works</span></h2>`)
	b.WriteString(`<div class="session" data-session><span class="edge-label">claude</span><div class="log">`)
	for _, t := range session {
		fmt.Fprintf(&b, `<div class="turn" data-prompt="%s"><p class="muted prompt"><span aria-hidden="true">&gt; </span>%s</p>`, e(t.Prompt), e(t.Prompt))
		b.WriteString(`<p class="muted think" hidden><span class="blink" aria-hidden="true">* </span>Thinking…</p>`)
		fmt.Fprintf(&b, `<p class="call"><span aria-hidden="true">● </span>%s<span class="muted">(%s)</span></p>`, e(t.Tool), e(t.Input))
		b.WriteString(`<p class="muted run" hidden>Running…</p>`)
		fmt.Fprintf(&b, `<p class="muted out"><span aria-hidden="true">└ </span>%s</p>`, e(t.Output))
		fmt.Fprintf(&b, `<p class="reply"><span aria-hidden="true">● </span>%s</p></div>`, e(t.Reply))
	}
	b.WriteString(`</div><p class="input"><span class="muted" aria-hidden="true">&gt; </span><span class="typed"></span><span class="blink" aria-hidden="true">█</span></p></div></section>`)
	return b.String()
}()

// localPath is path when it is a page of this site ("/m/box?tenant=x"), or
// "". Anything a browser could read as another site ("//evil", "/\\evil",
// "https://evil") is refused, so a link to /signin?next= cannot send a
// person elsewhere after they sign in.
func localPath(path string) string {
	if len(path) > 2048 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\\x00\r\n\t") {
		return ""
	}
	u, err := url.Parse(path)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return ""
	}
	return path
}

// signInFrom is the sign-in address that comes back to r's page.
func signInFrom(r *http.Request) string {
	next := localPath(r.URL.RequestURI())
	if next == "" || next == "/" {
		return "/signin"
	}
	return "/signin?" + url.Values{"next": {next}}.Encode()
}
