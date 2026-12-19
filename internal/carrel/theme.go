package carrel

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// theme is the look of the site's pages: values only, from a JSON file. The
// built-in ones are web/themes/*.json; Config.Theme names one of them, or a
// file of the site admin's own. Every value is checked before it reaches a
// stylesheet, so a theme cannot add CSS or load anything from another host.
// What a theme leaves out is zyx's.
type theme struct {
	// Name is the lab, the first step of the trail, before Carrel.
	Name string `json:"name"`
	// Home is where Name links to.
	Home string `json:"home"`
	// Owner is who the site belongs to, the tip on the year; Name when empty.
	Owner string `json:"owner"`
	// Logo is an image file, absolute or beside the theme file, or a data URI.
	Logo string `json:"logo"`
	// Font and FontMono are keys of themeFonts.
	Font     string `json:"font"`
	FontMono string `json:"font_mono"`
	// Layout is plain (app.css alone) or shell (web/shell.css after it).
	Layout string `json:"layout"`
	// Radius and Colors are keyed by the CSS variables they set, less the
	// prefix: themeRadii and themeColors.
	Radius map[string]string `json:"radius"`
	Colors struct {
		Light map[string]string `json:"light"`
		Dark  map[string]string `json:"dark"`
	} `json:"colors"`

	css, version string
	logo         []byte
	logoType     string
}

const (
	themeFileLimit = 512 << 10
	themeLogoLimit = 256 << 10
	// themeRadiusLimit is the largest corner radius, in px.
	themeRadiusLimit = 48
)

var themeColors = []string{
	"background", "foreground", "primary", "primary-foreground", "muted", "muted-foreground", "destructive",
	"border", "input", "ring", "data-low", "data-mid", "data-high",
}

var themeRadii = []string{"control", "inner", "item", "menu", "surface"}

// themeFonts are the fonts a theme may name: the stack, and the faces the
// site serves for it. app.css and the consent page bring Noto Sans TC.
var themeFonts = map[string]struct{ stack, faces string }{
	"maple-mono": {`"Maple Mono NF CN", "Noto Sans TC", ui-monospace, monospace`,
		fontFace("Maple Mono NF CN", "MapleMonoNFCN-Regular", "400") + fontFace("Maple Mono NF CN", "MapleMonoNFCN-SemiBold", "500 600")},
	"inter": {`"Inter", "Noto Sans TC", "PingFang TC", "Microsoft JhengHei", sans-serif`,
		fontFace("Inter", "Inter-latin", "100 900")},
	"jetbrains-mono": {`"JetBrains Mono", "Noto Sans TC", "PingFang TC", "Microsoft JhengHei", monospace`,
		fontFace("JetBrains Mono", "JetBrainsMono-latin", "100 800")},
	"system": {`system-ui, "Noto Sans TC", "PingFang TC", "Microsoft JhengHei", sans-serif`, ""},
}

func fontFace(family, file, weight string) string {
	return fmt.Sprintf("@font-face { font-family: %q; src: url(/fonts/%s.woff2) format(\"woff2\"); font-weight: %s; font-display: swap; }\n", family, file, weight)
}

//go:embed web/themes/*.json web/shell.css
var themeFiles embed.FS

// themes are the built-in looks, by the name Config.Theme gives.
var themes = func() map[string]*theme {
	out := map[string]*theme{}
	for _, name := range []string{"zyx", "winlab"} {
		content, err := themeFiles.ReadFile("web/themes/" + name + ".json")
		must(err)
		t, err := parseTheme(content, "")
		must(err)
		out[name] = t
	}
	return out
}()

// siteTheme is the theme a running site uses. A look is no reason to stay
// down: a bad theme is logged and the site starts with the default one.
func siteTheme(setting json.RawMessage) *theme {
	t, err := loadTheme(setting)
	if err != nil {
		slog.Error("theme_refused", "error", err, "using", "zyx")
		return themes["zyx"]
	}
	return t
}

