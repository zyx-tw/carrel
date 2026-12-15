package carrel

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// The default theme renders the pages as before: one stylesheet, the zyx
// mark, no lab in the trail and no bottom corners.
func TestDefaultThemeAddsNothing(t *testing.T) {
	w := httptest.NewRecorder()
	writePage(w, nil, sitePage{Title: "Carrel", Nav: navLink("/", "Machines", true)})
	body := w.Body.String()
	if strings.Contains(body, "winlab") || strings.Contains(body, "<footer") || !strings.Contains(body, zyxMark) || !strings.Contains(body, `<span class="label">Menu</span>`) {
		t.Fatal(body)
	}
}

func TestWinLabTheme(t *testing.T) {
	w := httptest.NewRecorder()
	writePage(w, themes["winlab"], sitePage{Title: "Carrel", Nav: navLink("/", "Machines", true)})
	body := w.Body.String()
	app, own := strings.Index(body, "/web/app.css?v="), strings.Index(body, "/web/winlab.css?v=")
	if app < 0 || own < app {
		t.Fatal("the theme's stylesheet must follow app.css:", body)
	}
	if strings.Contains(body, zyxMark) || !strings.Contains(body, `href="https://portal.winlab.tw">WinLab</a>`) || !strings.Contains(body, "NYCU WinLab") {
		t.Fatal(body)
	}
}

// The consent page inlines the theme, so its CSP must hash what it sends.
func TestConsentPageHashesTheThemedStyle(t *testing.T) {
	for _, name := range []string{"", "winlab"} {
		w := httptest.NewRecorder()
		consentPage(w, themes[name], "WinLab", "agent", "http://localhost:1234/cb", "nonce", true)
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(w.Body.String())[1]
		sum := sha256.Sum256([]byte(style))
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
			t.Fatalf("%q: the CSP does not allow the page's own style", name)
		}
		if strings.Contains(style, "JetBrains Mono") != (name == "winlab") {
			t.Fatalf("%q: wrong style", name)
		}
	}
}

// A theme loads nothing from another host, and every file it names is served.
func TestThemeFilesAreServedFromTheSite(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fonts/{name}", serveFont)
	mux.HandleFunc("GET /web/{name}", serveWebAsset)
	for name, th := range themes {
		if th == nil {
			continue
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/web/"+th.Style, nil))
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
			t.Fatalf("%s: %s answers %d", name, th.Style, w.Code)
		}
		css := w.Body.String()
		if strings.Contains(css, "@import") || strings.Contains(css, "://") || strings.Contains(css, "</") {
			t.Fatalf("%s: the stylesheet reaches outside the site", name)
		}
		for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", m[1], nil))
			if w.Code != 200 {
				t.Fatalf("%s: %s answers %d", name, m[1], w.Code)
			}
		}
	}
}

func TestUnknownThemeIsRefused(t *testing.T) {
	c := Config{Theme: "wiselab", PublicAddress: "192.0.2.1"}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), `theme "wiselab" is not one of: winlab, zyx`) {
		t.Fatal(err)
	}
	c.Theme = "winlab"
	if err := c.Validate(); err != nil && strings.Contains(err.Error(), "theme") {
		t.Fatal(err)
	}
}
