package carrel

import (
	"context"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// The site checks itself once a minute and keeps 30 days of it (#1753): the
// status page and status_get read that history. Each part of each site has
// one row of kind "health": its state now, since when, and per day how many
// checks ran, how many found it degraded and how many found it down.

const (
	healthKind = "health"
	healthDays = 30
	healthGap  = time.Minute
	// A check that fails once is a blip; the second in a row counts.
	healthStrikes = 2
	// A plugin no node has reported for a week was removed, not broken.
	pluginGone = 7 * 86400
	// How long a plugin call that failed by the site's fault keeps the plugin
	// degraded.
	pluginFault = 15 * 60
	// A drain is for a short job; one left longer keeps room from the members.
	drainLimit = 24 * 3600
)

const (
	healthOK       = "ok"
	healthDegraded = "degraded"
	healthDown     = "down"
)

// healthParts orders the parts of a site on the page. A plugin comes last,
// under its own name.
var healthParts = []struct{ id, name string }{
	{"control", "Control plane"}, {"signin", "Sign-in"}, {"nodes", "Machines"}, {"entry", "Public entry"}, {"dns", "DNS"},
}

// finding is what one check saw. Detail is for admins: it may name a node.
type finding struct{ site, part, state, detail string }

// healthProbe are the checks that leave the control plane; tests set fakes.
type healthProbe struct {
	// get asks for a URL, at the address when one is given and not where DNS
	// says: what DNS answers is a check of its own.
	get  func(ctx context.Context, url, address string) (int, error)
	dial func(ctx context.Context, address string) error
	look func(ctx context.Context, host string) ([]string, error)
}

func netProbe() healthProbe {
	// A public resolver: what a member's computer finds, not what the lab's
	// own one answers.
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, "1.1.1.1:53")
	}}
	return healthProbe{
		get: func(ctx context.Context, url, address string) (int, error) {
			transport := &http.Transport{Proxy: http.ProxyFromEnvironment, DisableKeepAlives: true}
			if address != "" {
				transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
					return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(address, "443"))
				}
			}
			client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: noRedirect, Transport: transport}
			req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
			if err != nil {
				return 0, err
			}
			req.Header.Set("User-Agent", "carrel-health")
			res, err := client.Do(req)
			if err != nil {
				return 0, err
			}
			res.Body.Close()
			return res.StatusCode, nil
		},
		dial: func(ctx context.Context, address string) error {
			c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", address)
			if err == nil {
				c.Close()
			}
			return err
		},
		look: resolver.LookupHost,
	}
}

// StartHealth runs the checks every minute. The carrel binary turns it on.
func (p *Platform) StartHealth() {
	probe := netProbe()
	started := time.Now()
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			_ = attemptLogged("health", func() { p.CheckHealth(p.ctx, probe, time.Now(), started) })
			if !sleep(p.ctx, healthGap) {
				return
			}
		}
	}()
}

