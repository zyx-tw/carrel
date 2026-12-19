package carrel

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const testLogo = `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 8 8"><path d="M0 0h8v8z"/></svg>`

func raw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	must(err)
	return b
}

// The default look: the zyx mark, no lab in the trail, no bottom corners,
// light only.
func TestDefaultTheme(t *testing.T) {
	w := httptest.NewRecorder()
	writePage(w, nil, sitePage{Title: "Carrel", Nav: navLink("/", "Machines", true)})
	body := w.Body.String()
	if strings.Contains(body, "WinLab") || strings.Contains(body, "<footer") || !strings.Contains(body, zyxMark) || !strings.Contains(body, `<span class="label">Menu</span>`) {
		t.Fatal(body)
	}
	if css := themes["zyx"].css; strings.Contains(css, "prefers-color-scheme") || !strings.Contains(css, "color-scheme: light;") {
		t.Fatal(css)
	}
}

func TestWinLabTheme(t *testing.T) {
	w := httptest.NewRecorder()
	writePage(w, themes["winlab"], sitePage{Title: "Carrel", Nav: navLink("/", "Machines", true)})
	body := w.Body.String()
	app, own := strings.Index(body, "/web/app.css?v="), strings.Index(body, "/web/theme.css?v=")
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

// Every token app.css and the consent page read is set by them or by every
// theme, and every font file a theme names is served.
func TestThemesSetEveryTokenAndFont(t *testing.T) {
	app, err := webAssets.ReadFile("web/app.css")
	must(err)
	for name, th := range themes {
		for page, css := range map[string]string{"app.css": string(app) + th.css, "consent": th.inline(consentStyle)} {
			for _, m := range regexp.MustCompile(`var\((--[a-z-]+)\)`).FindAllStringSubmatch(css, -1) {
				if !strings.Contains(css, m[1]+":") {
					t.Errorf("%s, %s: %s is not set", name, page, m[1])
				}
			}
		}
		if strings.Contains(th.css, "@import") || strings.Contains(th.css, "://") || strings.Contains(th.css, "</") {
			t.Errorf("%s: the stylesheet reaches outside the site", name)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fonts/{name}", serveFont)
	for name, font := range themeFonts {
		for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(font.faces, -1) {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", m[1], nil))
			if w.Code != 200 {
				t.Errorf("%s: %s answers %d", name, m[1], w.Code)
			}
		}
	}
}

// The Themes page's example loads as printed, and the site serves it.
func TestThemesPageExampleOnASite(t *testing.T) {
	doc, err := os.ReadFile("../../docs/site/operate/themes.md")
	must(err)
	_, section, _ := strings.Cut(string(doc), "## Write your own theme\n")
	_, example, _ := strings.Cut(section, "```json\n")
	example, _, _ = strings.Cut(example, "```")
	file := filepath.Join(t.TempDir(), "theme.json")
	must(os.WriteFile(file, []byte(example), 0600))
	must(os.WriteFile(filepath.Join(filepath.Dir(file), "lab.svg"), []byte(testLogo), 0600))
	if _, err := loadTheme(raw(file)); err != nil {
		t.Fatal(err)
	}

	p, _ := fixture(t)
	p.Config.Theme = raw(file)
	app := NewApp(p, nil)
	css := requestApp(app, "GET", "/web/theme.css", "", nil)
	if css.Code != 200 || !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") || !strings.Contains(css.Body.String(), "--primary: #0b6b4f;") || !strings.Contains(css.Body.String(), "--primary: #4cc79c;") {
		t.Fatal(css.Code, css.Body.String())
	}
	logo := requestApp(app, "GET", "/web/logo", "", nil)
	if logo.Code != 200 || logo.Header().Get("Content-Type") != "image/svg+xml" || !strings.Contains(logo.Header().Get("Content-Security-Policy"), "sandbox") || logo.Body.String() != testLogo {
		t.Fatal(logo.Code, logo.Header())
	}
	page := requestApp(app, "GET", "/nothing-here", "", map[string]string{"Accept": "text/html"}).Body.String()
	if !strings.Contains(page, `src="/web/logo?v=`) || !strings.Contains(page, ">Example Lab</a>") || strings.Contains(page, zyxMark) {
		t.Fatal(page)
	}
}

func TestBadThemesAreRefused(t *testing.T) {
	dir := t.TempDir()
	file := func(name, content string) string {
		path := filepath.Join(dir, name)
		must(os.WriteFile(path, []byte(content), 0600))
		return path
	}
	file("page.svg", "<html><body/></html>")
	file("huge.svg", testLogo+strings.Repeat(" ", themeLogoLimit))
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(testLogo))
	for _, c := range []struct{ content, want string }{
		{`{"css":"body{}"}`, `unknown field "css"`},
		{`{"colors":{"light":{"accent":"#fff"}}}`, `colors.light has an unknown key "accent"`},
		{`{"colors":{"light":{"primary":"red;} body{display:none"}}}`, "colors.light.primary"},
		{`{"colors":{"light":{"primary":"url(https://evil.example/x)"}}}`, "is not a color"},
		{`{"colors":{"light":{"primary":"oklch(2 0 0)"}}}`, "out of range"},
		{`{"colors":{"light":{"primary":"#fff\n"}}}`, "is not a color"},
		{`{"colors":{"dark":{"background":"#000"}}}`, `colors.dark is missing "foreground"`},
		{`{"radius":{"control":"4rem"}}`, "is not a length"},
		{`{"radius":{"control":"calc(1px)"}}`, "is not a length"},
		{`{"font":"Comic Sans"}`, "is not one of: inter"},
		{`{"layout":"wide"}`, "is not one of: plain, shell"},
		{`{"name":"Lab","home":"javascript:alert(1)"}`, "must be an https address"},
		{`{"name":"Lab\nlab"}`, "one line"},
		{`{"logo":"https://evil.example/logo.svg"}`, "not a web address"},
		{`{"logo":"missing.svg"}`, "no such file"},
		{`{"logo":"page.svg"}`, "is not an SVG"},
		{`{"logo":"huge.svg"}`, "at most 256 KiB"},
		{`{"logo":"."}`, "is not a regular file"},
		{`{"logo":"` + png + `"}`, "not the type its data URI says"},
		{`{"logo":"data:image/svg+xml,<svg/>"}`, "a data URI must read"},
		{`{} {}`, "more after"},
	} {
		_, err := loadTheme(raw(file("theme.json", c.content)))
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "theme.json") {
			t.Errorf("%s: %v", c.content, err)
		}
	}
	for setting, want := range map[string]string{
		`"wiselab"`:             `theme "wiselab" is not zyx, winlab or the absolute path`,
		`"/nowhere/theme.json"`: "no such file",
		`7`:                     "must be a name",
		`{"logo":"logo.svg"}`:   "must be an absolute path or a data URI",
	} {
		if _, err := loadTheme(json.RawMessage(setting)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", setting, err)
		}
	}
}

