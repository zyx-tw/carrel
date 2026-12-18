package carrel

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The status page at /status (#1753): is something broken, each part of each
// site over 30 days, and the incident notes. It sits behind the site's own
// sign-in (Loki, 2026-12-16): a member sees the parts, an admin also what a
// failed check saw, which may name a node.

var stateWords = map[string]string{healthOK: "Working", healthDegraded: "Degraded", healthDown: "Down"}

// stateDots are the dot's class in app.css.
var stateDots = map[string]string{healthOK: "", healthDegraded: " busy", healthDown: " bad"}

func statusHeadline(sites []siteHealth, lang string) string {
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
	}
	return tr(lang, "{state}: {names}", "state", tr(lang, stateWords[state]), "names", strings.Join(bad, ", "))
}

func (o *OAuth) statusSite(w http.ResponseWriter, r *http.Request, p *Platform) {
	who, err := D(nil), errors.New("no session")
	if sessionID(r) != "" {
		who, err = o.sessionWho(r)
	}
	var unavailable IssuerUnavailable
	if errors.As(err, &unavailable) {
		// Sign-in itself is down: say so, rather than send the member round.
		o.statusPage(w, 503, "The sign-in service is not answering", "", `<a class="btn outline" href="/status">Try again</a>`)
		return
	}
	if err != nil {
		http.Redirect(w, r, signInFrom(r), http.StatusSeeOther)
		return
	}
	admin := boolean(who["admin"])
	nav := productNav(who, "/status")
	if !o.Product {
		nav = navLink("/", "Machines", false)
		if admin {
			nav += navLink("/admin", "Admin", false)
		}
		nav += navLink("/status", "Status", true) + signOutLink
	}
	sites := p.health(time.Now())
	var b strings.Builder
	e := html.EscapeString
	fmt.Fprintf(&b, `<h1 class="headline">%s</h1><div class="groups health">`, e(statusHeadline(sites, w.Header().Get("Content-Language"))))
	for _, s := range sites {
		title := "Last 30 days"
		if len(sites) > 1 {
			title = s.Name
		}
		fmt.Fprintf(&b, `<section><h2 class="section-title"><span class="name">%s</span></h2><div class="rows">`, e(title))
		for _, part := range s.Parts {
			b.WriteString(partRow(part, admin, w.Header().Get("Content-Language")))
		}
		b.WriteString(`</div></section>`)
	}
	if !p.Config.NoMachines {
		b.WriteString(resourcesSection(r.Context(), p, who, w.Header().Get("Content-Language")))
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
	w.Header().Set("Cache-Control", "no-store")
	writePage(w, o.Theme, sitePage{Title: "Status", Trail: []crumb{{Label: "Status"}}, Nav: nav, Main: b.String(), Script: "/web/status.js?v=" + webVersion})
}

func partRow(h partHealth, admin bool, lang string) string {
	e := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="part"><div class="line"><span class="dot%s" aria-hidden="true"></span><span class="name">%s</span><span class="sub">%s</span><span class="sub num">%s</span></div><div class="cells" aria-hidden="true">`,
		stateDots[h.State], e(h.Name), stateWords[h.State], uptimeText(h.Uptime))
	for _, d := range h.Days {
		class, text := "none", tr(lang, "no data")
		switch d.State {
		case healthOK:
			class, text = "low", tr(lang, "working")
		case healthDegraded:
			class, text = "mid", tr(lang, "degraded for {n} min", "n", strconv.Itoa(d.Degraded))
		case healthDown:
			class, text = "high", tr(lang, "down for {n} min", "n", strconv.Itoa(d.Down))
		}
		fmt.Fprintf(&b, `<i class="%s" title="%s"></i>`, class, html.EscapeString(tr(lang, "{date}: {what}", "date", d.Date, "what", text)))
	}
	b.WriteString(`</div>`)
	if admin && h.Detail != "" {
		fmt.Fprintf(&b, `<p class="sub">%s</p>`, e(detailText(lang, h.Detail)))
	}
	b.WriteString(`</div>`)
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

// resourcesSection is what the site has room for (#1923): of the vCPU,
// memory and storage admission admits, how much machines hold. Every signed-in
// member sees it; capacity_get gives the same numbers. It moved here from the
// console's overview and admin pages. With more than one site the member may
// use (capacitySites, the sites capacity_get lists), each has its own group.
func resourcesSection(ctx context.Context, p *Platform, who D, lang string) string {
	// The inventory fetch is shared with capacity_get: a reader who leaves
	// must not cancel it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusTimeout)
	defer cancel()
	e := p.execution(ctx)
	sites := []site{p.home()}
	_ = attempt(func() { sites = e.capacitySites(who, D{}) })
	var b strings.Builder
	b.WriteString(`<section><h2 class="section-title"><span class="name">Resources</span></h2>`)
	for _, s := range sites {
		if len(sites) > 1 {
			fmt.Fprintf(&b, `<h3 class="sub site-name">%s</h3>`, html.EscapeString(s.Name))
		}
		b.WriteString(siteResources(e, s, lang))
	}
	b.WriteString(`</section>`)
	return b.String()
}

// siteResources is one site's group: whether machines can be created there,
// then its vCPU, memory and storage.
func siteResources(e *Execution, s site, lang string) string {
	var c D
	err := attempt(func() { c = e.Capacity(nil, true, s) })
	var b strings.Builder
	if err != nil || c == nil {
		return `<p class="muted">Capacity is not available right now.</p>`
	}
	a := obj(c["allocatable"])
	blocked := boolean(obj(c["policy"])["storage_admission_blocked"])
	dot, word := "", "Normal"
	if blocked {
		dot, word = " busy", "Storage full"
	}
	fmt.Fprintf(&b, `<div class="rows"><div class="row"><span class="dot%s"></span><div class="grow">Free to create</div><span class="sub">%s</span></div></div>`, dot, word)
	b.WriteString(meterHTML(lang, "vCPU", obj(a["vcpu"]), ""))
	b.WriteString(meterHTML(lang, "Memory", obj(a["memory_gib"]), " GiB"))
	b.WriteString(meterHTML(lang, "Storage", obj(a["disk_gib"]), " GiB"))
	return b.String()
}

// meterHTML is one resource of a site (#1923): what is free first, in whole
// units, then what is used of the limit, and a bar, amber past 75% and red
// past 90%. status.js sets the bar's width, since the page's policy allows no
// style attribute. It fits a phone 375 px wide.
func meterHTML(lang, label string, v D, unit string) string {
	used, limit := num(v["committed"]), num(v["limit"])
	free := limit - used
	if r, ok := v["remaining"]; ok {
		free = num(r)
	}
	free = math.Max(0, free)
	pct := 0
	if limit > 0 {
		pct = int(math.Min(100, math.Round(used/limit*100)))
	}
	level := "bar"
	if pct > 90 {
		level = "bar high"
	} else if pct > 75 {
		level = "bar mid"
	}
	whole := func(f float64) string { return strconv.Itoa(int(math.Round(f))) }
	e := html.EscapeString
	return fmt.Sprintf(`<div class="meter"><div class="line"><span class="name">%s</span><span class="free">%s</span></div><div class="%s" role="meter" aria-label="%s" aria-valuenow="%d" aria-valuemax="%d"><i data-pct="%d"></i></div><p class="sub">%s</p></div>`,
		e(label), e(tr(lang, "{free}{unit} free", "free", whole(free), "unit", unit)), level, e(tr(lang, label)), int(math.Round(used)), int(math.Round(limit)), pct,
		e(tr(lang, "{used} of {limit}{unit} in use", "used", whole(used), "limit", whole(limit), "unit", unit)))
}

// detailText is what a failed check saw, in the page's language where the
// site wrote it; an error's own words stay as they came.
var answeredDetail = regexp.MustCompile(`^(\S+) answered (\S+)$`)

func detailText(lang, d string) string {
	if m := answeredDetail.FindStringSubmatch(d); m != nil {
		return tr(lang, "{tool} answered {code}", "tool", m[1], "code", m[2])
	}
	if rest, ok := strings.CutPrefix(d, "No answer from "); ok {
		return tr(lang, "No answer from {nodes}", "nodes", rest)
	}
	return tr(lang, d)
}
