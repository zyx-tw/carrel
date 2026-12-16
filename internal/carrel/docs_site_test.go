package carrel

import (
	"encoding/json"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zyx-tw/carrel/docs"
)

func getDocs(t *testing.T, path string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	DocsHandler().ServeHTTP(w, r)
	return w
}

// Every page is in the navigation once, every image is on a page, and every
// link of every page lands on a page and a heading that exist.
func TestEveryDocsLinkLands(t *testing.T) {
	site := docsSite()
	files, images := []string{}, []string{}
	must(fs.WalkDir(docs.Site, "site", func(path string, d fs.DirEntry, err error) error {
		if strings.HasSuffix(path, ".md") {
			files = append(files, strings.TrimSuffix(strings.TrimPrefix(path, "site/"), ".md"))
		} else if strings.HasSuffix(path, ".png") {
			images = append(images, strings.TrimPrefix(path, "site/"))
		}
		return err
	}))
	listed := []string{}
	for _, p := range site.Order {
		if handbookBySlug(p.Slug) == nil {
			listed = append(listed, p.Slug)
		}
	}
	slices.Sort(files)
	slices.Sort(listed)
	if !slices.Equal(files, listed) {
		t.Fatalf("docs/site has the pages %v; nav.json lists %v", files, listed)
	}
	bodies, all := map[string]string{"/self-host": ""}, ""
	for _, p := range site.Order {
		w := getDocs(t, docHref(p.Slug))
		if w.Code != 200 || strings.Contains(w.Body.String(), " style=") || strings.Contains(w.Body.String(), "{{") {
			t.Fatalf("%s: %d, or an inline style the CSP blocks, or a part that is not filled in", p.Slug, w.Code)
		}
		bodies[docHref(p.Slug)] = w.Body.String()
		all += w.Body.String()
	}
	for _, image := range images {
		if !strings.Contains(all, `src="/docs/`+image+`" `) {
			t.Errorf("%s is on no page", image)
		}
	}
	for from, body := range bodies {
		for _, m := range hrefs.FindAllStringSubmatch(body, -1) {
			page, frag, _ := strings.Cut(strings.ReplaceAll(m[1], "&amp;", "&"), "#")
			if page == "" {
				page = from
			}
			if rest, ok := strings.CutPrefix(page, repoFiles); ok {
				if _, err := os.Stat(filepath.Join("..", "..", rest)); err != nil {
					t.Errorf("%s links to %s, which is not in the repository", from, rest)
				}
				continue
			}
			if !strings.HasPrefix(page, "/docs") || strings.HasPrefix(page, "/docs/assets/") {
				continue
			}
			target, ok := bodies[page]
			if !ok {
				if w := getDocs(t, page); w.Code != 200 {
					t.Errorf("%s links to %s: %d", from, page, w.Code)
				}
				continue
			}
			if frag != "" && !strings.Contains(target, `id="`+frag+`"`) {
				t.Errorf("%s links to %s, which has no heading %q", from, page, frag)
			}
		}
	}
}

// Addresses of v0.69.0 are in releases, issues and chats. Each handbook still
// answers, with every heading it had, or a link to where that went.
func TestOldHandbookAddressesStay(t *testing.T) {
	content, err := os.ReadFile("testdata/docs-anchors-v0.69.0.txt")
	must(err)
	for _, line := range strings.Fields(string(content)) {
		page, id, _ := strings.Cut(line, "#")
		if body := docsSite().Pages[page].HTML; !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("/docs/%s is gone: add it to docs/site/moved.json", line)
		}
	}
	for from, to := range docsSite().Moved {
		if docsSite().Pages[strings.Split(to, "#")[0]] == nil {
			t.Errorf("moved.json sends %s to %s, which is not a page", from, to)
		}
	}
}

