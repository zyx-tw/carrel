package carrel

import (
	"strings"
	"testing"
)

// Every site serves the fonts its own pages load (the home page merged into
// carrel: there is no separate site on the origin any more).
func TestTheSiteServesItsFonts(t *testing.T) {
	app, _ := noMachinesApp(t)
	host := map[string]string{"Host": "carrel.test"}
	for _, name := range []string{"MapleMonoNFCN-Regular.woff2", "MapleMonoNFCN-SemiBold.woff2", "noto-sans-tc-consent.woff2"} {
		w := requestApp(app, "GET", "/fonts/"+name, "", host)
		if w.Code != 200 || w.Header().Get("Content-Type") != "font/woff2" || !strings.HasPrefix(w.Body.String(), "wOF2") {
			t.Fatalf("%s: %d %q", name, w.Code, w.Header().Get("Content-Type"))
		}
	}
	if w := requestApp(app, "GET", "/fonts/nope.woff2", "", host); w.Code != 404 {
		t.Fatalf("unknown font: %d", w.Code)
	}
	if w := requestApp(app, "GET", notFoundPath, "", host); w.Code != 404 || !strings.Contains(w.Body.String(), `<h1 class="headline">Not found</h1>`) {
		t.Fatalf("not found path: %d", w.Code)
	}
}

// The origin's gateway block sends the pages and the control paths to carrel
// and rewrites every other path to the 404 page, so no path outside the two
// lists reaches a carrel handler.
func TestTheOriginBlockRoutesOnlyListedPaths(t *testing.T) {
	state, origin := gatewayState(t)
	caddy, _, _ := gatewayConfig(state, "carrel.winlab.tw", origin, dicts(state["certificates"]))
	block := strings.SplitN(strings.SplitN(caddy, "https://carrel.winlab.tw {", 2)[1], "\n}\n", 2)[0]
	fallback := strings.SplitN(block, " handle {\n", 2)
	if len(fallback) != 2 || !strings.HasPrefix(fallback[1], "  rewrite * /not-found\n  reverse_proxy 10.200.0.3:8080\n") {
		t.Fatalf("fallback: %q", block)
	}
	if strings.Contains(block, "file_server") || strings.Contains(block, "/srv/carrel-site") {
		t.Fatalf("the origin still serves a separate site: %q", block)
	}
}
