package carrel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image"
	_ "image/png" // the sizes of the pages' images
	"io/fs"
	"maps"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/zyx-tw/carrel/docs"
)

// The documentation site: one page per topic from docs/site, with a side
// navigation, search, a Markdown view of every page and llms.txt for agents.
// docs/STANDARD.md is the contract a page keeps, and docs_site_test.go checks
// the parts a test can see. Reference pages fill their tables from the code
// when they are rendered (docs_reference.go).

// docPage is one page. Markdown is what the .md address serves: the source
// with its generated parts filled in.
type docPage struct {
	Slug, File, Title, Description string
	Type, Audience, Verified       string
	Section                        string
	Markdown                       string
	renderedDoc
}

type docSection struct {
	Title string   `json:"title"`
	Pages []string `json:"pages"`
}

type docSite struct {
	Sections []docSection
	Pages    map[string]*docPage
	// Order is the reading order, for Previous and Next.
	Order []*docPage
	// Moved is where a heading of a handbook went: "operator-handbook#themes"
	// to the slug of a page, with a fragment when it names a part of it.
	Moved map[string]string
	index []docEntry
}

// docTypes are the kinds of page in docs/STANDARD.md.
var docTypes = []string{"overview", "task", "concept", "reference", "troubleshooting"}

// docsSite is built once: the pages are part of the binary.
var docsSite = sync.OnceValue(func() *docSite {
	s, err := readDocs(docs.Site)
	must(err)
	return s
})

