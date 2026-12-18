package carrel

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
)

// webFonts are the fonts the site's own pages load: Maple Mono NF CN (SIL
// OFL 1.1, web/fonts/MAPLE-LICENSE.txt), as on ui.zyx.tw, a Noto Sans TC
// subset for the pages' Chinese (web/fonts/noto-sans-tc.txt lists its
// characters), and Inter and JetBrains Mono for themes that name them (SIL
// OFL 1.1, their licenses beside them).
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
//go:embed web/app.js web/app.css web/accounts.js web/home.js web/status.js web/docs.js web/console.js web/chart.js web/i18n.js web/zh-TW.json
var webAssets embed.FS

// webVersion changes with the assets' content, so a browser fetches a new
// build at once and keeps an unchanged one.
var webVersion = func() string {
	h := sha256.New()
	for _, name := range []string{"web/app.js", "web/app.css", "web/accounts.js", "web/home.js", "web/status.js", "web/docs.js", "web/console.js", "web/chart.js", "web/i18n.js", "web/zh-TW.json"} {
		b, _ := webAssets.ReadFile(name)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

var webTypes = map[string]string{"app.js": "text/javascript; charset=utf-8", "app.css": "text/css; charset=utf-8", "accounts.js": "text/javascript; charset=utf-8", "home.js": "text/javascript; charset=utf-8", "status.js": "text/javascript; charset=utf-8", "docs.js": "text/javascript; charset=utf-8", "console.js": "text/javascript; charset=utf-8", "chart.js": "text/javascript; charset=utf-8", "i18n.js": "text/javascript; charset=utf-8", "zh-TW.json": "application/json; charset=utf-8"}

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

// webPage answers a page path: the signed-in pages for a session. Without
// one, an organization's site sends the visitor straight to sign-in
// (#1579), and the main site (no_machines) shows its product page, which is
// for everyone; Admin is its only signed-in page.
func (a *App) webPage(w http.ResponseWriter, r *http.Request, o *OAuth) {
	if sessionID(r) == "" {
		if !a.Platform.Config.NoMachines {
			http.Redirect(w, r, signInFrom(r), http.StatusSeeOther)
			return
		}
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
		// An ended session signs in again as a missing one does, and comes
		// back to this page (#1934).
		http.SetCookie(w, &http.Cookie{Name: webCookie, Value: "", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
		if !a.Platform.Config.NoMachines {
			http.Redirect(w, r, signInFrom(r), http.StatusSeeOther)
			return
		}
		o.home(w, "")
		return
	}
	product := a.Platform.Config.NoMachines
	if product && r.URL.Path == "/" {
		o.productHome(w, "", who)
		return
	}
	adminPage := r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")
	if product && !adminPage {
		http.Redirect(w, r, "/", 303)
		return
	}
	admin := boolean(who["admin"])
	nav := productNav(who, r.URL.Path)
	if !product {
		nav = ""
		if adminPage { // the other pages have the sidebar
			nav = navLink("/", "Machines", false)
		}
		if admin {
			nav += navLink("/admin", "Admin", adminPage)
		}
		nav += navLink("/status", "Status", false) + signOutLink
	}
	trail := []crumb{}
	switch {
	case r.URL.Path == "/admin":
		trail = append(trail, crumb{Label: "Admin"})
	case adminPage:
		trail = append(trail, crumb{Label: "Admin", Href: "/admin"}, crumb{Label: capitalized(strings.ReplaceAll(r.PathValue("kind"), "-", " "))})
	case strings.HasPrefix(r.URL.Path, "/r/"):
		// The script has the page's own title (console.js).
		trail = append(trail, crumb{Label: capitalized(strings.ReplaceAll(r.PathValue("kind"), "-", " "))})
	case strings.HasPrefix(r.URL.Path, "/m/"):
		trail = append(trail, crumb{Label: r.PathValue("name")})
	}
	attrs := ` data-user="` + html.EscapeString(str(who["username"])) + `" data-issuer-admin="` + html.EscapeString(a.issuerAdminURL()) + `"`
	// A site with no issuer manages Carrel accounts on the admin page.
	if a.Platform.Config.Issuer == "" {
		attrs += ` data-accounts=""`
	}
	if product {
		attrs += ` data-no-machines=""`
	}
	if a.Platform.Config.orgsOn() {
		attrs += ` data-orgs=""`
	}
	// The skeleton shows before the script runs; the script replaces it.
	skeleton := `<div class="skeleton title"></div><div class="rows" aria-hidden="true">` + strings.Repeat(`<div class="skeleton line"></div>`, 4) + `</div>`
	skeleton = `<div class="side"></div><div class="page">` + skeleton + `</div>`
	writePage(w, o.Theme, sitePage{Title: "Carrel", Trail: trail, Nav: nav, MainClass: "wide console", Script: "/web/app.js?v=" + webVersion, BodyAttrs: attrs, Main: skeleton})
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
