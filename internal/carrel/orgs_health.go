package carrel

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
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
	ctx, cancel := context.WithTimeout(ctx, orgHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(origin, "/")+"/healthz", nil)
	if err != nil {
		return "", "unreachable"
	}
	req.Header.Set("User-Agent", "carrel-main-site")
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", "timeout"
		}
		return "", "unreachable"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Sprintf("http %d", res.StatusCode)
	}
	var body struct {
		Status, Service, Version string
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body) != nil || body.Status != "ok" || body.Service != "carrel" {
		return "", "not carrel"
	}
	if orgVersionPattern.MatchString(body.Version) {
		version = body.Version
	}
	return version, ""
}

// CheckOrgs asks every organization's box once, all at once, and records
// the answers.
func (p *Platform) CheckOrgs(ctx context.Context, client *http.Client) {
	if !p.Config.orgsOn() {
		return
	}
	orgs := p.execution(ctx).S.SiteRows(orgKind)
	type answer struct{ version, problem string }
	answers := make([]answer, len(orgs))
	var wg sync.WaitGroup
	for i, o := range orgs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i].version, answers[i].problem = askOrg(ctx, client, str(o["origin"]))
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
			rec := D{"checked_at": at, "up": answers[i].problem == ""}
			if before != nil {
				rec["last_ok_at"], rec["up_since"] = before["last_ok_at"], before["up_since"]
			}
			if answers[i].problem == "" {
				rec["version"], rec["last_ok_at"] = answers[i].version, at
				if before == nil || !boolean(before["up"]) || before["up_since"] == nil {
					rec["up_since"] = at
				}
			} else {
				rec["problem"], rec["up_since"] = answers[i].problem, nil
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
// box's address and whether it answers. It shows no person and no client.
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
		host := str(org["origin"])
		if u, err := url.Parse(host); err == nil {
			host = u.Host
		}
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
		default:
			dot, state = "bad", "Not answering"
			if h["last_ok_at"] != nil {
				detail = "Last answered " + since(num(h["last_ok_at"]), at) + " ago"
			}
		}
		rows.WriteString(`<li class="row"><span class="dot ` + dot + `" aria-hidden="true"></span><a class="grow" href="` + html.EscapeString(str(org["origin"])) + `"><span class="name">` + html.EscapeString(str(org["name"])) +
			`</span><span class="sub">` + html.EscapeString(host) + `</span></a>` +
			`<span class="end"><span class="status">` + html.EscapeString(state) + `</span><span class="sub">` + html.EscapeString(detail) + `</span></span></li>`)
	}
	list := `<ul class="rows orgs">` + rows.String() + `</ul>`
	if len(orgs) == 0 {
		list = `<div class="empty"><p>No organizations yet</p></div>`
	}
	return `<section aria-labelledby="orgs"><h2 class="section-title" id="orgs"><span class="name">Organizations</span></h2>` + list + `</section>`
}