// -check-config refuses a bad theme; a site that starts with one runs with
// the default look.
func TestABadThemeDoesNotStopTheSite(t *testing.T) {
	p, _ := fixture(t)
	p.Config.Theme = raw("wiselab")
	if err := p.Config.Validate(); err != nil && strings.Contains(err.Error(), "theme") {
		t.Fatal("a running site refuses the theme:", err)
	}
	CheckingConfig = true
	defer func() { CheckingConfig = false }()
	if err := p.Config.Validate(); err == nil || !strings.Contains(err.Error(), `theme "wiselab"`) {
		t.Fatal(err)
	}
	if css := requestApp(NewApp(p, nil), "GET", "/web/theme.css", "", nil); css.Body.String() != themes["zyx"].css {
		t.Fatal(css.Body.String())
	}
}

// A theme in config.json itself, with its logo inline.
func TestInlineTheme(t *testing.T) {
	logo := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(testLogo))
	th, err := loadTheme(raw(D{"name": `<b>"Lab"`, "logo": logo, "radius": D{"control": ".5rem"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(th.css, "--radius-control: .5rem;") || !strings.Contains(th.css, "--radius-inner: 6px;") || string(th.logo) != testLogo {
		t.Fatal(th.css)
	}
	w := httptest.NewRecorder()
	writePage(w, th, sitePage{Title: "Carrel"})
	if strings.Contains(w.Body.String(), "<b>") {
		t.Fatal("the name is not escaped")
	}
}