// CheckHealth runs every check once and records what they found.
func (p *Platform) CheckHealth(ctx context.Context, probe healthProbe, at, started time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	sites := p.Sites()
	home := sites[0].Name
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		found = []finding{{home, "control", healthOK, ""}}
	)
	run := func(site, part string, check func() (string, string)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var state, detail string
			// A bug in a check says nothing about the part it checks.
			if attemptLogged("health", func() { state, detail = check() }) != nil || state == "" {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			found = append(found, finding{site, part, state, detail})
		}()
	}
	if p.Config.Issuer != "" {
		run(home, "signin", func() (string, string) {
			return answers(probe.get(ctx, strings.TrimRight(p.Config.Issuer, "/")+"/.well-known/openid-configuration", ""))
		})
	}
	if host := p.Config.OriginHost(); host != "" {
		run(home, "dns", func() (string, string) {
			addresses, err := probe.look(ctx, host)
			if err != nil && p.Store.SiteGet(healthKind, healthID(home, "dns")) == nil {
				// Public DNS never knew the name, as on a site that only the
				// lab's own network reaches: nothing broke.
				return "", ""
			}
			if err != nil {
				return healthDown, shortError(err)
			}
			if len(addresses) == 0 {
				return healthDown, "No address"
			}
			return healthOK, ""
		})
	}
	for _, s := range sites {
		if len(s.Nodes) > 0 {
			run(s.Name, "nodes", func() (string, string) { return p.nodesHealth(ctx, s, at) })
		}
		switch {
		case s.NoGateway:
		case s.Name == home && p.Config.OriginHost() != "":
			run(s.Name, "entry", func() (string, string) {
				status, err := probe.get(ctx, strings.TrimRight(p.Config.Origin, "/")+"/healthz", s.PublicAddress)
				var unknown x509.UnknownAuthorityError
				if errors.As(err, &unknown) {
					// The entry answered with a certificate of the lab's own
					// CA, which members trust and this host may not.
					return healthOK, ""
				}
				return answers(status, err)
			})
		case s.PublicAddress != "":
			run(s.Name, "entry", func() (string, string) {
				if err := probe.dial(ctx, net.JoinHostPort(s.PublicAddress, "443")); err != nil {
					return healthDown, shortError(err)
				}
				return healthOK, ""
			})
		}
	}
	wg.Wait()
	for _, s := range sites {
		found = append(found, p.pluginsHealth(s, at, started)...)
	}
	// The checks were cut off by a shutdown: they say nothing.
	if p.ctx.Err() != nil {
		return
	}
	p.recordHealth(found, at)
}

func answers(status int, err error) (string, string) {
	if err != nil {
		return healthDown, shortError(err)
	}
	if status != 200 {
		return healthDown, "HTTP " + str(float64(status))
	}
	return healthOK, ""
}

func (p *Platform) nodesHealth(ctx context.Context, s site, at time.Time) (string, string) {
	refs := s.refs()
	e := p.execution(ctx)
	_, _, failures := e.inventories(refs, true)
	gone := []string{}
	for i, f := range failures {
		if f != nil {
			gone = append(gone, refs[i].Name)
		}
	}
	if len(gone) == len(refs) {
		return healthDown, "No answer from " + strings.Join(gone, ", ")
	}
	problems := []string{}
	if len(gone) > 0 {
		problems = append(problems, "No answer from "+strings.Join(gone, ", "))
	}
	if left := e.leftDrained(refs, at); len(left) > 0 {
		problems = append(problems, "Drained for more than 24 hours: "+strings.Join(left, ", "))
	}
	if len(problems) == 0 {
		return healthOK, ""
	}
	return healthDegraded, strings.Join(problems, ". ")
}

// leftDrained names the nodes drained for longer than drainLimit and logs one
// WARN record for each drain, which the alerting service sends on (PLAN 9.3):
// carrel03 stayed drained for a week and nobody saw it (#1775).
func (e *Execution) leftDrained(refs []nodeRef, at time.Time) []string {
	// node_drain and node_undrain write the same record.
	e.P.writer.Lock()
	defer e.P.writer.Unlock()
	t, left := float64(at.Unix()), []string{}
	for _, n := range refs {
		r := e.S.SiteGet("node", n.Name)
		if !boolean(r["drained"]) {
			continue
		}
		if r["drained_at"] == nil {
			// Drained before carrel kept the time: the clock starts now.
			e.S.SitePut("node", n.Name, merge(r, D{"drained_at": t}))
			continue
		}
		if t-num(r["drained_at"]) <= drainLimit {
			continue
		}
		left = append(left, n.Name)
		if !boolean(r["drain_warned"]) {
			e.S.SitePut("node", n.Name, merge(r, D{"drain_warned": true}))
			slog.Warn("Node "+n.Name+" has been drained for more than 24 hours: no new machine goes there; run node_undrain if its work is done",
				"event", "node_left_drained", "node", n.Name, "drained_since", eventTime(num(r["drained_at"])))
		}
	}
	return left
}

