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
	for _, want := range []string{installImage + ".sha256", "serial", "Never guess", "claim code", "carrel-setup --claim <code>", "/v1/orgs/<organization name>/check", "whoami"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the self-host prompt has no %q: %s", want, prompt)
		}
	}
	if !strings.Contains(body, html.EscapeString(prompt)) {
		t.Fatal("the button does not copy the prompt")
	}
}

// The prompt names every question the stick's screen asks, by its label, and
// gives the claim code to carrel-setup after the install (#1821).
func TestTheSelfHostPromptMatchesTheStick(t *testing.T) {
	script, err := os.ReadFile("../../scripts/carrel-installer.py")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(string(script), "\nFIELDS = [\n")
	block, _, _ := strings.Cut(rest, "\n]\n")
	labels := regexp.MustCompile(`(?m)^    \("[a-z_]+", "([^"]+)"`).FindAllStringSubmatch(block, -1)
	if len(labels) == 0 {
		t.Fatal("no questions found in scripts/carrel-installer.py")
	}
	prompt := selfHostPrompt("https://carrel.test")
	_, after, _ := strings.Cut(prompt, "Its screen asks for ")
	asked, _, _ := strings.Cut(after, "It asks for nothing else.")
	for _, label := range labels {
		if !strings.Contains(asked, `"`+label[1]+`"`) {
			t.Fatalf("the prompt does not name the question %q: %s", label[1], asked)
		}
	}
	if n := strings.Count(asked, `"`) / 2; n != len(labels) {
		t.Fatalf("the prompt names %d questions, the stick asks %d: %s", n, len(labels), asked)
	}
	if strings.Index(prompt, "claim code") < strings.Index(prompt, "carrel answers at") {
		t.Fatal("the prompt asks for the claim code before the install ends")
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
