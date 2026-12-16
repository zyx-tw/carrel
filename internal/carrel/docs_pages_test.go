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

var (
	hrefs  = regexp.MustCompile(`href="([^"]*)"`)
	idAttr = regexp.MustCompile(`id="([^"]*)"`)
)

// Self-host is one button: the prompt carries the download, its check, the
// disk the person confirms, the claim code and the last check.
func TestSelfHostIsOneButton(t *testing.T) {
	app, _ := noMachinesApp(t)
	body := requestApp(app, "GET", "/self-host", "", map[string]string{"Host": "carrel.test"}).Body.String()
	if strings.Count(body, "<button") != 1 || strings.Contains(body, "page-text") {
		t.Fatalf("self-host is more than its button: %s", body)
	}
	prompt := selfHostPrompt("https://carrel.test")
	for _, want := range []string{installImage + ".sha256", "serial", "Never guess", "claim code", "org_create", "/v1/orgs/<organization name>/check", "whoami"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the self-host prompt has no %q: %s", want, prompt)
		}
	}
	if !strings.Contains(body, html.EscapeString(prompt)) {
		t.Fatal("the button does not copy the prompt")
	}
}

// An organization's site has no documentation pages: they live on the main site.
func TestAnOrganizationHasNoHandbookPages(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	for _, path := range []string{"/docs", "/docs/operate/themes", "/llms.txt", "/self-host"} {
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