// docs/STANDARD.md, the parts a test can see.
func TestDocsPagesKeepTheStandard(t *testing.T) {
	needs := map[string][]string{
		"task":            {"\n## Before you begin\n", "\n## Verify\n", "\n## Related\n"},
		"concept":         {"\n## Limits\n", "\n## Related\n"},
		"troubleshooting": {"**Cause**", "**Fix**", "**Verify**"},
	}
	verified := regexp.MustCompile(`^v\d+\.\d+\.\d+, \d{4}-\d\d-\d\d$`)
	for _, p := range docsSite().Order {
		if handbookBySlug(p.Slug) != nil {
			continue
		}
		for _, want := range needs[p.Type] {
			if !strings.Contains(p.Markdown, want) {
				t.Errorf("%s is a %s page with no %q", p.File, p.Type, strings.TrimSpace(want))
			}
		}
		if p.Type == "task" && !strings.Contains(p.Markdown, "\n## Roll back\n") && !strings.Contains(p.Markdown, "\n## Delete ") {
			t.Errorf("%s does not say how to undo the task", p.File)
		}
		if (p.Type == "task" || p.Type == "troubleshooting") != verified.MatchString(p.Verified) {
			t.Errorf("%s: verified is %q; a task or troubleshooting page says the release and the day its steps ran", p.File, p.Verified)
		}
		if len(p.Description) > 170 || strings.ContainsAny(p.Title+p.Description, "—–·") {
			t.Errorf("%s: the description is long, or has a dash", p.File)
		}
	}
}

func TestDocsForAgents(t *testing.T) {
	for _, w := range []*httptest.ResponseRecorder{getDocs(t, "/docs/operate/themes.md"), getDocs(t, "/docs/operate/themes", "Accept", "text/markdown")} {
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") || !strings.HasPrefix(w.Body.String(), "# Themes\n\n> ") || !strings.Contains(w.Body.String(), "| `logo` |") {
			t.Fatal(w.Code, w.Header(), w.Body.String()[:200])
		}
	}
	list := getDocs(t, "/docs/llms.txt").Body.String()
	if root := getDocs(t, "/llms.txt").Body.String(); root != list || strings.Count(list, "\n- [") != len(docsSite().Order) {
		t.Fatal(list)
	}
	for _, m := range regexp.MustCompile(`\]\((/docs/[^)]*)\)`).FindAllStringSubmatch(list, -1) {
		if w := getDocs(t, m[1]); w.Code != 200 {
			t.Errorf("%s: %d", m[1], w.Code)
		}
	}
	if full := getDocs(t, "/docs/llms-full.txt").Body.String(); !strings.Contains(full, "# Themes\n") || !strings.Contains(full, "## `machine_create`") {
		t.Fatal("llms-full.txt lacks a page")
	}
}

func TestDocsSearch(t *testing.T) {
	for q, want := range map[string]string{
		"themes":               "/docs/operate/themes",
		"theme":                "/docs/operate/themes",
		"machine_create":       "/docs/reference/tools-core#machine-create",
		"is not a color":       "/docs/operate/themes#errors",
		"certificate_budget":   "/docs/reference/config#certificate-budget",
		"Roll Back themes":     "",
		"no such words zzqqxx": "",
	} {
		var got struct{ Results []docHit }
		w := getDocs(t, "/docs/search?q="+strings.ReplaceAll(q, " ", "+"), "Accept", "application/json")
		must(json.Unmarshal(w.Body.Bytes(), &got))
		if want != "" && (len(got.Results) == 0 || got.Results[0].URL != want) {
			t.Errorf("%q: %+v", q, got.Results[:min(len(got.Results), 3)])
		}
		if strings.Contains(q, "zzqqxx") && len(got.Results) != 0 {
			t.Errorf("%q finds %v", q, got.Results)
		}
	}
	page := getDocs(t, `/docs/search?q=%3Cscript%3Ealert(1)%3C/script%3E`).Body.String()
	if strings.Contains(page, "<script>alert") {
		t.Fatal("the search page prints the query as HTML")
	}
}

// carrel -docs runs beside the main site with nothing of its own to protect.
func TestDocsHandlerServesOnlyTheDocs(t *testing.T) {
	for path, want := range map[string]int{
		"/docs": 200, "/docs/": 301, "/docs/overview": 301, "/docs/nothing": 404, "/docs/a/b/c": 404, "/docs/nothing.md": 404, "/healthz": 200,
		"/docs/assets/app.css": 200, "/docs/assets/theme.css": 200, "/docs/assets/docs.js": 200, "/docs/assets/nothing": 404, "/docs/images/..%2Fnav.json": 404,
		"/": 404, "/mcp": 404, "/signin": 404, "/admin": 404,
	} {
		if w := getDocs(t, path); w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
	// The gateway sends only /docs here, so the styles load nothing outside it.
	for _, style := range []string{"app.css", "theme.css"} {
		for _, m := range regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(getDocs(t, "/docs/assets/"+style).Body.String(), -1) {
			if w := getDocs(t, m[1]); !strings.HasPrefix(m[1], "data:") && !strings.HasPrefix(m[1], `"data:`) && (!strings.HasPrefix(m[1], "/docs/") || w.Code != 200) {
				t.Errorf("%s loads %s: %d", style, m[1], w.Code)
			}
		}
	}
	if w := getDocs(t, "/docs"); !strings.Contains(w.Body.String(), `href="/signin"`) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatal(w.Body.String())
	}
	app, _ := noMachinesApp(t)
	if w := requestApp(app, "GET", "/docs/operate/themes", "", map[string]string{"Host": "carrel.test"}); w.Code != http.StatusOK {
		t.Fatal("the main site itself has no docs:", w.Code)
	}
}

