package carrel

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every code the control plane fails with is on the page of error codes, and
// every code that has an HTTP status.
func TestErrorCodesAreDocumented(t *testing.T) {
	known := map[string]bool{}
	for _, e := range errorCodes {
		if known[e.code] {
			t.Errorf("%s is listed twice", e.code)
		}
		known[e.code] = true
	}
	for code := range toolStatus {
		if !known[code] {
			t.Errorf("%s has an HTTP status and no entry in errorCodes", code)
		}
	}
	files, _ := filepath.Glob("*.go")
	call := regexp.MustCompile(`\bfail\("([a-z_]+)"`)
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		must(err)
		for _, m := range call.FindAllStringSubmatch(string(src), -1) {
			if !known[m[1]] {
				t.Errorf("%s fails with %s, which has no entry in errorCodes", name, m[1])
			}
		}
	}
}

// Every key the scripts read from the site file is on its page.
func TestSiteFileKeysAreDocumented(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "docs", "site", "reference", "site-file.md"))
	must(err)
	// site is also a local name for a private site's record in these.
	other := map[string]bool{"dnat": true, "entries": true, "network_access": true, "octet": true, "tenant_n": true, "zone": true}
	read := regexp.MustCompile(`\b(?:site|config|site\(\))(?:\.get\(|\[)"([a-z_0-9]+)"`)
	for _, name := range []string{"install-network.py", "configure-nodes.py", "bootstrap-platform.py", "build-templates.py", "node-agent.py", "install.sh"} {
		src, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		must(err)
		for _, m := range read.FindAllStringSubmatch(string(src), -1) {
			if !other[m[1]] && !strings.Contains(string(page), "`"+m[1]) {
				t.Errorf("%s reads %s, which is not in site-file.md", name, m[1])
			}
		}
	}
}