// pluginsHealth checks the plugins of a site: one that was there and no node
// reports now is down, one whose calls fail by its own fault is degraded.
func (p *Platform) pluginsHealth(s site, at, started time.Time) []finding {
	reported := map[string]bool{}
	for _, n := range s.Nodes {
		for _, pl := range p.Hub.Plugins(n.Name, at) {
			if pl.Supported && pl.Name != frozenPlugin {
				reported[pl.Name] = true
			}
		}
	}
	failing := map[string]string{}
	for _, r := range p.Store.Rows("SELECT data FROM site WHERE kind=? AND json_extract(data,'$.fault')=1 AND json_extract(data,'$.at')>?", errorKind, float64(at.Unix()-pluginFault)) {
		e := decode(str(r["data"]))
		// A fault on another site is that site's (#1923): a remote lab site without
		// the plugin does not mark the home's.
		if site := str(e["site"]); site != "" && site != s.Name {
			continue
		}
		if plugin := p.pluginOf(str(e["tool"])); plugin != "" {
			failing[plugin] = str(e["tool"]) + " answered " + str(e["code"])
		}
	}
	out := []finding{}
	for name := range reported {
		state := healthOK
		if failing[name] != "" {
			state = healthDegraded
		}
		out = append(out, finding{s.Name, "plugin:" + name, state, failing[name]})
	}
	// After a start the agents take a moment to report.
	if at.Sub(started) < 3*time.Minute {
		return out
	}
	for _, h := range p.Store.SiteRows(healthKind) {
		name, isPlugin := strings.CutPrefix(str(h["part"]), "plugin:")
		if !isPlugin || h["site"] != s.Name || reported[name] {
			continue
		}
		if h["state"] == healthDown && float64(at.Unix())-num(h["since"]) > pluginGone {
			p.Store.SiteRemove(healthKind, healthID(s.Name, str(h["part"])))
			continue
		}
		out = append(out, finding{s.Name, str(h["part"]), healthDown, "No node reports it"})
	}
	return out
}

// pluginOf is the plugin a tool belongs to, or "".
func (p *Platform) pluginOf(tool string) string {
	tools, _ := p.pluginRegistry()
	if t := tools[tool]; t != nil {
		return t.Plugin
	}
	return ""
}

func healthID(site, part string) string { return site + "/" + part }

func dayOf(at float64) string { return time.Unix(int64(at), 0).UTC().Format(time.DateOnly) }

// recordHealth adds one round of checks to the history.
func (p *Platform) recordHealth(found []finding, at time.Time) {
	t := float64(at.Unix())
	oldest := dayOf(t - (healthDays-1)*86400)
	for _, f := range found {
		id := healthID(f.site, f.part)
		h := p.Store.SiteGet(healthKind, id)
		if h == nil {
			h = D{"site": f.site, "part": f.part, "state": healthOK, "since": t, "days": D{}}
		}
		days := obj(h["days"])
		// The control plane cannot check itself while it does not run: the
		// minutes since its last check are down.
		if f.part == "control" && h["at"] != nil && t-num(h["at"]) > 3*healthGap.Seconds() {
			for m := num(h["at"]) + 60; m < t-30; m += 60 {
				if d := dayOf(m); d >= oldest {
					count(days, d, healthDown)
				}
			}
			h["since"] = t
		}
		state := f.state
		if state == healthOK {
			h["strikes"] = 0.0
		} else if h["strikes"] = num(h["strikes"]) + 1; num(h["strikes"]) < healthStrikes {
			state = str(h["state"])
		}
		if state != h["state"] {
			h["state"], h["since"] = state, t
		}
		h["at"], h["detail"] = t, f.detail
		count(days, dayOf(t), state)
		for d := range days {
			if d < oldest {
				delete(days, d)
			}
		}
		h["days"] = days
		p.Store.SitePut(healthKind, id, h)
	}
}

// count adds one check to a day's [checks, degraded, down].
func count(days D, day, state string) {
	c := arr(days[day])
	if len(c) != 3 {
		c = []any{0.0, 0.0, 0.0}
	}
	c = []any{num(c[0]) + 1, num(c[1]), num(c[2])}
	switch state {
	case healthDegraded:
		c[1] = num(c[1]) + 1
	case healthDown:
		c[2] = num(c[2]) + 1
	}
	days[day] = c
}

// partHealth is one part of a site as the page and status_get show it.
type partHealth struct {
	ID, Name, State, Detail string
	Since                   float64
	// Uptime is the share of checks that did not find it down.
	Uptime float64
	Days   []dayHealth
}

// dayHealth is one day: State is "" when nothing checked.
type dayHealth struct {
	Date, State    string
	Degraded, Down int // minutes
}

