package carrel

import (
	"bytes"
	"html"
	"net/http"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	"github.com/zyx-tw/carrel/docs"
)

// The main site shows the handbooks as pages: /docs lists them, /docs/<slug>
// renders one, and /self-host is the install part of the operator handbook.
// The Markdown in docs/ is the only source; raw HTML in it is not rendered.

// repoFiles is where a link to a file of the repository that is not a page
// goes.
const repoFiles = "https://github.com/zyx-tw/carrel/blob/main/"

// releases is the latest release; installImage is its install image, which
// scripts/release-install-image.sh names the same in every release.
const (
	releases     = "https://github.com/zyx-tw/carrel/releases/latest"
	installImage = releases + "/download/carrel-installer-amd64.iso"
)

type handbook struct {
	Slug, File, Title, Source string
}

var handbooks = []handbook{
	{"member-guide", "member-guide.md", "Member guide", docs.MemberGuide},
	{"operator-handbook", "operator-handbook.md", "Operator handbook", docs.OperatorHandbook},
}

func handbookBySlug(slug string) *handbook {
	for i := range handbooks {
		if handbooks[i].Slug == slug {
			return &handbooks[i]
		}
	}
	return nil
}

var markdown = goldmark.New(
	// GFM, with table alignment as an attribute: the pages' CSP has no
	// inline styles.
	goldmark.WithExtensions(extension.Linkify, extension.Strikethrough, extension.TaskList,
		extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute))),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

// docLink points a link of a handbook at its page on this site, or at the
// file in the repository. ids are the heading ids on the rendered page; a
// fragment that is not one of them goes to the operator handbook, which is
// where a part of it shown alone came from.
func docLink(dest string, ids map[string]bool) string {
	if strings.Contains(dest, "://") || strings.HasPrefix(dest, "mailto:") {
		return dest
	}
	file, frag, _ := strings.Cut(dest, "#")
	if frag != "" {
		frag = "#" + frag
	}
	if file == "" {
		if ids[strings.TrimPrefix(frag, "#")] {
			return frag
		}
		return "/docs/operator-handbook" + frag
	}
	p := path.Clean(path.Join("docs", file))
	for _, h := range handbooks {
		if p == "docs/"+h.File {
			return "/docs/" + h.Slug + frag
		}
	}
	return repoFiles + strings.TrimPrefix(p, "../") + frag
}

type renderedDoc struct {
	Title    string
	HTML     string
	Contents []crumb // the level-2 headings: id and text
}

// renderDoc renders Markdown. The first level-1 heading becomes the title
// and is left out of the body.
func renderDoc(src string) renderedDoc {
	source := []byte(src)
	doc := markdown.Parser().Parse(text.NewReader(source))
	out := renderedDoc{}
	ids := map[string]bool{}
	var drop []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		h, ok := n.(*ast.Heading)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		id := ""
		if v, ok := h.AttributeString("id"); ok {
			if b, ok := v.([]byte); ok {
				id = string(b)
			}
		}
		ids[id] = true
		label := string(h.Lines().Value(source))
		switch {
		case h.Level == 1 && out.Title == "":
			out.Title = label
			drop = append(drop, h)
		case h.Level == 2:
			out.Contents = append(out.Contents, crumb{Href: "#" + id, Label: label})
		}
		return ast.WalkSkipChildren, nil
	})
	for _, n := range drop {
		n.Parent().RemoveChild(n.Parent(), n)
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			l.Destination = []byte(docLink(string(l.Destination), ids))
		}
		return ast.WalkContinue, nil
	})
	var b bytes.Buffer
	_ = markdown.Renderer().Render(&b, source, doc)
	out.HTML = b.String()
	return out
}

