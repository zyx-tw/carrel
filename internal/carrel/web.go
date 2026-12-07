package carrel

import (
	"embed"
	"net/http"
)

// webFonts are the fonts the site's own pages load (the home, consent and
// console pages): Inter for Latin text and a Noto Sans TC subset for the
// consent page. They used to come from a separate site on the same origin;
// now every site serves them itself.
//
//go:embed web/fonts/*.woff2
var webFonts embed.FS

// serveFont answers GET /fonts/{name} from webFonts. A font never changes
// under its name, so browsers may keep it for a year.
func serveFont(w http.ResponseWriter, r *http.Request) {
	body, err := webFonts.ReadFile("web/fonts/" + r.PathValue("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "font/woff2")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(body)
}
