package carrel

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The main site checks each organization's public /healthz (#1479): whether
// the box answers, its version, when it last answered and since when it has
// answered without a gap. It reads only that public document, so no
// credential leaves either side. Machines, vCPU and memory need the box to
// report them, which is a separate channel.
const orgHealthKind = "org_health"

// orgHealthEvery is how often the main site asks; orgHealthTimeout bounds
// one answer.
var (
	orgHealthEvery   = time.Minute
	orgHealthTimeout = 5 * time.Second
)

var orgVersionPattern = regexp.MustCompile(`^[0-9A-Za-z.+_-]{1,40}$`)

// orgHealthClient asks the boxes: no redirects, a short timeout.
func orgHealthClient() *http.Client {
	return &http.Client{Timeout: orgHealthTimeout, CheckRedirect: noRedirect}
}

// askOrg reads one box's /healthz. It keeps only whether the box answers as
// carrel and a version that looks like one; nothing else of the reply.
func askOrg(ctx context.Context, client *http.Client, origin string) (version, problem string) {
	version, problem, _ = askOrgTimed(ctx, client, origin)
	return version, problem
}

// askOrgTimed is askOrg and how long the box took to answer, in
// milliseconds: the main site's view of the box's network.
func askOrgTimed(ctx context.Context, client *http.Client, origin string) (version, problem string, ms float64) {
	start := time.Now()
	defer func() {
		if problem == "" {
			ms = math.Round(float64(time.Since(start).Microseconds())/100) / 10
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, orgHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(origin, "/")+"/healthz", nil)
	if err != nil {
		return "", "unreachable", 0
	}
	req.Header.Set("User-Agent", "carrel-main-site")
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", "timeout", 0
		}
		return "", "unreachable", 0
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Sprintf("http %d", res.StatusCode), 0
	}
	var body struct {
		Status, Service, Version string
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body) != nil || body.Status != "ok" || body.Service != "carrel" {
		return "", "not carrel", 0
	}
	if orgVersionPattern.MatchString(body.Version) {
		version = body.Version
	}
	return version, "", 0
}