// handbookSections is the part of a handbook from each named level-2
// heading to the next one, in order.
func handbookSections(src string, headings ...string) string {
	var b strings.Builder
	lines := strings.SplitAfter(src, "\n")
	for _, want := range headings {
		in, fence := false, false
		for _, line := range lines {
			if strings.HasPrefix(line, "```") {
				fence = !fence
			}
			if !fence && strings.HasPrefix(line, "## ") {
				in = strings.TrimSpace(line) == "## "+want
			}
			if in {
				b.WriteString(line)
			}
		}
	}
	return b.String()
}

// productNav is the top right of every main-site page.
func productNav(who D, current string) string {
	nav := navLink("/docs", "Docs", current == "/docs") + navLink("/self-host", "Self-host", current == "/self-host")
	if who == nil {
		return nav + navLink("/signin", "Sign in", false)
	}
	if boolean(who["admin"]) {
		nav += navLink("/admin", "Admin", current == "/admin")
	}
	return nav + signOutLink
}

// visitor is the signed-in person of a public page, or nil. A page that
// anyone may read does not fail when the issuer does not answer.
func (o *OAuth) visitor(r *http.Request) D {
	if sessionID(r) == "" {
		return nil
	}
	who, err := o.sessionWho(r)
	if err != nil {
		return nil
	}
	return who
}

func contentsList(items []crumb) string {
	var b strings.Builder
	b.WriteString(`<nav class="contents" aria-label="Contents"><h2 class="section-title"><span class="name">Contents</span></h2><ol>`)
	for _, c := range items {
		b.WriteString(`<li><a href="` + html.EscapeString(c.Href) + `">` + html.EscapeString(c.Label) + `</a></li>`)
	}
	b.WriteString(`</ol></nav>`)
	return b.String()
}

// docsIndex is /docs: the handbooks, one row each.
func (o *OAuth) docsIndex(w http.ResponseWriter, r *http.Request) {
	var rows strings.Builder
	for _, h := range handbooks {
		rows.WriteString(`<li><a class="row link" href="/docs/` + h.Slug + `"><span class="grow name">` + html.EscapeString(h.Title) + `</span><span class="muted" aria-hidden="true">→</span></a></li>`)
	}
	writePage(w, "", sitePage{Title: "Docs | Carrel", Trail: []crumb{{Label: "Docs"}}, Nav: productNav(o.visitor(r), "/docs"),
		Main: `<h1 class="headline">Docs</h1><ul class="rows">` + rows.String() + `</ul>`})
}

// docsPage is /docs/<slug>: one handbook, with its contents first.
func (o *OAuth) docsPage(w http.ResponseWriter, r *http.Request) {
	h := handbookBySlug(r.PathValue("slug"))
	if h == nil {
		o.notFound(w)
		return
	}
	d := renderDoc(h.Source)
	writePage(w, "", sitePage{Title: h.Title + " | Carrel", Trail: []crumb{{Href: "/docs", Label: "Docs"}, {Label: h.Title}},
		Nav: productNav(o.visitor(r), "/docs"), MainClass: "doc",
		Main: `<h1 class="headline">` + html.EscapeString(h.Title) + `</h1>` + contentsList(d.Contents) + `<article class="page-text">` + d.HTML + `</article>`})
}

// selfHost is /self-host: how to install a site of your own, from the
// operator handbook.
func (o *OAuth) selfHost(w http.ResponseWriter, r *http.Request) {
	d := renderDoc(handbookSections(docs.OperatorHandbook, "Install from a stick", "Install with no one at the machine"))
	writePage(w, "", sitePage{Title: "Self-host | Carrel", Trail: []crumb{{Label: "Self-host"}}, Nav: productNav(o.visitor(r), "/self-host"), MainClass: "doc",
		Main: `<h1 class="headline">Self-host</h1>` +
			`<div class="actions"><a class="btn default" href="` + installImage + `">Download ISO</a><a class="btn outline" href="` + releases + `">Release notes</a></div>` +
			contentsList(d.Contents) + `<article class="page-text">` + d.HTML + `</article>`})
}