func readDocs(files fs.FS) (*docSite, error) {
	s := &docSite{Pages: map[string]*docPage{}, Moved: map[string]string{}}
	for name, into := range map[string]any{"site/nav.json": &s.Sections, "site/moved.json": &s.Moved} {
		content, err := fs.ReadFile(files, name)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(content, into); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	for _, section := range s.Sections {
		for _, slug := range section.Pages {
			p := &docPage{Slug: slug, Section: section.Title}
			if h := handbookBySlug(slug); h != nil {
				p.File, p.Title, p.Description, p.Markdown = "docs/"+h.File, h.Title, h.Description, h.Source
			} else {
				content, err := fs.ReadFile(files, "site/"+slug+".md")
				if err != nil {
					return nil, err
				}
				p.File = "docs/site/" + slug + ".md"
				if err := p.read(string(content)); err != nil {
					return nil, fmt.Errorf("%s: %w", p.File, err)
				}
			}
			s.Pages[slug] = p
			s.Order = append(s.Order, p)
		}
	}
	for _, p := range s.Order {
		p.renderedDoc = s.render(p, files)
		s.index = append(s.index, indexPage(p)...)
	}
	return s, nil
}

// read takes a page's front matter and fills in its generated parts.
func (p *docPage) read(src string) error {
	rest, ok := strings.CutPrefix(src, "---\n")
	head, body, closed := strings.Cut(rest, "\n---\n")
	if !ok || !closed {
		return fmt.Errorf("no front matter")
	}
	fields := map[string]*string{"title": &p.Title, "description": &p.Description, "type": &p.Type, "audience": &p.Audience, "verified": &p.Verified}
	for _, line := range strings.Split(head, "\n") {
		key, value, _ := strings.Cut(line, ": ")
		into := fields[key]
		if into == nil {
			return fmt.Errorf("front matter has an unknown key %q", key)
		}
		*into = value
	}
	if p.Title == "" || p.Description == "" || !slices.Contains(docTypes, p.Type) {
		return fmt.Errorf("front matter needs a title, a description and a type of %s", strings.Join(docTypes, ", "))
	}
	filled, err := fillReference(strings.TrimSpace(body))
	p.Markdown = filled + "\n"
	return err
}

// link is the address of dest as page p writes it: a page of this site, a
// heading, an image, or a file of the repository.
func (s *docSite) link(p *docPage, dest string, ids map[string]bool) string {
	if strings.Contains(dest, "://") || strings.HasPrefix(dest, "mailto:") || strings.HasPrefix(dest, "/") {
		return dest
	}
	file, frag, _ := strings.Cut(dest, "#")
	target := p.File
	if file != "" {
		target = path.Clean(path.Join(path.Dir(p.File), file))
	}
	if file == "" && ids[frag] {
		return "#" + frag
	}
	if frag != "" {
		frag = "#" + frag
	}
	for _, h := range handbooks {
		if target == "docs/"+h.File {
			if to := s.Moved[h.Slug+frag]; to != "" {
				return "/docs/" + to
			}
			return "/docs/" + h.Slug + frag
		}
	}
	if rest, ok := strings.CutPrefix(target, "docs/site/"); ok {
		if image, ok := strings.CutPrefix(rest, "images/"); ok {
			return "/docs/images/" + image
		}
		if slug := strings.TrimSuffix(rest, ".md"); s.Pages[slug] != nil {
			return docHref(slug) + frag
		}
	}
	return repoFiles + strings.TrimPrefix(target, "../") + frag
}

// docHref is a page's address; the overview is /docs itself.
func docHref(slug string) string {
	if slug == "overview" {
		return "/docs"
	}
	return "/docs/" + slug
}

var (
	docAlert = regexp.MustCompile(`<blockquote>\s*<p>\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*`)
	docImage = regexp.MustCompile(`<img src="/docs/images/([a-z0-9-]+\.png)"`)
)

func (s *docSite) render(p *docPage, files fs.FS) renderedDoc {
	d := renderDoc(p.Markdown, func(dest string, ids map[string]bool) string { return s.link(p, dest, ids) })
	// GitHub's alerts, so a page reads the same there.
	d.HTML = docAlert.ReplaceAllStringFunc(d.HTML, func(m string) string {
		kind := strings.ToLower(docAlert.FindStringSubmatch(m)[1])
		return `<blockquote class="alert ` + kind + `"><p><strong>` + capitalized(kind) + `</strong></p><p>`
	})
	// A picture keeps its place while it loads.
	d.HTML = docImage.ReplaceAllStringFunc(d.HTML, func(m string) string {
		content, err := fs.ReadFile(files, "site/images/"+docImage.FindStringSubmatch(m)[1])
		must(err)
		size, _, err := image.DecodeConfig(bytes.NewReader(content))
		must(err)
		return fmt.Sprintf(`%s width="%d" height="%d" loading="lazy"`, m, size.Width, size.Height)
	})
	// A heading that moved to its own page keeps its address here.
	d.HTML += s.movedFrom(p.Slug)
	return d
}

func capitalized(v string) string { return strings.ToUpper(v[:1]) + v[1:] }

// movedFrom lists the headings a handbook gave to other pages, each under
// its old id: a browser never sends the fragment, so no redirect can.
func (s *docSite) movedFrom(slug string) string {
	var rows strings.Builder
	for _, from := range slices.Sorted(maps.Keys(s.Moved)) {
		page, id, _ := strings.Cut(from, "#")
		to := s.Pages[strings.Split(s.Moved[from], "#")[0]]
		if page != slug || to == nil {
			continue
		}
		fmt.Fprintf(&rows, `<li id="%s"><a data-moved href="/docs/%s">%s</a></li>`, id, html.EscapeString(s.Moved[from]), html.EscapeString(to.Title+" ("+strings.ReplaceAll(id, "-", " ")+")"))
	}
	if rows.Len() == 0 {
		return ""
	}
	return `<h2 id="moved-to-their-own-pages">Moved to their own pages</h2><ul>` + rows.String() + `</ul>`
}

// ---- Search ----

// docEntry is a part of a page, from one heading to the next.
type docEntry struct {
	page             *docPage
	id, heading, txt string
	low              string // txt in lower case, for matching
}

var (
	docHeading = regexp.MustCompile(`(?s)<h[234] id="([^"]*)">(.*?)</h[234]>`)
	docTag     = regexp.MustCompile(`<[^>]*>`)
	docSpace   = regexp.MustCompile(`\s+`)
)

func plainText(h string) string {
	return strings.TrimSpace(docSpace.ReplaceAllString(html.UnescapeString(docTag.ReplaceAllString(h, " ")), " "))
}

// spaceBefore is what taking a tag out leaves before a comma or a period.
var spaceBefore = regexp.MustCompile(` ([,.:;)])( |$)`)

func indexPage(p *docPage) []docEntry {
	out := []docEntry{}
	add := func(id, heading, body string) {
		text := spaceBefore.ReplaceAllString(plainText(body), "${1}${2}")
		out = append(out, docEntry{page: p, id: id, heading: heading, txt: text, low: strings.ToLower(text)})
	}
	marks := docHeading.FindAllStringSubmatchIndex(p.HTML, -1)
	end := len(p.HTML)
	if len(marks) > 0 {
		end = marks[0][0]
	}
	add("", "", p.Description+" "+p.HTML[:end])
	for i, m := range marks {
		end = len(p.HTML)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		add(p.HTML[m[2]:m[3]], plainText(p.HTML[m[4]:m[5]]), p.HTML[m[1]:end])
	}
	return out
}

type docHit struct {
	Title   string `json:"title"`
	Heading string `json:"heading,omitempty"`
	URL     string `json:"url"`
	Excerpt string `json:"excerpt"`
	score   int
}

// docSearchLimit is how many parts of pages a search answers.
const docSearchLimit = 20

// search finds the parts that hold every word of q. A word in a title counts
// most, then one in a heading, then one in the text.
func (s *docSite) search(q string) []docHit {
	words := strings.Fields(strings.ToLower(q))
	hits := []docHit{}
	if len(words) == 0 || len(q) > 200 {
		return hits
	}
	phrase := strings.Join(words, " ")
	single := func(s string) string { return strings.TrimSuffix(s, "s") }
	for _, e := range s.index {
		title, heading := strings.ToLower(e.page.Title), strings.ToLower(e.heading)
		score := 0
		for _, w := range words {
			got := 0
			if strings.Contains(heading, w) {
				got += 20
			}
			if e.id == "" && strings.Contains(title, w) {
				got += 30
			}
			if n := strings.Count(e.low, w); n > 0 {
				got += 1 + min(n, 5)
			}
			if got == 0 {
				score = 0
				break
			}
			score += got
		}
		if score == 0 {
			continue
		}
		// "theme" finds the page Themes, then the headings with that name.
		if e.id == "" && single(title) == single(phrase) {
			score += 150
		} else if heading == phrase {
			score += 100
		}
		// An error message pasted in full finds the place that explains it.
		near := words[0]
		if len(words) > 1 && strings.Contains(e.low, phrase) {
			score, near = score+80, phrase
		}
		hits = append(hits, docHit{Title: e.page.Title, Heading: e.heading, URL: docAnchor(e), Excerpt: excerpt(e.txt, e.low, near), score: score})
	}
	slices.SortStableFunc(hits, func(a, b docHit) int { return b.score - a.score })
	return hits[:min(len(hits), docSearchLimit)]
}

func docAnchor(e docEntry) string {
	if e.id == "" {
		return docHref(e.page.Slug)
	}
	return docHref(e.page.Slug) + "#" + e.id
}

// excerpt is about 160 characters of text around word.
func excerpt(text, low, word string) string {
	const width = 160
	at := 0
	if len(low) == len(text) {
		at = max(strings.Index(low, word), 0)
	}
	from := max(at-width/4, 0)
	if from > 0 {
		if space := strings.IndexByte(text[from:], ' '); space >= 0 {
			from += space + 1
		}
	}
	out := text[from:]
	if len(out) > width {
		cut := strings.LastIndexByte(out[:width], ' ')
		if cut < 1 {
			cut = width
		}
		out = strings.ToValidUTF8(out[:cut], "") + " ..."
	}
	if from > 0 {
		out = "... " + out
	}
	return out
}

// ---- Pages ----

// docsPages serves the documentation. The main site and the docs container
// (carrel -docs) both use it, so it needs no store and no issuer: nav is the
// top right for a request.
type docsPages struct {
	look *theme
	nav  func(r *http.Request) string
}

func (d docsPages) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /docs", d.page)
	mux.HandleFunc("GET /docs/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/docs/" {
			http.Redirect(w, r, "/docs", http.StatusMovedPermanently)
			return
		}
		d.notFound(w, r)
	})
	mux.HandleFunc("GET /docs/{slug}", d.page)
	mux.HandleFunc("GET /docs/{section}/{slug}", d.page)
	mux.HandleFunc("GET /docs/search", d.search)
	mux.HandleFunc("GET /docs/llms.txt", d.llms)
	mux.HandleFunc("GET /docs/llms-full.txt", d.llmsFull)
	mux.HandleFunc("GET /llms.txt", d.llms)
	mux.HandleFunc("GET /docs/images/{name}", d.image)
	mux.HandleFunc("GET /docs/assets/{name}", d.asset)
}

