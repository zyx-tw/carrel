package carrel

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// theme is a look for the site's pages, picked by Config.Theme. Its
// stylesheet sets app.css's tokens again; the rest is the little markup in
// the chrome that differs between labs. A nil theme is the default, zyx:
// app.css alone, with the zyx mark.
type theme struct {
	// Style is the theme's stylesheet under web/.
	Style string
	// Lab is the first step of the trail, before Carrel.
	Lab crumb
	// Owner is who the site belongs to, the tip on the year.
	Owner string
}

// themes are the looks Config.Theme accepts. They ship in the binary, so a
// theme changes only with a release and an upgrade never loses one.
var themes = map[string]*theme{
	"":       nil,
	"zyx":    nil,
	"winlab": {Style: "winlab.css", Lab: crumb{Href: "https://portal.winlab.tw", Label: "WinLab"}, Owner: "NYCU WinLab"},
}

func themeNames() string {
	names := []string{}
	for name := range themes {
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// inline is base followed by the theme's stylesheet, for a page that loads
// none. The page's CSP hashes the result.
func (t *theme) inline(base string) string {
	if t == nil {
		return base
	}
	b, err := webAssets.ReadFile("web/" + t.Style)
	must(err)
	return base + string(b)
}

// link loads the theme's stylesheet after app.css.
func (t *theme) link() string {
	if t == nil {
		return ""
	}
	return `<link rel="stylesheet" href="/web/` + t.Style + `?v=` + webVersion + `">`
}

// mark is the zyx mark; a theme starts at its lab's name instead.
func (t *theme) mark() string {
	if t == nil {
		return `<a class="mark" href="/" aria-label="Carrel">` + zyxMark + `</a>`
	}
	return ""
}

// menuLabel opens the page's links on a phone: a word, or lucide's menu icon
// as in ui.winlab.tw's app-shell.
func (t *theme) menuLabel() string {
	if t == nil {
		return `<span class="label">Menu</span>`
	}
	return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M4 5h16M4 12h16M4 19h16"/></svg><span class="sr-only">Menu</span>`
}

// footer is the two bottom corners of ui.winlab.tw's app-shell: which build
// this is, and whose site it is.
func (t *theme) footer() string {
	if t == nil {
		return ""
	}
	return fmt.Sprintf(`<div class="edge bottom" aria-hidden="true"></div><footer><div class="corner bl"><a class="cornerlink" href="https://github.com/zyx-tw/carrel/releases/tag/v%[1]s" title="Release notes">v%[1]s</a></div><div class="corner br"><span class="cornerlink" title="%[2]s">© %[3]d</span></div></footer>`, Version, t.Owner, time.Now().Year())
}
