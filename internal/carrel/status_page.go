package carrel

import (
	"fmt"
	"html"
	"math"
	"net/http"
	"strings"
	"time"
)

// The status page at /status (#1753): is something broken, each part of each
// site over 30 days, and the incident notes. Anyone can read it, so it names
// no node, tenant or machine.

var stateWords = map[string]string{healthOK: "Working", healthDegraded: "Degraded", healthDown: "Down"}

// stateDots are the dot's class in app.css.
var stateDots = map[string]string{healthOK: "", healthDegraded: " busy", healthDown: " bad"}

func statusHeadline(sites []siteHealth) string {
	state, bad := worst(sites), []string{}
	for _, s := range sites {
		for _, part := range s.Parts {
			if part.State == state {
				bad = append(bad, part.Name)
			}
		}
	}
	switch {
	case state == "":
		return "No checks yet"
	case state == healthOK:
		return "Everything works"
	case len(bad) > 1:
		return fmt.Sprintf("%d parts are %s", len(bad), strings.ToLower(stateWords[state]))
	}
	return bad[0] + " is " + strings.ToLower(stateWords[state])
}

func (o *OAuth) statusSite(w http.ResponseWriter, r *http.Request, p *Platform) {
	who := o.visitor(r)
	nav := productNav(who, "/status")
	if !o.Product {
		nav = navLink("/signin", "Sign in", false)
		if who != nil {
			nav = navLink("/", "Machines", false)
			if boolean(who["admin"]) {
				nav += navLink("/admin", "Admin", false)
			}
			nav += navLink("/status", "Status", true) + signOutLink
		}
	}
	sites := p.health(time.Now())
	var b strings.Builder
	e := html.EscapeString
	fmt.Fprintf(&b, `<h1 class="headline">%s</h1><div class="groups health">`, e(statusHeadline(sites)))
	for _, s := range sites {
		title := "Last 30 days"
		if len(sites) > 1 {
			title = s.Name
		}
		fmt.Fprintf(&b, `<section><h2 class="section-title"><span class="name">%s</span></h2><div class="rows">`, e(title))
		for _, part := range s.Parts {
			b.WriteString(partRow(part))
		}
		b.WriteString(`</div></section>`)
	}
	b.WriteString(`<section><h2 class="section-title"><span class="name">Incidents</span></h2>`)
	notes := p.Store.incidents()
	if len(notes) == 0 {
		b.WriteString(`<p class="muted">No incidents.</p>`)
	}
	for _, n := range notes[:min(len(notes), 20)] {
		b.WriteString(incidentNote(n))
	}
	b.WriteString(`</section></div>`)
	w.Header().Set("Cache-Control", "private, max-age=15")
	writePage(w, o.Theme, sitePage{Title: "Status", Trail: []crumb{{Label: "Status"}}, Nav: nav, Main: b.String(), Script: "/web/status.js?v=" + webVersion})
}

func partRow(h partHealth) string {
	e := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="part"><div class="line"><span class="dot%s" aria-hidden="true"></span><span class="name">%s</span><span class="sub">%s</span><span class="sub num">%s</span></div><div class="cells" aria-hidden="true">`,
		stateDots[h.State], e(h.Name), stateWords[h.State], uptimeText(h.Uptime))
	for _, d := range h.Days {
		class, text := "none", "no data"
		switch d.State {
		case healthOK:
			class, text = "low", "working"
		case healthDegraded:
			class, text = "mid", fmt.Sprintf("degraded for %d min", d.Degraded)
		case healthDown:
			class, text = "high", fmt.Sprintf("down for %d min", d.Down)
		}
		fmt.Fprintf(&b, `<i class="%s" title="%s: %s"></i>`, class, d.Date, text)
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// uptimeText rounds down, so 100% means no minute was lost.
func uptimeText(share float64) string {
	if share >= 1 {
		return "100%"
	}
	return fmt.Sprintf("%.2f%%", math.Floor(share*10000)/100)
}

func incidentNote(n D) string {
	e := html.EscapeString
	var b strings.Builder
	end := "still going on"
	if v := str(n["resolved_at"]); v != "" {
		end = "to " + stampTag(v)
	}
	fmt.Fprintf(&b, `<article class="incident"><h3 class="name">%s</h3><p class="sub">%s %s</p><dl>`, e(str(n["title"])), stampTag(str(n["started_at"])), end)
	for _, part := range incidentParts {
		if v := str(n[part.key]); v != "" {
			fmt.Fprintf(&b, `<dt>%s</dt><dd>%s</dd>`, part.title, e(v))
		}
	}
	b.WriteString(`</dl></article>`)
	return b.String()
}

// stampTag is a time in UTC; status.js writes it in the reader's own zone.
func stampTag(v string) string {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return html.EscapeString(v)
	}
	return `<time datetime="` + t.UTC().Format(time.RFC3339) + `">` + t.UTC().Format("2006-01-02 15:04") + ` UTC</time>`
}