// askCapacity reads a box's public /status: vCPU, memory and disk, each
// what admission can allot (limit) and what is allotted (committed). A box
// that does not answer it, or an answer that is not numbers, gives nil.
func askCapacity(ctx context.Context, client *http.Client, origin string) D {
	ctx, cancel := context.WithTimeout(ctx, orgHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(origin, "/")+"/status", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "carrel-main-site")
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	var body struct {
		Allocated map[string]map[string]any
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&body) != nil {
		return nil
	}
	out := D{}
	for _, k := range []string{"vcpu", "memory_gib", "disk_gib"} {
		limit, ok1 := body.Allocated[k]["limit"].(float64)
		committed, ok2 := body.Allocated[k]["committed"].(float64)
		if !ok1 || !ok2 || limit <= 0 || committed < 0 || limit > 1e7 || committed > 1e7 {
			continue
		}
		out[k] = D{"total": math.Round(limit), "used": math.Round(committed)}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// The main site keeps a day of checks per box in hourly buckets: how
// many checks there were and how many found the box up.
const (
	uptimeBucket  = 3600
	uptimeBuckets = 24
)

// recordUptime adds one check to the history, whose entries are
// [start, up, checks], and drops buckets older than a day.
func recordUptime(history any, at float64, up bool) []any {
	start := math.Floor(at/uptimeBucket) * uptimeBucket
	kept := []any{}
	for _, h := range arr(history) {
		if e := arr(h); len(e) == 3 && num(e[0]) > start-uptimeBucket*uptimeBuckets {
			kept = append(kept, []any{num(e[0]), num(e[1]), num(e[2])})
		}
	}
	ok := 0.0
	if up {
		ok = 1
	}
	if n := len(kept); n > 0 && num(arr(kept[n-1])[0]) == start {
		last := arr(kept[n-1])
		kept[n-1] = []any{start, num(last[1]) + ok, num(last[2]) + 1}
	} else {
		kept = append(kept, []any{start, ok, 1.0})
	}
	return kept
}

// uptimeOf is the share of checks in the history that found the box up, or
// -1 with none.
func uptimeOf(history any) float64 {
	up, checks := 0.0, 0.0
	for _, h := range arr(history) {
		if e := arr(h); len(e) == 3 {
			up, checks = up+num(e[1]), checks+num(e[2])
		}
	}
	if checks == 0 {
		return -1
	}
	return up / checks
}

// CheckOrgs asks every organization's box once, all at once, and records
// the answers.
func (p *Platform) CheckOrgs(ctx context.Context, client *http.Client) {
	if !p.Config.orgsOn() {
		return
	}
	orgs := p.execution(ctx).S.SiteRows(orgKind)
	type answer struct {
		version, problem string
		ms               float64
		capacity         D
		checks           []D
	}
	answers := make([]answer, len(orgs))
	var wg sync.WaitGroup
	for i, o := range orgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a := &answers[i]
			a.version, a.problem, a.ms = askOrgTimed(ctx, client, str(o["origin"]))
			if a.problem == "" {
				a.capacity = askCapacity(ctx, client, str(o["origin"]))
			} else if o["claimed_at"] != nil {
				// A box that claimed and does not answer: which step is
				// missing (#1598).
				a.checks = p.orgProbe.orgGoLive(ctx, str(o["origin"]))
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}
	at := now()
	p.execution(ctx).Transaction(func(tx *Execution) {
		for i, o := range orgs {
			name := str(o["name"])
			before := tx.S.SiteGet(orgHealthKind, name)
			up := answers[i].problem == ""
			// A box the main site cannot reach is not reachable from outside,
			// which is the network's choice and no failure (#1609). One that
			// reported within orgReportFresh is known to run.
			reporting := !up && reportFresh(before, at)
			rec := D{"checked_at": at, "up": up}
			if before != nil {
				rec["last_ok_at"], rec["up_since"] = before["last_ok_at"], before["up_since"]
				// The last capacity a box reported stays until it reports
				// again.
				rec["capacity"] = before["capacity"]
				// What the box reported itself is the box's, not this check's.
				rec["report"], rec["report_pending"] = before["report"], before["report_pending"]
			}
			// The day counts what is known: a check that reached the box, or
			// a fresh report. A box neither reaches nor reports adds nothing.
			rec["history"] = before["history"]
			if up || reporting {
				rec["history"] = recordUptime(before["history"], at, true)
			}
			wasAlive := before != nil && (boolean(before["up"]) || boolean(before["reporting"])) && before["up_since"] != nil
			switch {
			case up:
				rec["version"], rec["last_ok_at"], rec["latency_ms"] = answers[i].version, at, answers[i].ms
				if answers[i].capacity != nil {
					rec["capacity"] = answers[i].capacity
				}
				if !wasAlive {
					rec["up_since"] = at
				}
			default:
				// What the checks saw, for whoever wants the site reachable.
				rec["problem"] = answers[i].problem
				if answers[i].checks != nil {
					rec["checks"] = answers[i].checks
				}
				if !reporting {
					rec["up_since"] = nil
					break
				}
				report := obj(before["report"])
				rec["reporting"], rec["last_ok_at"] = true, math.Max(num(rec["last_ok_at"]), num(report["at"]))
				if v := str(report["version"]); v != "" {
					rec["version"] = v
				}
				if c := obj(report["capacity"]); len(c) > 0 {
					rec["capacity"] = c
				}
				if !wasAlive {
					rec["up_since"] = at
				}
			}
			tx.S.SitePut(orgHealthKind, name, rec)
		}
	})
}

func (p *Platform) startOrgHealth() {
	if !p.Config.orgsOn() {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		client := orgHealthClient()
		for {
			_ = attemptLogged("org_health", func() { p.CheckOrgs(p.ctx, client) })
			if !sleep(p.ctx, orgHealthEvery) {
				return
			}
		}
	}()
}

// orgHealthView is what the tools and the page show of a check.
func orgHealthView(h D) D {
	if h == nil {
		return nil
	}
	out := D{"up": boolean(h["up"]), "checked_at": eventTime(h["checked_at"])}
	for _, k := range []string{"last_ok_at", "up_since"} {
		if h[k] != nil {
			out[k] = eventTime(h[k])
		}
	}
	if s := str(h["version"]); s != "" {
		out["version"] = s
	}
	if s := str(h["problem"]); s != "" {
		out["problem"] = s
	}
	if c := arr(h["checks"]); len(c) > 0 {
		out["checks"] = c
	}
	if h["latency_ms"] != nil {
		out["latency_ms"] = num(h["latency_ms"])
	}
	if c := obj(h["capacity"]); len(c) > 0 {
		out["capacity"] = c
	}
	out["state"], out["reporting"] = "unreachable", boolean(h["reporting"])
	if boolean(h["up"]) {
		out["state"] = "up"
	}
	if r := obj(h["report"]); len(r) > 0 {
		rep := D{"at": eventTime(r["at"]), "status": str(r["status"])}
		for _, k := range []string{"version", "capacity"} {
			if r[k] != nil {
				rep[k] = r[k]
			}
		}
		if r["certificate_expires"] != nil {
			rep["certificate_expires"] = eventTime(r["certificate_expires"])
		}
		out["report"] = rep
	}
	if pending := obj(h["report_pending"]); len(pending) > 0 {
		// Only the fingerprint: the digest of a key is still the key's.
		out["report_pending"] = D{"fingerprint": reportFingerprint(str(pending["key_sha256"])), "at": eventTime(pending["at"])}
	}
	if u := uptimeOf(h["history"]); u >= 0 {
		out["uptime_24h"] = math.Round(u*1000) / 1000
	}
	return out
}

// since says how long ago a time was, in the largest whole unit.
func since(t, at float64) string {
	d := int64(at - t)
	switch {
	case d < 60:
		return "less than a minute"
	case d < 3600:
		return plural(d/60, "minute")
	case d < 86400:
		return plural(d/3600, "hour")
	default:
		return plural(d/86400, "day")
	}
}

func plural(n int64, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// orgsSection is the organizations part of the main site's home: each
// box's name and whether it answers. It shows no person and no client.
func (p *Platform) orgsSection() string {
	if !p.Config.orgsOn() {
		return ""
	}
	e := p.execution(p.ctx)
	orgs := e.S.SiteRows(orgKind)
	slices.SortFunc(orgs, func(x, y D) int { return strings.Compare(str(x["name"]), str(y["name"])) })
	at := now()
	var rows strings.Builder
	for _, org := range orgs {
		h := e.S.SiteGet(orgHealthKind, str(org["name"]))
		dot, state, detail := "off", "Not checked yet", ""
		switch {
		case org["claimed_at"] == nil && (h == nil || !boolean(h["up"])):
			state = "Not installed"
		case h == nil:
		case boolean(h["up"]):
			dot, state = "", "Up"
			if h["up_since"] != nil {
				state = "Up for " + since(num(h["up_since"]), at)
			}
			detail = str(h["version"])
		case boolean(h["reporting"]):
			// Not reachable from outside is the network's choice, not a
			// failure (#1609): the box's report says it runs.
			dot, state, detail = "", "Not reachable from outside", str(h["version"])
		default:
			dot, state = "off", "Not reachable from outside"
			if h["last_ok_at"] != nil {
				detail = "Last heard from " + since(num(h["last_ok_at"]), at) + " ago"
			}
		}
		rows.WriteString(`<li class="org"><div class="row"><span class="dot ` + dot + `" aria-hidden="true"></span><a class="grow" href="` + html.EscapeString(str(org["origin"])) + `"><span class="name">` + html.EscapeString(str(org["name"])) +
			`</span></a>` +
			`<span class="end"><span class="status">` + html.EscapeString(state) + `</span><span class="sub">` + html.EscapeString(detail) + `</span></span></div>`)
		// A box nobody installed yet has no usage or day to show.
		if h != nil && state != "Not installed" {
			rows.WriteString(orgDetail(h, at))
		}
		rows.WriteString(`</li>`)
	}
	list := `<ul class="rows orgs">` + rows.String() + `</ul>`
	if len(orgs) == 0 {
		list = `<div class="empty"><p>No organizations yet</p></div>`
	}
	return `<section aria-labelledby="orgs"><h2 class="section-title" id="orgs"><span class="name">Organizations</span></h2>` + list + `</section>`
}

// orgDetail is what a box has and uses, its last day hour by hour and how
// fast it answers. Bars are character cells, as ui.zyx.tw's glyph-chart
// draws them; each number is written beside its bar.
func orgDetail(h D, at float64) string {
	var b strings.Builder
	if c := obj(h["capacity"]); len(c) > 0 {
		b.WriteString(`<dl class="usage">`)
		for _, k := range []struct{ key, label, unit string }{{"vcpu", "vCPU", ""}, {"memory_gib", "Memory", " GB"}, {"disk_gib", "Disk", " GB"}} {
			d := obj(c[k.key])
			if d == nil || num(d["total"]) <= 0 {
				continue
			}
			used, total := num(d["used"]), num(d["total"])
			fmt.Fprintf(&b, `<div><dt>%s</dt><dd class="num">%s / %s%s</dd>%s</div>`, k.label, plainNumber(used), plainNumber(total), k.unit, meterCells(used/total, uptimeBuckets))
		}
		b.WriteString(`</dl>`)
	}
	// One cell an hour, oldest first; an hour with no check is empty.
	byHour := map[float64][2]float64{}
	for _, e := range arr(h["history"]) {
		if v := arr(e); len(v) == 3 {
			byHour[num(v[0])] = [2]float64{num(v[1]), num(v[2])}
		}
	}
	now := math.Floor(at/uptimeBucket) * uptimeBucket
	var cells strings.Builder
	for i := uptimeBuckets - 1; i >= 0; i-- {
		v, ok := byHour[now-float64(i)*uptimeBucket]
		switch {
		case !ok || v[1] == 0:
			cells.WriteString(`<i class="none"></i>`)
		case v[0] == v[1]:
			cells.WriteString(`<i class="low"></i>`)
		case v[0] == 0:
			cells.WriteString(`<i class="high"></i>`)
		default:
			cells.WriteString(`<i class="mid"></i>`)
		}
	}
	share := "No checks yet"
	if u := uptimeOf(h["history"]); u >= 0 {
		share = strconv.FormatFloat(math.Floor(u*1000)/10, 'f', -1, 64) + "% up in 24 hours"
	}
	network := "Not reachable from outside"
	if boolean(h["reporting"]) {
		network = "Reported " + since(num(obj(h["report"])["at"]), at) + " ago"
	} else if boolean(h["up"]) && h["latency_ms"] != nil {
		network = "Answers in " + plainNumber(math.Round(num(h["latency_ms"]))) + " ms"
	}
	fmt.Fprintf(&b, `<div class="uptime" role="img" aria-label="%s">%s</div><div class="sub foot"><span>%s</span><span>%s</span></div>`, share, cells.String(), share, network)
	return b.String()
}

// meterCells is a share as n cells across the full width, like the uptime
// row below it: filled ones in the data hue of how full it is.
func meterCells(share float64, n int) string {
	filled := int(math.Round(math.Max(0, math.Min(1, share)) * float64(n)))
	if share > 0 && filled == 0 {
		filled = 1
	}
	tone := "low"
	switch {
	case share >= 0.9:
		tone = "high"
	case share >= 0.7:
		tone = "mid"
	}
	return `<span class="cells" aria-hidden="true">` + strings.Repeat(`<i class="`+tone+`"></i>`, filled) + strings.Repeat(`<i class="none"></i>`, n-filled) + `</span>`
}

// plainNumber writes a whole number, or one decimal under ten.
func plainNumber(v float64) string {
	if v < 10 && v != math.Trunc(v) {
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	return strconv.FormatFloat(math.Round(v), 'f', -1, 64)
}
