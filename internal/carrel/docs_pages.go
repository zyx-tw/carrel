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
// would go. The repository is private, so TestDocs fails on such a link: move
// what readers need into a page instead (#2046).
const repoFiles = "https://github.com/zyx-tw/carrel/blob/main/"

// installImage is this release's install image, in the public copy of the
// release files (#1996). scripts/release-install-image.sh names it the same in
// every release.
const installImage = "https://github.com/zyx-tw/carrel-dist/releases/download/v" + Version + "/carrel-installer-amd64.iso"

type handbook struct {
	Slug, File, Title, Description, Source string
}

var handbooks = []handbook{
	{"member-guide", "member-guide.md", "Member guide", "Where the parts of the member guide are now.", docs.MemberGuide},
	{"operator-handbook", "operator-handbook.md", "Operator handbook", "Where the parts of the operator handbook are now.", docs.OperatorHandbook},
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
	writePage(w, o.Theme, sitePage{English: true, Title: "Self-host | Carrel", Trail: []crumb{{Label: "Self-host"}}, Nav: productNav(o.visitor(r), "/self-host"),
		MainClass: "home", Script: "/web/home.js?v=" + webVersion,
		Main: `<div class="first"><h1 class="headline">Self-host</h1><div class="actions">` +
			`<button class="btn default" type="button" data-copy="` + html.EscapeString(selfHostPrompt(o.Origin)) + `"><span class="label">Copy prompt for your AI agent</span><span class="hint" aria-live="polite"></span></button>` +
			`</div></div>`})
}

// selfHostPrompt asks an agent to install a site from the stick with the
// person, as docs/site/install/usb-stick.md does it. The
// agent stops only where a person must decide or put a hand on the machine.
func selfHostPrompt(origin string) string {
	main := strings.TrimRight(origin, "/")
	return strings.Join([]string{
		"Help me install a Carrel site of my own on a blank machine, from start to finish. Do every step you can yourself. Stop and ask me only to choose a disk, before anything erases a disk, and when a hand is needed at the machine (power, boot menu, typing on its screen).",
		"1. Download " + installImage + " and " + installImage + ".sha256, then check the image against it (sha256sum -c, or shasum -a 256 -c on macOS). Stop if it does not print OK.",
		"2. List this computer's disks with size, model and serial. Ask me which one is the USB stick, and have me confirm it by its serial. Never guess. Then write the image to it raw (dd, or the DD image mode of a writing tool), which erases the stick. Rufus in ISO mode and Ventoy make a stick that does not start.",
		"3. Ask me for the https address the machine will serve, such as https://carrel.example.org, and help me make a Cloudflare API token with Zone Read and DNS Edit on the zone of that address. I keep the token and the password to myself and type them at the machine.",
		"4. Tell me how to start the machine from the stick. Its screen asks for \"Web address\", \"Cloudflare token\", \"Root password\" (12 characters or more) and \"Root password again\". It asks for nothing else. Then it lists the machine's disks: have me read them to you, and pick the one to erase with me by its serial. I type its name (sda, nvme0n1). Only that disk is erased.",
		"5. The machine restarts once and installs by itself. Its screen ends with \"carrel answers at\" the address, and the machine's IP. If the address does not resolve to that IP yet, help me add the DNS record. If a step fails, its screen says which, and /var/log/carrel-first-boot.log has the reason.",
		"6. Add the MCP server \"carrel\" at the address's /mcp to your own configuration, sign me in with OAuth as root with the root password, and call its whoami tool.",
		"7. Ask me if I have a claim code from the admin of " + main + ". It is optional: it ties the site to its organization on " + main + ", and the stick never asks for it. Without one, you are done. With one, its address must be the one from step 3, and it works for 7 days. Have me sign in to the machine as root and run these 2 commands. The first one saves the Cloudflare token: I paste it, then press Enter and Ctrl+D.\n" +
			"install -m 600 /dev/stdin /root/cloudflare-token\n" +
			"carrel-setup --claim <code> --cloudflare-token-file /root/cloudflare-token\n" +
			"Then check the site from outside: GET " + main + "/v1/orgs/<organization name>/check. It checks DNS, port 443, the certificate and /healthz in order; fix each check that is not ok by its fix, and ask again until live is true (at most once in 10 seconds). A site that only my own network reaches is never live there, and that is fine.",
		"The full steps: " + main + "/docs/install/usb-stick",
	}, "\n\n")
}
