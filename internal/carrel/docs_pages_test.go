package carrel

import (
	"html"
	"net/http"
	"os"
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestADocLinkPointsAtAPageOrTheRepository(t *testing.T) {
	ids := map[string]bool{"here": true}
	for dest, want := range map[string]string{
		"https://example.org/x":            "https://example.org/x",
		"#here":                            "#here",
		"#elsewhere":                       "/docs/operator-handbook#elsewhere",
		"operator-handbook.md":             "/docs/operator-handbook",
		"member-guide.md#events":           "/docs/member-guide#events",
		"evaluations/2026-10-01-intent.md": repoFiles + "docs/evaluations/2026-10-01-intent.md",
		"../sites/example/README.md#no-public-address": repoFiles + "sites/example/README.md#no-public-address",
		"../AGENTS.md": repoFiles + "AGENTS.md",
	} {
		if got := docLink(dest, ids); got != want {
			t.Errorf("docLink(%q) = %q, want %q", dest, got, want)
		}
	}
}

var (
	hrefs  = regexp.MustCompile(`href="([^"]*)"`)
	idAttr = regexp.MustCompile(`id="([^"]*)"`)
)

// The main site shows the handbooks and the self-host steps as pages, and
// every link inside a page lands on a heading that exists.
func TestTheHandbooksAreMainSitePages(t *testing.T) {
	app, _ := noMachinesApp(t)
	host := map[string]string{"Host": "carrel.test"}
	pages := map[string]string{}
	for _, path := range []string{"/docs", "/docs/member-guide", "/docs/operator-handbook", "/self-host"} {
		w := requestApp(app, "GET", path, "", host)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `<h1 class="headline">`) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("%s: %d %s", path, w.Code, body)
		}
		if !strings.Contains(body, `href="/docs"`) || !strings.Contains(body, `href="/self-host"`) || !strings.Contains(body, `href="/signin"`) {
			t.Fatalf("%s has no Docs, Self-host and Sign in: %s", path, body)
		}
		if strings.Contains(body, " style=") {
			t.Fatalf("%s has an inline style, which the CSP blocks", path)
		}
		pages[path] = body
	}
	// Self-host is one button: the prompt carries the download, its check,
	// the disk the person confirms, the claim code and the last check.
	if strings.Count(pages["/self-host"], "<button") != 1 || strings.Contains(pages["/self-host"], "page-text") {
		t.Fatalf("self-host is more than its button: %s", pages["/self-host"])
	}
	prompt := selfHostPrompt("https://carrel.test")
	for _, want := range []string{installImage + ".sha256", "serial", "Never guess", "claim code", "org_create", "/v1/orgs/<organization name>/check", "whoami"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the self-host prompt has no %q: %s", want, prompt)
		}
	}
	if !strings.Contains(pages["/self-host"], html.EscapeString(prompt)) {
		t.Fatal("the button does not copy the prompt")
	}
	idsOf := func(body string) map[string]bool {
		ids := map[string]bool{}
		for _, m := range idAttr.FindAllStringSubmatch(body, -1) {
			ids[m[1]] = true
		}
		return ids
	}
	for path, body := range pages {
		for _, m := range hrefs.FindAllStringSubmatch(body, -1) {
			href := strings.ReplaceAll(m[1], "&amp;", "&")
			page, frag, _ := strings.Cut(href, "#")
			if page == "" {
				page = path
			}
			if !strings.HasPrefix(page, "/docs") && page != "/self-host" {
				continue
			}
			target, ok := pages[page]
			if !ok {
				t.Errorf("%s links to %s, which is not a page", path, href)
				continue
			}
			if frag != "" && !idsOf(target)[frag] {
				t.Errorf("%s links to %s, which has no heading %q", path, href, frag)
			}
		}
	}
	if w := requestApp(app, "GET", "/docs/nothing", "", host); w.Code != 404 {
		t.Fatalf("/docs/nothing: %d", w.Code)
	}
}

// An organization's site has no handbook pages: they live on the main site.
func TestAnOrganizationHasNoHandbookPages(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	for _, path := range []string{"/docs", "/self-host"} {
		if w := requestApp(app, "GET", path, "", map[string]string{"Host": "carrel.test"}); w.Code != http.StatusNotFound {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
}

// The Download ISO button names the file the release workflow uploads.
func TestTheDownloadIsTheFileTheReleaseUploads(t *testing.T) {
	script, err := os.ReadFile("../../scripts/release-install-image.sh")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := os.ReadFile("../../.github/workflows/release-please.yml")
	if err != nil {
		t.Fatal(err)
	}
	name := path.Base(installImage)
	if !strings.Contains(string(script), "\nname="+name+"\n") || !strings.Contains(string(workflow), "/"+name+`"`) || !strings.Contains(string(workflow), "/"+name+`.sha256"`) {
		t.Fatalf("the release does not upload %s and its .sha256", name)
	}
}