// loadTheme reads Config.Theme: a built-in name, an absolute path, or the
// theme itself as an object.
func loadTheme(setting json.RawMessage) (*theme, error) {
	if len(setting) == 0 {
		return themes["zyx"], nil
	}
	if setting[0] == '{' {
		t, err := parseTheme(setting, "")
		if err != nil {
			return nil, fmt.Errorf("theme: %w", err)
		}
		return t, nil
	}
	var name string
	if err := json.Unmarshal(setting, &name); err != nil {
		return nil, errors.New("theme must be a name, the path of a theme file, or an object")
	}
	if name == "" {
		return themes["zyx"], nil
	}
	if t := themes[name]; t != nil {
		return t, nil
	}
	if !filepath.IsAbs(name) {
		return nil, fmt.Errorf("theme %q is not zyx, winlab or the absolute path of a theme file", name)
	}
	content, err := readThemeFile(name, themeFileLimit)
	if err != nil {
		return nil, fmt.Errorf("theme: %w", err)
	}
	t, err := parseTheme(content, filepath.Dir(name))
	if err != nil {
		return nil, fmt.Errorf("theme %s: %w", name, err)
	}
	return t, nil
}

// readThemeFile is readSmallFile with an error that names the file's fault.
func readThemeFile(path string, limit int64) ([]byte, error) {
	_, content, err := readSmallFile(path, limit)
	if errors.Is(err, errNotSmallFile) {
		return nil, fmt.Errorf("%s is not a regular file of at most %d KiB", path, limit>>10)
	}
	return content, err
}

// themePaths are the files Config.Theme reads, for the backup: the theme and
// its logo. One that does not load names none, so it cannot fail a backup.
func themePaths(setting json.RawMessage) []string {
	t, err := loadTheme(setting)
	if err != nil {
		return nil
	}
	var file string
	_ = json.Unmarshal(setting, &file)
	out := []string{}
	if filepath.IsAbs(file) {
		out = append(out, file)
	}
	switch {
	case t.Logo == "" || strings.HasPrefix(t.Logo, "data:"):
	case filepath.IsAbs(t.Logo):
		out = append(out, t.Logo)
	default:
		out = append(out, filepath.Join(filepath.Dir(file), t.Logo))
	}
	return out
}

// parseTheme checks a theme and writes its stylesheet. dir is where a
// relative logo is looked up, empty when the theme is not a file.
func parseTheme(content []byte, dir string) (*theme, error) {
	t := &theme{}
	base, err := themeFiles.ReadFile("web/themes/zyx.json")
	must(err)
	must(json.Unmarshal(base, t))
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.DisallowUnknownFields()
	if err := dec.Decode(t); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("there is more after the theme's closing brace")
	}
	if err := t.check(); err != nil {
		return nil, err
	}
	if err := t.readLogo(dir); err != nil {
		return nil, err
	}
	t.css = t.stylesheet()
	sum := sha256.Sum256(append([]byte(t.css), t.logo...))
	t.version = hex.EncodeToString(sum[:])[:12]
	return t, nil
}

func (t *theme) check() error {
	for _, f := range []struct{ key, value string }{{"name", t.Name}, {"owner", t.Owner}} {
		if utf8.RuneCountInString(f.value) > 40 || strings.ContainsFunc(f.value, unicode.IsControl) {
			return fmt.Errorf("%s must be one line of at most 40 characters", f.key)
		}
	}
	if t.Home != "" {
		u, err := url.Parse(t.Home)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("home %q must be an https address", t.Home)
		}
		if t.Name == "" {
			return errors.New("home needs a name to link from")
		}
	}
	for _, f := range []struct{ key, value string }{{"font", t.Font}, {"font_mono", t.FontMono}} {
		if _, ok := themeFonts[f.value]; !ok {
			return fmt.Errorf("%s %q is not one of: inter, jetbrains-mono, maple-mono, system", f.key, f.value)
		}
	}
	if t.Layout != "plain" && t.Layout != "shell" {
		return fmt.Errorf("layout %q is not one of: plain, shell", t.Layout)
	}
	if err := checkValues("radius", t.Radius, themeRadii, checkLength); err != nil {
		return err
	}
	if err := checkValues("colors.light", t.Colors.Light, themeColors, checkColor); err != nil {
		return err
	}
	if len(t.Colors.Dark) == 0 {
		return nil
	}
	// The light values do not work on a dark page, so none stand in.
	return checkValues("colors.dark", t.Colors.Dark, themeColors, checkColor)
}

