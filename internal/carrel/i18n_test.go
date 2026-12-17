package carrel

import (
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A Chinese browser gets the Chinese pages, by weight; a choice the person
// made wins over the browser.
func TestPageLanguage(t *testing.T) {
	for header, want := range map[string]string{
		"":                               langEN,
		"en-US,en;q=0.9":                 langEN,
		"zh-TW,zh;q=0.9,en;q=0.8":        langZH,
		"zh-Hant":                        langZH,
		"zh":                             langZH,
		"zh-CN":                          langZH,
		"en;q=0.9,zh-TW":                 langZH,
		"en,zh-TW;q=0.5":                 langEN,
		"ja,zh-TW;q=0.8,en;q=0.5":        langZH,
		"fr,de":                          langEN,
		"zh-TW;q=0,en":                   langEN,
		"ZH-tw":                          langZH,
		"zh-TW;q=bad,en;q=0.9":           langZH,
		" en-GB ; q=0.7 , zh-HK ; q=0.8": langZH,
	} {
		if got := acceptLang(header); got != want {
			t.Errorf("Accept-Language %q: %s, want %s", header, got, want)
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Language", "zh-TW")
	r.AddCookie(&http.Cookie{Name: langCookie, Value: langEN})
	if got := pageLang(r); got != langEN {
		t.Fatalf("the cookie lost to the browser: %s", got)
	}
	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: langCookie, Value: "fr"})
	if got := pageLang(r); got != langEN {
		t.Fatalf("an unknown choice: %s", got)
	}
}

// ?lang= keeps the choice in a cookie and comes back to the same address,
// never to another site.
func TestLanguageSwitch(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(w.Header().Get("Content-Language")))
	})
	for target, back := range map[string]string{
		"/r/ports?tenant=lab&lang=zh-TW": "/r/ports?tenant=lab",
		"/?lang=en":                      "/",
		"//evil.example/?lang=zh-TW":     "/",
	} {
		w := httptest.NewRecorder()
		language(next).ServeHTTP(w, httptest.NewRequest("GET", target, nil))
		if w.Code != 303 || w.Header().Get("Location") != back {
			t.Fatalf("%s: %d %q", target, w.Code, w.Header().Get("Location"))
		}
		cookie := w.Result().Cookies()
		if len(cookie) != 1 || cookie[0].Name != langCookie || cookie[0].MaxAge <= 0 {
			t.Fatalf("%s: cookie %v", target, cookie)
		}
	}
	// Another value, or a POST, is an ordinary request.
	for _, r := range []*http.Request{httptest.NewRequest("GET", "/?lang=fr", nil), httptest.NewRequest("POST", "/?lang=zh-TW", nil)} {
		r.Header.Set("Accept-Language", "zh-TW")
		w := httptest.NewRecorder()
		language(next).ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != langZH {
			t.Fatalf("%s %s: %d %q", r.Method, r.URL, w.Code, w.Body.String())
		}
	}
}

