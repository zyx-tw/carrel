package carrel

import (
	_ "embed"
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The site's own pages speak English or Traditional Chinese (#1871). The one
// table is web/zh-TW.json, keyed by the English text: a page shows a text
// whose whole is a key in its Chinese, and any other text as it is. The
// server does that for the HTML it writes (writePage) and the script for what
// it draws (web/i18n.js). Tool names, error IDs, schema descriptions and the
// messages tools return stay English.

//go:embed web/zh-TW.json
var zhTWTable []byte

var zhTW = func() map[string]string {
	m := map[string]string{}
	if err := json.Unmarshal(zhTWTable, &m); err != nil {
		panic("web/zh-TW.json: " + err.Error())
	}
	return m
}()

const (
	langEN = "en"
	langZH = "zh-TW"
	// langCookie keeps the language a person chose over their browser's.
	langCookie = "carrel_lang"
)

// pageLang is the language of the pages for r: the one the person chose,
// else the first of their browser's that the site has.
func pageLang(r *http.Request) string {
	if c, err := r.Cookie(langCookie); err == nil && (c.Value == langEN || c.Value == langZH) {
		return c.Value
	}
	return acceptLang(r.Header.Get("Accept-Language"))
}

// acceptLang picks zh-TW or en from an Accept-Language header by weight.
// Every Chinese tag is zh-TW, the only Chinese the site has.
func acceptLang(header string) string {
	type tag struct {
		lang string
		q    float64
		at   int
	}
	var tags []tag
	for i, part := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		name = strings.ToLower(strings.TrimSpace(name))
		switch {
		case q <= 0:
		case name == "zh" || strings.HasPrefix(name, "zh-"):
			tags = append(tags, tag{langZH, q, i})
		case name == "en" || strings.HasPrefix(name, "en-"):
			tags = append(tags, tag{langEN, q, i})
		}
	}
	sort.SliceStable(tags, func(a, b int) bool { return tags[a].q > tags[b].q })
	if len(tags) > 0 {
		return tags[0].lang
	}
	return langEN
}

// language says each answer's language in Content-Language, where writePage
// reads it. A link with ?lang= sets the person's choice and comes back to
// the same address without it.
func language(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v := r.URL.Query().Get("lang"); r.Method == http.MethodGet && (v == langEN || v == langZH) {
			http.SetCookie(w, &http.Cookie{Name: langCookie, Value: v, MaxAge: 365 * 24 * 3600, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode, Path: "/"})
			q := r.URL.Query()
			q.Del("lang")
			back := r.URL.Path
			if !strings.HasPrefix(back, "/") || strings.HasPrefix(back, "//") || strings.HasPrefix(back, "/\\") {
				back = "/"
			}
			if len(q) > 0 {
				back += "?" + q.Encode()
			}
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Language", pageLang(r))
		next.ServeHTTP(w, r)
	})
}

// zhTWPatterns are the keys with {name} parts, for text the server writes
// with a value in it, such as Sign in to {name}.
var zhTWPatterns = func() (out []zhPattern) {
	part := regexp.MustCompile(`\{(\w+)\}`)
	for k, v := range zhTW {
		names := part.FindAllStringSubmatch(k, -1)
		// A key must start with 2 words of its own, so that "{from} to {to}"
		// never takes a title a person wrote.
		if len(names) == 0 || len(strings.Fields(part.Split(k, 2)[0])) < 2 {
			continue
		}
		var re strings.Builder
		for i, text := range part.Split(k, -1) {
			if i > 0 {
				re.WriteString("(.+?)")
			}
			re.WriteString(regexp.QuoteMeta(text))
		}
		p := zhPattern{re: regexp.MustCompile("^" + re.String() + "$"), to: v}
		for _, n := range names {
			p.names = append(p.names, n[1])
		}
		out = append(out, p)
	}
	// The longest key first, so a fuller pattern wins.
	sort.Slice(out, func(i, j int) bool { return len(out[i].re.String()) > len(out[j].re.String()) })
	return out
}()

type zhPattern struct {
	re    *regexp.Regexp
	names []string
	to    string
}

// tr is text in lang: its entry in the table, or the text itself. vars are
// name and value pairs for the {name} parts of text.
func tr(lang, text string, vars ...string) string {
	if len(vars) > 0 {
		v := text
		if lang == langZH && zhTW[text] != "" {
			v = zhTW[text]
		}
		for i := 0; i+1 < len(vars); i += 2 {
			v = strings.ReplaceAll(v, "{"+vars[i]+"}", vars[i+1])
		}
		return v
	}
	if lang != langZH {
		return text
	}
	if v, ok := zhTW[text]; ok {
		return v
	}
	for _, p := range zhTWPatterns {
		m := p.re.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		out := p.to
		for i, n := range p.names {
			out = strings.ReplaceAll(out, "{"+n+"}", m[i+1])
		}
		return out
	}
	return text
}

var (
	htmlText = regexp.MustCompile(`>([^<>]+)<`)
	htmlAttr = regexp.MustCompile(`\b(aria-label|placeholder|title)="([^"]*)"`)
)

// trHTML puts lang's words in HTML the site wrote: each text between tags and
// each label, placeholder and title whose whole is a key.
func trHTML(lang, s string) string {
	if lang != langZH {
		return s
	}
	word := func(escaped string) (string, bool) {
		text := strings.TrimSpace(html.UnescapeString(escaped))
		// One lower-case word is a name a person chose, such as a machine
		// called project: only a sentence or a capital is the site's text.
		if !strings.ContainsAny(text, " ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			return "", false
		}
		v := tr(lang, text)
		return html.EscapeString(v), text != "" && v != text
	}
	s = htmlText.ReplaceAllStringFunc(s, func(m string) string {
		inner := m[1 : len(m)-1]
		v, ok := word(inner)
		if !ok {
			return m
		}
		lead := inner[:len(inner)-len(strings.TrimLeft(inner, " \n\t"))]
		trail := inner[len(strings.TrimRight(inner, " \n\t")):]
		return ">" + lead + v + trail + "<"
	})
	return htmlAttr.ReplaceAllStringFunc(s, func(m string) string {
		sub := htmlAttr.FindStringSubmatch(m)
		if v, ok := word(sub[2]); ok {
			return sub[1] + `="` + v + `"`
		}
		return m
	})
}

// langSwitch is the link to the other language, named in that language.
func langSwitch(lang string) string {
	if lang == langZH {
		return `<a class="cornerlink" href="?lang=en" lang="en" data-lang="en"><span class="label">English</span></a>`
	}
	return `<a class="cornerlink" href="?lang=zh-TW" lang="zh-TW" data-lang="zh-TW"><span class="label">中文</span></a>`
}