type siteHealth struct {
	Name  string
	Parts []partHealth
}

// health is every site's parts with their last 30 days.
func (p *Platform) health(at time.Time) []siteHealth {
	rows := map[string][]D{}
	for _, h := range p.Store.SiteRows(healthKind) {
		rows[str(h["site"])] = append(rows[str(h["site"])], h)
	}
	rank := map[string]int{}
	names := map[string]string{}
	for i, part := range healthParts {
		rank[part.id], names[part.id] = i, part.name
	}
	out := []siteHealth{}
	for _, s := range p.Sites() {
		site := siteHealth{Name: s.Name}
		list := rows[s.Name]
		sort.SliceStable(list, func(i, j int) bool {
			a, b := str(list[i]["part"]), str(list[j]["part"])
			ra, oka := rank[a]
			rb, okb := rank[b]
			if oka != okb {
				return oka
			}
			if oka {
				return ra < rb
			}
			return a < b
		})
		for _, h := range list {
			// A check that stopped, as after a change of the config, has no
			// state to show.
			if float64(at.Unix())-num(h["at"]) > 10*healthGap.Seconds() {
				continue
			}
			part := str(h["part"])
			v := partHealth{ID: part, Name: names[part], State: str(h["state"]), Since: num(h["since"])}
			if plugin, ok := strings.CutPrefix(part, "plugin:"); ok {
				v.Name = pluginTitle(plugin)
			}
			if v.State != healthOK {
				v.Detail = str(h["detail"])
			}
			checks, down := 0.0, 0.0
			days := obj(h["days"])
			for i := healthDays - 1; i >= 0; i-- {
				d := dayHealth{Date: dayOf(float64(at.Unix()) - float64(i)*86400)}
				if c := arr(days[d.Date]); len(c) == 3 && num(c[0]) > 0 {
					checks, down = checks+num(c[0]), down+num(c[2])
					d.Degraded, d.Down, d.State = integer(c[1]), integer(c[2]), healthOK
					if d.Down > 0 {
						d.State = healthDown
					} else if d.Degraded > 0 {
						d.State = healthDegraded
					}
				}
				v.Days = append(v.Days, d)
			}
			if checks > 0 {
				v.Uptime = 1 - down/checks
			}
			site.Parts = append(site.Parts, v)
		}
		if len(site.Parts) > 0 {
			out = append(out, site)
		}
	}
	return out
}

// pluginTitle is a plugin's name on the page: an abbreviation in capitals.
func pluginTitle(name string) string {
	if len(name) <= 4 {
		return strings.ToUpper(name)
	}
	return strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "-", " ")
}

// worst is the state of the whole: down beats degraded beats ok.
func worst(sites []siteHealth) string {
	state := ""
	for _, s := range sites {
		for _, part := range s.Parts {
			if part.State == healthDown {
				return healthDown
			}
			if state == "" || part.State == healthDegraded {
				state = part.State
			}
		}
	}
	return state
}

// statusGet is the page for an agent: each part's state, its uptime and only
// the days that were not whole. Admins also see what the check saw.
func (e *Execution) statusGet(w D) D {
	at := time.Now()
	sites := e.P.health(at)
	list := []D{}
	for _, s := range sites {
		parts := []D{}
		for _, h := range s.Parts {
			part := D{"part": h.ID, "name": h.Name, "state": h.State, "since": eventTime(h.Since), "uptime_30d": h.Uptime}
			bad := []D{}
			for _, d := range h.Days {
				if d.State != "" && d.State != healthOK {
					bad = append(bad, D{"date": d.Date, "degraded_minutes": d.Degraded, "down_minutes": d.Down})
				}
			}
			if len(bad) > 0 {
				part["bad_days"] = bad
			}
			if h.Detail != "" && boolean(w["admin"]) {
				part["detail"] = h.Detail
			}
			parts = append(parts, part)
		}
		list = append(list, D{"site": s.Name, "parts": parts})
	}
	return D{"state": or(worst(sites), "unknown"), "page": strings.TrimRight(e.P.Config.Origin, "/") + "/status", "sites": list, "incidents": e.S.incidents()}
}