// DocsHandler is carrel -docs: the documentation alone, from this binary,
// with no configuration, no secret and no database. It runs beside the main
// site, so the pages are the latest release's whatever the main site runs.
func DocsHandler() http.Handler {
	mux := http.NewServeMux()
	docsPages{nav: func(r *http.Request) string {
		nav := navLink("/docs", "Docs", true) + navLink("/self-host", "Self-host", false)
		// The session belongs to the main site at the same address: this
		// process sees that there is a cookie, and cannot read it.
		if sessionID(r) != "" {
			return nav + signOutLink
		}
		return nav + navLink("/signin", "Sign in", false)
	}}.routes(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		health := Build()
		health["status"], health["service"] = "ok", "carrel-docs"
		jsonResponse(w, 200, health)
	})
	return mux
}

// page is /docs and every page under it. The .md address and a client that
// asks for text/markdown get the Markdown.
func (d docsPages) page(w http.ResponseWriter, r *http.Request) {
	site := docsSite()
	slug := r.PathValue("slug")
	if section := r.PathValue("section"); section != "" {
		slug = section + "/" + slug
	}
	name, asMarkdown := strings.CutSuffix(slug, ".md")
	if name == "" {
		name = "overview"
	}
	p := site.Pages[name]
	switch {
	case p == nil:
		d.notFound(w, r)
	case slug == "overview":
		http.Redirect(w, r, "/docs", http.StatusMovedPermanently)
	case asMarkdown || strings.Contains(r.Header.Get("Accept"), "text/markdown"):
		markdownResponse(w, p.markdownPage())
	default:
		w.Header().Set("Vary", "Accept")
		d.write(w, r, 200, p.Title, name, d.article(site, p), p.Contents)
	}
}

