package carrel

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// webFonts are the fonts the site's own pages load (the home, consent and
// console pages): Inter for Latin text and a Noto Sans TC subset for the
// consent page. They used to come from a separate site on the same origin;
// now every site serves them itself.
//
//go:embed web/fonts/*.woff2
var webFonts embed.FS

// serveFont answers GET /fonts/{name} from webFonts. A font never changes
// under its name, so browsers may keep it for a year.
func serveFont(w http.ResponseWriter, r *http.Request) {
	body, err := webFonts.ReadFile("web/fonts/" + r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}

// webAssets are the script and style of the site's own pages.
//
//go:embed web/app.js web/app.css web/accounts.js
var webAssets embed.FS

// webVersion changes with the assets' content, so a browser fetches a new
// build at once and keeps an unchanged one.
var webVersion = func() string {
	h := sha256.New()
	for _, name := range []string{"web/app.js", "web/app.css", "web/accounts.js"} {
		b, _ := webAssets.ReadFile(name)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

var webTypes = map[string]string{"app.js": "text/javascript; charset=utf-8", "app.css": "text/css; charset=utf-8", "accounts.js": "text/javascript; charset=utf-8"}

// serveWebAsset answers GET /web/{name}. The pages load the assets with a
// version query, so a new build is fetched at once.
func serveWebAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	body, err := webAssets.ReadFile("web/" + name)
	if err != nil || webTypes[name] == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", webTypes[name])
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}

// webCSP lets the pages load their own script, style and fonts and talk to
// their own origin, and nothing else.
const webCSP = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// webPage answers a page path: the signed-in pages for a session, the home
// page without one.
func (a *App) webPage(w http.ResponseWriter, r *http.Request, o *OAuth) {
	if sessionID(r) == "" {
		o.home(w, "")
		return
	}
	who, err := o.sessionWho(r)
	var unavailable IssuerUnavailable
	switch {
	case errors.As(err, &unavailable):
		o.home(w, "The sign-in service is not answering. Try again in a minute.")
		return
	case err != nil:
		http.SetCookie(w, &http.Cookie{Name: webCookie, Value: "", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
		o.home(w, "")
		return
	}
	w.Header().Set("Content-Security-Policy", webCSP)
	// same-origin, not no-referrer: under no-referrer a browser sends the
	// Sign out form with Origin: null, which the origin check refuses.
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	crumb := "<span>Carrel</span>"
	if o.Organization != "" {
		crumb = "<span>" + html.EscapeString(o.Organization) + `</span><span aria-hidden="true">/</span><span>Carrel</span>`
	}
	v := webVersion
	current := func(path string) string {
		if r.URL.Path == path {
			return ` aria-current="page"`
		}
		return ""
	}
	// A site with no issuer manages Carrel accounts on the admin page.
	accountsAttr := ""
	if a.Platform.Config.Issuer == "" {
		accountsAttr = ` data-accounts=""`
	}
	nav := `<a href="/"` + current("/") + `>Machines</a>`
	if boolean(who["admin"]) {
		nav += `<a href="/admin"` + current("/admin") + `>Admin</a>`
	}
	fmt.Fprintf(w, `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Carrel</title>`+
		`<link rel="stylesheet" href="/web/app.css?v=%s"><script type="module" src="/web/app.js?v=%s"></script></head>`+
		`<body data-user="%s" data-issuer-admin="%s"%s><header class="top"><a class="crumb" href="/">%s</a><nav>%s`+
		`<form method="post" action="/signout"><button class="link">Sign out</button></form></nav></header><main id="app" aria-busy="true"></main></body></html>`,
		v, v, html.EscapeString(str(who["username"])), html.EscapeString(a.issuerAdminURL()), accountsAttr, crumb, nav)
}

// issuerAdminURL is where an admin adds people to the site's groups: the
// Keycloak admin console of the realm, or the issuer itself.
func (a *App) issuerAdminURL() string {
	c := a.Platform.Config
	if c.KeycloakURL != "" && c.KeycloakRealm != "" {
		return strings.TrimRight(c.KeycloakURL, "/") + "/admin/" + url.PathEscape(c.KeycloakRealm) + "/console/"
	}
	return c.Issuer
}
