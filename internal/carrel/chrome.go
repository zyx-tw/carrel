package carrel

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
)

// The site's pages share ui.zyx.tw's chrome (zyx-tw/ui DESIGN.md, "Four
// corners"): the mark and a trail top left, the page's links top right, and
// one centered column. Every page loads /web/app.css, then /web/theme.css,
// the site's theme (theme.go); nothing else styles them.

// zyxMark is the zyx mark (zyx-tw/ui registry/zyx/components/zyx-mark.tsx).
const zyxMark = `<svg viewBox="0 0 4096 3615" fill="currentColor" aria-hidden="true" focusable="false"><path d="M2845.95 13.9357C2917.17 -5.94859 2998.62 -8.73553 3072 33.6369C3135.18 70.1192 3172.66 128.948 3193.36 190.107C3213.74 250.29 3220.34 319.143 3218.74 390.501C3215.54 533.321 3178.64 711.473 3116.9 908.909C3087.54 1002.79 3067.38 1067.46 3055.58 1116.28C3043.27 1167.21 3044.77 1183.61 3045.32 1186.44C3049.46 1207.64 3053.85 1217.91 3057.65 1224.5C3061.46 1231.08 3068.16 1240.01 3084.44 1254.2C3086.61 1256.09 3100.05 1265.59 3150.32 1280.4C3198.49 1294.59 3264.57 1309.46 3360.54 1330.97C3562.38 1376.22 3735.1 1433.34 3860.37 1501.97C3922.96 1536.27 3979.27 1576.42 4021.19 1624.15C4063.8 1672.67 4096 1734.54 4096 1807.5C4096 1892.25 4052.87 1961.41 4000.04 2013.15C3947.46 2064.65 3876.66 2107.96 3796.99 2144.95C3637.03 2219.22 3415.77 2279.62 3157.74 2323.89C2979.46 2354.48 2848.13 2377.03 2749.36 2396.67C2649.09 2416.6 2590.56 2432.05 2554.26 2446.64C2495.41 2470.29 2468.77 2482.03 2445.24 2495.62C2421.7 2509.22 2398.22 2526.42 2348.31 2565.57C2317.52 2589.71 2274.88 2632.68 2207.49 2709.56C2141.09 2785.3 2055.9 2887.77 1940.28 3026.89C1772.92 3228.25 1609.99 3389.69 1465.7 3491.1C1393.83 3541.61 1320.93 3581.28 1250.05 3601.07C1178.83 3620.95 1097.38 3623.73 1024 3581.36C960.82 3544.88 923.345 3486.05 902.64 3424.9C882.264 3364.71 875.65 3295.86 877.25 3224.5C880.452 3081.68 917.353 2903.53 979.096 2706.09C1008.45 2612.2 1028.61 2547.53 1040.41 2498.71C1052.72 2447.78 1051.22 2431.39 1050.67 2428.56C1046.53 2407.36 1042.14 2397.08 1038.34 2390.5C1034.54 2383.91 1027.84 2374.98 1011.55 2360.79C1009.38 2358.9 995.931 2349.4 945.669 2334.59C897.5 2320.41 831.421 2305.53 735.449 2284.02C533.619 2238.78 360.909 2181.67 235.64 2113.04C173.051 2078.74 116.735 2038.59 74.8088 1990.85C32.2045 1942.34 0.0020352 1880.47 0 1807.51C0.00115737 1722.76 43.1356 1653.6 95.9632 1601.86C148.539 1550.36 219.335 1507.05 299.007 1470.06C458.965 1395.78 680.22 1335.38 938.257 1291.1C1116.53 1260.51 1247.86 1237.96 1346.63 1218.33C1446.91 1198.39 1505.44 1182.95 1541.74 1168.36C1600.59 1144.7 1627.22 1132.96 1650.76 1119.37C1674.3 1105.78 1697.78 1088.58 1747.68 1049.43C1778.47 1025.28 1821.11 982.314 1888.51 905.431C1954.9 829.699 2040.09 727.225 2155.71 588.109C2323.07 386.75 2486 225.308 2630.29 123.899C2702.17 73.388 2775.07 33.7253 2845.95 13.9357Z"/></svg>`

// crumb is one step of the trail after the site's name. An empty Href is the
// current page.
type crumb struct{ Href, Label string }