func markdownResponse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Vary", "Accept")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(body))
}

// markdownPage is the page for an agent: what it is, then its text.
func (p *docPage) markdownPage() string {
	if strings.HasPrefix(p.Markdown, "# ") {
		return p.Markdown
	}
	return "# " + p.Title + "\n\n> " + p.Description + "\n\nCarrel v" + Version + "\n\n" + p.Markdown
}

func (d docsPages) article(site *docSite, p *docPage) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<p class="muted docs-kicker">%s</p><h1 class="headline">%s</h1><p class="subtitle">%s</p>`, html.EscapeString(p.kicker()), html.EscapeString(p.Title), html.EscapeString(p.Description))
	md := "/docs/" + p.Slug + ".md"
	fmt.Fprintf(&b, `<p class="docs-tools"><button class="cornerlink" type="button" data-copy-page="%[1]s" hidden><span class="label">Copy page</span></button><a class="cornerlink" href="%[1]s"><span class="label">Markdown</span></a></p>`, md)
	b.WriteString(`<div class="page-text">` + p.HTML + `</div>`)
	b.WriteString(`<footer class="docs-foot">`)
	at := slices.Index(site.Order, p)
	b.WriteString(`<nav class="docs-next" aria-label="Previous and next">`)
	if at > 0 {
		b.WriteString(nextLink("Previous", site.Order[at-1]))
	}
	if at < len(site.Order)-1 {
		b.WriteString(nextLink("Next", site.Order[at+1]))
	}
	b.WriteString(`</nav><p class="muted">`)
	if p.Verified != "" {
		b.WriteString("Every step run on " + html.EscapeString(p.Verified) + ". ")
	}
	fmt.Fprintf(&b, `These pages are for Carrel v%s.</p><p class="docs-links"><a href="https://github.com/zyx-tw/carrel/edit/main/%s">Edit this page</a><a href="https://github.com/zyx-tw/carrel/issues/new?title=%s">Report a problem</a></p></footer>`,
		Version, html.EscapeString(p.File), html.EscapeString(strings.ReplaceAll("docs: "+p.Title+": ", " ", "%20")))
	return b.String()
}

// kicker is the line above the title: the section, and who the page is for
// when the section does not say it.
func (p *docPage) kicker() string {
	if p.Audience != "" {
		return p.Section + ", for " + p.Audience
	}
	return p.Section
}

func nextLink(label string, p *docPage) string {
	return `<a class="` + strings.ToLower(label) + `" href="` + docHref(p.Slug) + `"><span class="muted">` + label + `</span><span class="name">` + html.EscapeString(p.Title) + `</span></a>`
}

func (d docsPages) write(w http.ResponseWriter, r *http.Request, status int, title, current, article string, contents []crumb) {
	site := docsSite()
	var side, toc strings.Builder
	for _, section := range site.Sections {
		side.WriteString(`<section><h2 class="section-title"><span class="name">` + html.EscapeString(section.Title) + `</span></h2><ul>`)
		for _, slug := range section.Pages {
			attr := ""
			if slug == current {
				attr = ` aria-current="page"`
			}
			side.WriteString(`<li><a href="` + docHref(slug) + `"` + attr + `>` + html.EscapeString(site.Pages[slug].Title) + `</a></li>`)
		}
		side.WriteString(`</ul></section>`)
	}
	if len(contents) > 1 {
		toc.WriteString(`<nav class="docs-toc" aria-label="On this page"><h2 class="section-title"><span class="name">On this page</span></h2><ul>`)
		for _, c := range contents {
			toc.WriteString(`<li><a href="` + html.EscapeString(c.Href) + `">` + html.EscapeString(c.Label) + `</a></li>`)
		}
		toc.WriteString(`</ul></nav>`)
	}
	trail := []crumb{{Label: "Docs"}}
	if current != "overview" {
		trail = []crumb{{Href: "/docs", Label: "Docs"}, {Label: title}}
	}
	q := html.EscapeString(r.URL.Query().Get("q"))
	writePage(w, d.look, sitePage{English: true, Status: status, Title: title + " | Carrel docs", Trail: trail, Nav: d.nav(r), MainClass: "docs", Assets: "/docs/assets/", Script: "/docs/assets/docs.js?v=" + webVersion,
		Head: `<link rel="alternate" type="text/markdown" href="/docs/` + current + `.md">`,
		Main: `<details class="docs-side"><summary class="btn outline">All pages</summary><div class="docs-side-body">` +
			`<form class="docs-search" role="search" action="/docs/search"><label class="field"><span class="sr-only">Search the docs</span><input type="search" name="q" placeholder="Search" autocomplete="off" maxlength="200" value="` + q + `"></label><div class="window" hidden></div></form>` +
			`<nav aria-label="Documentation">` + side.String() + `</nav></div></details>` +
			`<article class="docs-page">` + article + `</article>` + toc.String()})
}

// search is /docs/search?q=: a page for a person, JSON for a script.
func (d docsPages) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	hits := docsSite().search(q)
	w.Header().Set("Vary", "Accept")
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		jsonResponse(w, 200, D{"query": q, "results": hits})
		return
	}
	var b strings.Builder
	b.WriteString(`<h1 class="headline">Search</h1>`)
	switch {
	case q == "":
		b.WriteString(`<p class="subtitle">Type a word, a tool name or an error message.</p>`)
	case len(hits) == 0:
		b.WriteString(`<p class="subtitle">No page has every word of "` + html.EscapeString(q) + `". Try fewer words.</p>`)
	default:
		b.WriteString(`<p class="subtitle">Results for "` + html.EscapeString(q) + `"</p><ul class="rows docs-results">`)
		for _, h := range hits {
			title := h.Title
			if h.Heading != "" {
				title += ": " + h.Heading
			}
			b.WriteString(`<li><a class="row link" href="` + html.EscapeString(h.URL) + `"><span class="grow"><span class="name">` + html.EscapeString(title) + `</span><span class="sub">` + html.EscapeString(h.Excerpt) + `</span></span></a></li>`)
		}
		b.WriteString(`</ul>`)
	}
	d.write(w, r, 200, "Search", "search", b.String(), nil)
}

func (d docsPages) notFound(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.Header.Get("Accept"), "text/markdown") || strings.HasSuffix(r.URL.Path, ".md") {
		http.Error(w, "No such page. The list of pages is /docs/llms.txt", http.StatusNotFound)
		return
	}
	d.write(w, r, http.StatusNotFound, "Not found", "", `<h1 class="headline">No such page</h1><p class="subtitle">Search for it, or pick a page from the list.</p>`, nil)
}

// llms is the list of pages for an agent, in the form of llmstxt.org.
func (d docsPages) llms(w http.ResponseWriter, _ *http.Request) {
	site := docsSite()
	var b strings.Builder
	b.WriteString("# Carrel documentation\n\n> Carrel turns Proxmox VE hosts into a platform where people and their agents create machines, names and apps through one MCP server.\n\n")
	fmt.Fprintf(&b, "These pages are for Carrel v%s. Each address ends in .md for Markdown. Search: /docs/search?q=<words> with Accept: application/json. Everything in one file: /docs/llms-full.txt.\n", Version)
	for _, section := range site.Sections {
		b.WriteString("\n## " + section.Title + "\n\n")
		for _, slug := range section.Pages {
			p := site.Pages[slug]
			b.WriteString("- [" + p.Title + "](/docs/" + slug + ".md): " + p.Description + "\n")
		}
	}
	textResponse(w, b.String())
}

func (d docsPages) llmsFull(w http.ResponseWriter, _ *http.Request) {
	var b strings.Builder
	for _, p := range docsSite().Order {
		b.WriteString(p.markdownPage() + "\n\n")
	}
	textResponse(w, b.String())
}

func textResponse(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(body))
}

func (d docsPages) image(w http.ResponseWriter, r *http.Request) {
	content, err := docs.Site.ReadFile("site/images/" + r.PathValue("name"))
	if err != nil || !strings.HasSuffix(r.PathValue("name"), ".png") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(content)
}

// asset is the pages' own copy of the style, the scripts and the fonts:
// beside an older main site, /web/ and /fonts/ hold that release's.
func (d docsPages) asset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	style := ""
	switch {
	case name == "theme.css":
		style = d.look.orDefault().css
	case name == "app.css":
		content, err := webAssets.ReadFile("web/app.css")
		must(err)
		style = string(content)
	case strings.HasSuffix(name, ".woff2"):
		serveFont(w, r)
		return
	default:
		serveWebAsset(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(strings.ReplaceAll(style, "url(/fonts/", "url(/docs/assets/")))
}