// checkValues wants every known key in values, no other, and each value to
// pass check.
func checkValues(where string, values map[string]string, known []string, check func(string) error) error {
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if !slices.Contains(known, key) {
			return fmt.Errorf("%s has an unknown key %q; it takes: %s", where, key, strings.Join(known, ", "))
		}
		if err := check(values[key]); err != nil {
			return fmt.Errorf("%s.%s: %w", where, key, err)
		}
	}
	for _, key := range known {
		if _, ok := values[key]; !ok {
			return fmt.Errorf("%s is missing %q", where, key)
		}
	}
	return nil
}

var (
	hexColor   = regexp.MustCompile(`^#([0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	oklchColor = regexp.MustCompile(`^oklch\(([0-9]*\.?[0-9]+) ([0-9]*\.?[0-9]+) ([0-9]*\.?[0-9]+)(?: / ([0-9]*\.?[0-9]+)%)?\)$`)
	cssLength  = regexp.MustCompile(`^([0-9]*\.?[0-9]+)(px|rem)$`)
)

func checkColor(v string) error {
	if hexColor.MatchString(v) {
		return nil
	}
	m := oklchColor.FindStringSubmatch(v)
	if m == nil {
		return fmt.Errorf("%q is not a color; write #1a2b3c or oklch(0.5 0.1 250), with / 50%% before the bracket for opacity", v)
	}
	for i, limit := range []float64{1, 0.5, 360, 100} {
		if n, _ := strconv.ParseFloat(m[i+1], 64); n > limit {
			return fmt.Errorf("%q is out of range: lightness to 1, chroma to 0.5, hue to 360, opacity to 100%%", v)
		}
	}
	return nil
}

func checkLength(v string) error {
	if m := cssLength.FindStringSubmatch(v); m != nil {
		n, _ := strconv.ParseFloat(m[1], 64)
		if m[2] == "rem" {
			n *= 16
		}
		if n <= themeRadiusLimit {
			return nil
		}
	}
	return fmt.Errorf("%q is not a length from 0 to %dpx, in px or rem", v, themeRadiusLimit)
}

// readLogo fills logo and logoType from Logo. The bytes decide the type.
func (t *theme) readLogo(dir string) error {
	if t.Logo == "" {
		return nil
	}
	declared := ""
	if rest, ok := strings.CutPrefix(t.Logo, "data:"); ok {
		kind, data, ok := strings.Cut(rest, ";base64,")
		body, err := base64.StdEncoding.DecodeString(data)
		if !ok || err != nil {
			return errors.New("logo: a data URI must read data:<image type>;base64,<data>")
		}
		if len(body) > themeLogoLimit {
			return fmt.Errorf("logo is larger than %d KiB", themeLogoLimit>>10)
		}
		declared, t.logo = kind, body
	} else {
		path := t.Logo
		if strings.Contains(path, "://") || strings.HasPrefix(path, "//") {
			return errors.New("logo must be a file on this machine or a data URI, not a web address")
		}
		if !filepath.IsAbs(path) {
			if dir == "" {
				return errors.New("logo must be an absolute path or a data URI when the theme is written in config.json")
			}
			path = filepath.Join(dir, path)
		}
		body, err := readThemeFile(path, themeLogoLimit)
		if err != nil {
			return fmt.Errorf("logo: %w", err)
		}
		t.logo = body
	}
	t.logoType = imageType(t.logo)
	if t.logoType == "" || declared != "" && declared != t.logoType {
		return errors.New("logo is not an SVG, PNG, JPEG or WebP image, or not the type its data URI says")
	}
	return nil
}

// imageType is the MIME type of an image a theme may use, or "".
func imageType(body []byte) string {
	if kind := http.DetectContentType(body); kind == "image/png" || kind == "image/jpeg" || kind == "image/webp" {
		return kind
	}
	dec := xml.NewDecoder(bytes.NewReader(body))
	for {
		token, err := dec.Token()
		if err != nil {
			return ""
		}
		if root, ok := token.(xml.StartElement); ok {
			if root.Name.Local == "svg" {
				return "image/svg+xml"
			}
			return ""
		}
	}
}

// stylesheet writes the checked values as app.css's variables, then the
// layout.
func (t *theme) stylesheet() string {
	var b strings.Builder
	b.WriteString(themeFonts[t.Font].faces)
	if t.FontMono != t.Font {
		b.WriteString(themeFonts[t.FontMono].faces)
	}
	colors := func(values map[string]string) {
		for _, key := range themeColors {
			fmt.Fprintf(&b, "  --%s: %s;\n", key, values[key])
		}
	}
	scheme := "light"
	if len(t.Colors.Dark) > 0 {
		scheme = "light dark"
	}
	fmt.Fprintf(&b, ":root {\n  color-scheme: %s;\n  --font: %s;\n  --font-mono: %s;\n", scheme, themeFonts[t.Font].stack, themeFonts[t.FontMono].stack)
	for _, key := range themeRadii {
		fmt.Fprintf(&b, "  --radius-%s: %s;\n", key, t.Radius[key])
	}
	colors(t.Colors.Light)
	b.WriteString("}\n")
	if len(t.Colors.Dark) > 0 {
		b.WriteString("@media (prefers-color-scheme: dark) { :root {\n")
		colors(t.Colors.Dark)
		b.WriteString("} }\n")
	}
	if t.Layout == "shell" {
		shell, err := themeFiles.ReadFile("web/shell.css")
		must(err)
		b.Write(shell)
	}
	return b.String()
}

// orDefault is t, or zyx for nil.
func (t *theme) orDefault() *theme {
	if t == nil {
		return themes["zyx"]
	}
	return t
}

// inline is base followed by the theme's stylesheet, for a page that loads
// none. The page's CSP hashes the result.
func (t *theme) inline(base string) string { return base + t.orDefault().css }

// link loads the theme's stylesheet after app.css. The version changes with
// the theme, so a browser fetches an edited one at once.
func (t *theme) link(assets string) string {
	return `<link rel="stylesheet" href="` + assets + `theme.css?v=` + t.orDefault().version + `">`
}

// serveStyle answers GET /web/theme.css.
func (t *theme) serveStyle(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, t.orDefault().css)
}

// serveLogo answers GET /web/logo. An SVG opened by its own address is a
// page of this origin, so the CSP sandboxes it: no script, no loads.
func (t *theme) serveLogo(w http.ResponseWriter, r *http.Request) {
	t = t.orDefault()
	if t.logoType == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", t.logoType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(t.logo)
}

// mark is the theme's logo, or the zyx mark on a site with no name of its
// own. A theme with a name and no logo starts at the name.
func (t *theme) mark() string {
	t = t.orDefault()
	image := zyxMark
	if t.logoType != "" {
		image = `<img src="/web/logo?v=` + t.version + `" alt="">`
	} else if t.Name != "" {
		return ""
	}
	return `<a class="mark" href="/" aria-label="Carrel">` + image + `</a>`
}

// menuLabel opens the page's links on a phone: a word, or lucide's menu icon
// as in ui.winlab.tw's app-shell.
func (t *theme) menuLabel() string {
	if t.orDefault().Layout == "plain" {
		return `<span class="label">Menu</span>`
	}
	return `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M4 5h16M4 12h16M4 19h16"/></svg><span class="sr-only">Menu</span>`
}

// footer is the two bottom corners of ui.winlab.tw's app-shell: which build
// this is, and whose site it is.
func (t *theme) footer() string {
	t = t.orDefault()
	if t.Layout == "plain" {
		return ""
	}
	owner := t.Owner
	if owner == "" {
		owner = t.Name
	}
	return fmt.Sprintf(`<div class="edge bottom" aria-hidden="true"></div><footer><div class="corner bl"><a class="cornerlink" href="https://github.com/zyx-tw/carrel-dist/releases/tag/v%[1]s" title="Release notes">v%[1]s</a></div><div class="corner br"><span class="cornerlink" title="%[2]s">© %[3]d</span></div></footer>`, Version, html.EscapeString(owner), time.Now().Year())
}