// sitePage is one page in the chrome.
type sitePage struct {
	Status    int
	Title     string
	Trail     []crumb
	Nav       string // the top-right links, from navLink and signOutLink
	Main      string // the column's HTML
	MainClass string // "", "spotlight" or "wide"
	Script    string // a module of the site's own, such as /web/home.js
	BodyAttrs string // data-* attributes for the script, already escaped
	Head      string // more of <head>, already escaped
	Assets    string // where app.css and theme.css are, "" for /web/
	// NoReferrer sends no Referer from this page: for a page whose links
	// carry a token.
	NoReferrer bool
	// English keeps the page in English for every reader: the docs and the
	// main site's product pages are written in English only.
	English bool
}

// pageCSP lets a page load its own style, fonts and script and talk to its
// own origin, and nothing else. form-action is 'self' for the Sign out form.
const pageCSP = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// writePage writes p in the look of t, nil for the default. The trail starts
// at Carrel, or at the lab when the theme has a name.
func writePage(w http.ResponseWriter, t *theme, p sitePage) {
	w.Header().Set("Content-Security-Policy", pageCSP)
	// same-origin, not no-referrer: under no-referrer a browser sends the
	// Sign out form with Origin: null, which the origin check refuses.
	w.Header().Set("Referrer-Policy", "same-origin")
	if p.NoReferrer {
		w.Header().Set("Referrer-Policy", "no-referrer")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if p.Status == 0 {
		p.Status = 200
	}
	// language (i18n.go) said which language the answer is in.
	lang := w.Header().Get("Content-Language")
	if lang != langZH || p.English {
		lang = langEN
	}
	w.WriteHeader(p.Status)
	var trail strings.Builder
	steps := []crumb{}
	home := crumb{Href: "/", Label: "Carrel"}
	if len(p.Trail) == 0 {
		home.Href = ""
	}
	if t = t.orDefault(); t.Name != "" {
		steps = append(steps, crumb{Href: t.Home, Label: t.Name})
	}
	steps = append(append(steps, home), p.Trail...)
	for i, s := range steps {
		label := html.EscapeString(s.Label)
		switch {
		case s.Href != "":
			fmt.Fprintf(&trail, `<li><a class="cornerlink" href="%s">%s</a></li>`, html.EscapeString(s.Href), label)
		case i == len(steps)-1:
			fmt.Fprintf(&trail, `<li><span class="cornerlink" aria-current="page">%s</span></li>`, label)
		default:
			fmt.Fprintf(&trail, `<li><span class="cornerlink">%s</span></li>`, label)
		}
	}
	if p.Assets == "" {
		p.Assets = "/web/"
	}
	head := `<link rel="stylesheet" href="` + p.Assets + `app.css?v=` + webVersion + `">` + t.link(p.Assets) + p.Head
	if p.Script != "" {
		head += `<script type="module" src="` + html.EscapeString(p.Script) + `"></script>`
	}
	// On a phone the links fold behind Menu, so the trail keeps its place
	// (ui.zyx.tw TopCorners foldNav).
	// A signed-in page offers the other language beside Sign out.
	if !p.English && strings.Contains(p.Nav, signOutLink) {
		p.Nav = strings.Replace(p.Nav, signOutLink, langSwitch(lang)+signOutLink, 1)
	}
	menu := ""
	if p.Nav != "" {
		menu = `<details class="menu end navmenu"><summary class="cornerlink">` + t.menuLabel() + `</summary><div class="window"><nav aria-label="Menu">` + p.Nav + `</nav></div></details>`
	}
	class := ""
	if p.MainClass != "" {
		class = ` class="` + p.MainClass + `"`
	}
	// trHTML puts the page's words in its language, the chrome's too.
	_, _ = io.WriteString(w, trHTML(lang, fmt.Sprintf(`<!doctype html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>%s</title>%s</head>`+
		`<body%s><div class="edge" aria-hidden="true"></div><header><div class="corner tl">%s<nav aria-label="Breadcrumb"><ol class="trail">%s</ol></nav></div>`+
		`<div class="corner tr"><nav class="links" aria-label="Main">%s</nav>%s</div></header><main id="app"%s>%s</main>%s</body></html>`,
		lang, html.EscapeString(p.Title), head, p.BodyAttrs, t.mark(), trail.String(), p.Nav, menu, class, p.Main, t.footer())))
}

// navLink is one top-right link; the current page's label is in brackets.
func navLink(href, label string, current bool) string {
	attr := ""
	if current {
		attr = ` aria-current="page"`
	}
	return `<a class="cornerlink" href="` + html.EscapeString(href) + `"` + attr + `><span class="label">` + html.EscapeString(label) + `</span></a>`
}

// signOutLink ends the session: a form, so a link preloader cannot sign
// anyone out.
const signOutLink = `<form method="post" action="/signout"><button class="cornerlink"><span class="label">Sign out</span></button></form>`