// The generated reference has every key and every tool, and nothing else.
func TestReferencePagesMatchTheCode(t *testing.T) {
	documented := []string{}
	for _, g := range configGroups {
		for _, k := range g.keys {
			documented = append(documented, k.path)
		}
	}
	slices.Sort(documented)
	if want := slices.Sorted(maps.Keys(configTypes())); !slices.Equal(documented, want) {
		for _, k := range want {
			if !slices.Contains(documented, k) {
				t.Errorf("config.json takes %s, which configGroups does not document", k)
			}
		}
		for _, k := range documented {
			if !slices.Contains(want, k) {
				t.Errorf("configGroups documents %s, which config.json does not take", k)
			}
		}
	}
	defaults := configDefaults()
	for key, want := range map[string]string{"certificate_budget": "30", "oidc.audience": `"carrel-mcp"`, "origin": `"https://carrel.example.org"`} {
		if defaults[key] != want {
			t.Errorf("default of %s: %s", key, defaults[key])
		}
	}
	index := docsSite().Pages["reference/tools"].Markdown
	for _, d := range dicts(Contract["tools"]) {
		if !strings.Contains(index, "| [`"+str(d["name"])+"`]") {
			t.Errorf("%s is on no tools page", str(d["name"]))
		}
	}
	for _, key := range themeColors {
		if themeColorUse[key] == "" {
			t.Errorf("themeColorUse has no %s", key)
		}
	}
	for _, key := range themeRadii {
		if themeRadiusUse[key] == "" {
			t.Errorf("themeRadiusUse has no %s", key)
		}
	}
}

// Each message in the Themes page's table is one a bad theme really gives.
func TestThemesPageErrorsAreReal(t *testing.T) {
	page, err := os.ReadFile("../../docs/site/operate/themes.md")
	must(err)
	_, table, _ := strings.Cut(string(page), "\n| The message has |")
	table, _, _ = strings.Cut(table, "\n## ")
	dir := t.TempDir()
	must(os.WriteFile(filepath.Join(dir, "page.svg"), []byte("<html/>"), 0600))
	must(os.WriteFile(filepath.Join(dir, "huge.svg"), []byte(testLogo+strings.Repeat(" ", themeLogoLimit)), 0600))
	messages := ""
	for _, theme := range []string{
		`{"css":""}`, `{"name":"Lab",}`, `{"logo":"missing.svg"}`, `{"colors":{"light":{"accent":"#fff"}}}`, `{"colors":{"dark":{"background":"#000"}}}`,
		`{"colors":{"light":{"primary":"red"}}}`, `{"colors":{"light":{"primary":"oklch(2 0 0)"}}}`, `{"radius":{"menu":"4em"}}`, `{"font":"Arial"}`,
		`{"layout":"wide"}`, `{"name":"Lab","home":"http://lab.example.org"}`, `{"home":"https://lab.example.org"}`,
		`{"name":"` + strings.Repeat("a", 41) + `"}`, `{"logo":"https://lab.example.org/logo.svg"}`, `{"logo":"huge.svg"}`, `{"logo":"page.svg"}`,
	} {
		file := filepath.Join(dir, "theme.json")
		must(os.WriteFile(file, []byte(theme), 0600))
		_, err := loadTheme(raw(file))
		if err == nil {
			t.Errorf("%s loads", theme)
			continue
		}
		messages += err.Error() + "\n"
	}
	_, err = loadTheme(raw("theme.json"))
	messages += err.Error() + "\n" + fs.ErrPermission.Error()
	rows := regexp.MustCompile("(?m)^\\| `([^`]+)` \\|").FindAllStringSubmatch(table, -1)
	if len(rows) < 15 {
		t.Fatalf("found %d rows", len(rows))
	}
	for _, m := range rows {
		if !strings.Contains(messages, m[1]) {
			t.Errorf("no bad theme says %q:\n%s", m[1], messages)
		}
	}
}