// The signed-in pages come in Chinese for a Chinese browser, with the switch
// back to English beside Sign out; the docs stay English, with no switch.
func TestChinesePages(t *testing.T) {
	app, _ := noMachinesApp(t)
	zh := map[string]string{"Host": "carrel.test", "Accept-Language": "zh-TW"}
	w := requestApp(app, "GET", notFoundPath, "", zh)
	body := w.Body.String()
	if w.Code != 404 || !strings.Contains(body, `<html lang="zh-TW">`) || !strings.Contains(body, `<h1 class="headline">找不到頁面</h1>`) || !strings.Contains(body, `>回首頁<`) || !strings.Contains(body, `aria-label="路徑"`) {
		t.Fatalf("404 in Chinese: %d %s", w.Code, body)
	}
	if w := requestApp(app, "GET", notFoundPath, "", map[string]string{"Host": "carrel.test"}); !strings.Contains(w.Body.String(), `<html lang="en">`) || !strings.Contains(w.Body.String(), ">Not found<") {
		t.Fatalf("404 in English: %s", w.Body.String())
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Language", langZH)
	writePage(rec, nil, sitePage{Title: "Status", Trail: []crumb{{Label: "Status"}}, Nav: navLink("/status", "Status", true) + signOutLink})
	page := rec.Body.String()
	for _, want := range []string{`<title>狀態</title>`, `<span class="label">登出</span>`, `<span class="label">狀態</span>`, `href="?lang=en" lang="en" data-lang="en"><span class="label">English</span>`, `aria-current="page">狀態</span>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing %q in %s", want, page)
		}
	}
	rec = httptest.NewRecorder()
	rec.Header().Set("Content-Language", langZH)
	writePage(rec, nil, sitePage{Title: "Docs", Nav: signOutLink, English: true, Main: "<p>Sign in</p>"})
	if page := rec.Body.String(); !strings.Contains(page, `<html lang="en">`) || !strings.Contains(page, "<p>Sign in</p>") || strings.Contains(page, "data-lang") {
		t.Fatalf("the docs: %s", page)
	}
}

// trHTML changes whole texts and labels only, keeps the spaces around them,
// and leaves a value in a pattern as it was written.
func TestTranslateHTML(t *testing.T) {
	for in, want := range map[string]string{
		`<a> Sign in </a>`:                            `<a> 登入 </a>`,
		`<a>Sign in now</a>`:                          `<a>Sign in now</a>`,
		`<input placeholder="Filter" value="Filter">`: `<input placeholder="篩選" value="Filter">`,
		`<h1>Sign in to Lab &amp; Co</h1>`:            `<h1>登入 Lab &amp; Co</h1>`,
		`<h3>Upgrade to v1</h3>`:                      `<h3>Upgrade to v1</h3>`,
		`<p>It returns to a.test.</p>`:                `<p>完成後回到 a.test。</p>`,
	} {
		if got := trHTML(langZH, in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
		if got := trHTML(langEN, in); got != in {
			t.Errorf("English changed %s", in)
		}
	}
}

// The status page names what is down in Chinese too, and a word a person
// chose stays as it is.
func TestStatusInChinese(t *testing.T) {
	sites := []siteHealth{{Name: "lab", Parts: []partHealth{{Name: "Sign-in", State: healthDown}}}}
	if got := statusHeadline(sites, langZH); got != "中斷：Sign-in" {
		t.Fatalf("headline: %q", got)
	}
	if got := statusHeadline(sites, langEN); got != "Down: Sign-in" {
		t.Fatalf("English headline: %q", got)
	}
	if got := trHTML(langZH, `<span>project</span><span>Projects</span>`); got != `<span>project</span><span>Projects</span>` {
		t.Fatalf("a name was translated: %s", got)
	}
}

// Every text a page asks for by t() has a Chinese entry, every entry keeps
// its {names}, and the site's Noto Sans TC subset has every character of it
// (scripts/noto-subset.py makes the subset again).
func TestChineseTable(t *testing.T) {
	part := regexp.MustCompile(`\{\w+\}`)
	for k, v := range zhTW {
		a, b := part.FindAllString(k, -1), part.FindAllString(v, -1)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			t.Errorf("%q: %q has other parts", k, v)
		}
		if strings.ContainsAny(v, "—·") {
			t.Errorf("%q: %q has a dash or a middle dot", k, v)
		}
	}
	call := regexp.MustCompile(`\bt\("((?:[^"\\]|\\.)*)"`)
	for _, name := range []string{"app.js", "console.js", "accounts.js", "home.js", "chart.js"} {
		src, err := webAssets.ReadFile("web/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range call.FindAllStringSubmatch(string(src), -1) {
			if _, ok := zhTW[m[1]]; !ok {
				t.Errorf("%s: t(%q) has no zh-TW entry", name, m[1])
			}
		}
	}
	font, err := os.ReadFile("web/fonts/noto-sans-tc.txt")
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range zhTW {
		for _, c := range v {
			if c > 0x7e && !strings.ContainsRune(string(font), c) {
				t.Errorf("%q: %q is not in the font: run scripts/noto-subset.py", k, c)
			}
		}
	}
}
