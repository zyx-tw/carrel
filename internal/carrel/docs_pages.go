package carrel

import (
	"bytes"
	"html"
	"net/http"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"

	"github.com/zyx-tw/carrel/docs"
)

// The Markdown in docs/ is the only source of the documentation pages
// (docs_site.go); raw HTML in it is not rendered.

// repoFiles is where a link to a file of the repository that is not a page
// goes.
const repoFiles = "https://github.com/zyx-tw/carrel/blob/main/"

// installImage is the latest release's install image, which
// scripts/release-install-image.sh names the same in every release.
const installImage = "https://github.com/zyx-tw/carrel/releases/latest/download/carrel-installer-amd64.iso"

type handbook struct {
	Slug, File, Title, Description, Source string
}

var handbooks = []handbook{
	{"member-guide", "member-guide.md", "Member guide", "The parts of the member guide that have no page of their own yet.", docs.MemberGuide},
	{"operator-handbook", "operator-handbook.md", "Operator handbook", "The parts of the operator handbook that have no page of their own yet.", docs.OperatorHandbook},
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

type renderedDoc struct {
	Title    string
	HTML     string
	Contents []crumb // the level-2 headings: id and text
}

// renderDoc renders Markdown. The first level-1 heading becomes the title
// and is left out of the body. link gives each link and image its address;
// ids are the heading ids on the page.
func renderDoc(src string, link func(dest string, ids map[string]bool) string) renderedDoc {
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
		label := strings.ReplaceAll(string(h.Lines().Value(source)), "`", "")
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
		if !entering {
			return ast.WalkContinue, nil
		}
		switch l := n.(type) {
		case *ast.Link:
			l.Destination = []byte(link(string(l.Destination), ids))
		case *ast.Image:
			l.Destination = []byte(link(string(l.Destination), ids))
		}
		return ast.WalkContinue, nil
	})
	var b bytes.Buffer
	_ = markdown.Renderer().Render(&b, source, doc)
	out.HTML = b.String()
	return out
}

// productNav is the top right of every main-site page.
func productNav(who D, current string) string {
	nav := navLink("/docs", "Docs", current == "/docs") + navLink("/self-host", "Self-host", current == "/self-host")
	if who == nil {
		return nav + navLink("/signin", "Sign in", false)
	}
	if boolean(who["admin"]) {
		nav += navLink("/admin", "Admin", current == "/admin" || strings.HasPrefix(current, "/admin/"))
	}
	return nav + navLink("/status", "Status", current == "/status") + signOutLink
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

// selfHost is /self-host: one button that copies a prompt, and the
// person's own agent does the install with them (12-08: the steps and the
// download live in the prompt, not on the page).
func (o *OAuth) selfHost(w http.ResponseWriter, r *http.Request) {
	writePage(w, o.Theme, sitePage{Title: "Self-host | Carrel", Trail: []crumb{{Label: "Self-host"}}, Nav: productNav(o.visitor(r), "/self-host"),
		MainClass: "home", Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="first"><h1 class="headline">Self-host</h1><div class="actions">` +
			`<button class="btn default" type="button" data-copy="` + html.EscapeString(selfHostPrompt(o.Origin)) + `"><span class="label">Copy prompt for your AI agent</span><span class="hint" aria-live="polite"></span></button>` +
			`</div></div>`})
}

// selfHostPrompt asks an agent to install a site from the stick with the
// person, as the operator handbook's "Install from a stick" does it. The
// agent stops only where a person must decide or put a hand on the machine.
func selfHostPrompt(origin string) string {
	main := strings.TrimRight(origin, "/")
	return strings.Join([]string{
		"Help me install a Carrel site of my own on a blank machine, from start to finish. Do every step you can yourself. Stop and ask me only to choose a disk, before anything erases a disk, and when a hand is needed at the machine (power, boot menu, typing on its screen).",
		"1. Download " + installImage + " and " + installImage + ".sha256, then check the image against it (sha256sum -c, or shasum -a 256 -c on macOS). Stop if it does not print OK.",
		"2. List this computer's disks with size, model and serial. Ask me which one is the USB stick, and have me confirm it by its serial. Never guess. Then write the image to it raw (dd, or the DD image mode of a writing tool), which erases the stick. Rufus in ISO mode and Ventoy make a stick that does not start.",
		"3. Ask me for the claim code. The admin of " + main + " gives it for the organization's name and the https address the machine will serve, and it works for 7 days. If you are connected to Carrel at " + main + "/mcp as an admin, its org_create tool gives it.",
		"4. Tell me how to start the machine from the stick. Its screen asks for the claim code, a Cloudflare API token with Zone Read and DNS Edit on the zone of that address, and a root password of 12 characters or more, typed twice. Then it lists the machine's disks: have me read them to you, and pick the one to erase with me by its serial. I type its name (sda, nvme0n1). Only that disk is erased.",
		"5. The machine restarts once and installs by itself. Its screen ends with \"carrel answers at\" the address, and the machine's IP. If the address does not resolve to that IP yet, help me add the DNS record. If a step fails, its screen says which, and /var/log/carrel-first-boot.log has the reason.",
		"6. Ask " + main + " to check the site from outside: GET " + main + "/v1/orgs/<organization name>/check. It checks DNS, port 443, the certificate and /healthz in order; fix each check that is not ok by its fix, and ask again until live is true (at most once in 10 seconds). Then add the MCP server \"carrel\" at the address's /mcp to your own configuration, sign me in with OAuth, and call its whoami tool.",
		"The full steps are in the operator handbook: " + main + "/docs/operator-handbook#install-from-a-stick",
	}, "\n\n")
}
