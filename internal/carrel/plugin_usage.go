package carrel

// Reported usage and periodic dimensions (#1698, plugin contract 2).
//
// A create charges what its kind declares, at admission, as before. A
// contract 2 plugin then reports what each object uses: the charge becomes
// the report, so a job that used less gives the rest back and one that used
// more charges it. An object outside the node, such as a scratch area in
// S3, reports what it holds the same way and never reports final.
//
// A periodic dimension ("month") is charged to a period row, one per create
// run, not to the live record: deleting the object does not give it back.
// The row counts in the period its create was admitted in, and the period
// is read off the clock whenever the quota is read, so nothing has to run at
// midnight. Only a create proved to have made nothing drops its row.

import (
	"maps"
	"math"
	"slices"
	"time"
)

// pluginPeriodRows is the store kind of period rows, keyed by the create
// run's idempotency key.
const pluginPeriodRows = "plugin_periods"

// periodClock is the clock periods are read by; tests move it.
var periodClock = time.Now

type pluginPeriod struct {
	// ID is the idempotency key of the create run that charged it.
	ID     string `json:"id"`
	Plugin string `json:"plugin"`
	// Record is the object record the create reserved, which may be gone.
	Record string `json:"record"`
	// Node is the node that answers for the object: its machine's node when
	// last seen.
	Node    string `json:"node"`
	Site    string `json:"site,omitempty"`
	TenantN int    `json:"tenant_n"`
	// Charge holds the periodic dimensions only. Starts is, per dimension,
	// the Unix time the period it counts in began.
	Charge map[string]float64 `json:"charge"`
	Starts map[string]int64   `json:"starts"`
	Final  bool               `json:"final,omitempty"`
}

// quotaRow is a plugin dimension as the site table keeps it.
func quotaRow(q PluginQuota, plugin string) D {
	r := D{"name": q.Name, "default_limit": q.DefaultLimit, "unit": q.Unit, "measured": q.Measured, "plugin": plugin}
	if q.Period != "" {
		r["period"], r["period_time_zone"] = q.Period, q.PeriodTimeZone
	}
	if q.Title != "" {
		r["title"] = q.Title
	}
	// A row written before #2041 has no key: the dimension counted per
	// tenant then, as it still does.
	if q.PerSite {
		r["per_site"] = true
	}
	return r
}

// quotaOfRow reads a dimension back from its site row.
func quotaOfRow(r D) PluginQuota {
	return PluginQuota{Name: str(r["name"]), DefaultLimit: num(r["default_limit"]), Unit: str(r["unit"]), Measured: boolean(r["measured"]),
		Period: str(r["period"]), PeriodTimeZone: str(r["period_time_zone"]), Title: str(r["title"]), PerSite: boolean(r["per_site"])}
}

// periodBounds are the start and the end of the period of q that holds t.
func periodBounds(q PluginQuota, t time.Time) (time.Time, time.Time) {
	loc, err := time.LoadLocation(or(q.PeriodTimeZone, "UTC"))
	if err != nil {
		loc = time.UTC
	}
	t = t.In(loc)
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	return start, start.AddDate(0, 1, 0)
}

// periodic are the dimensions among dims that count per period.
func (e *Execution) periodic() map[string]PluginQuota {
	out := map[string]PluginQuota{}
	for name, q := range e.pluginDims() {
		if q.Period != "" {
			out[name] = q
		}
	}
	return out
}

// chargePeriod writes the period row of a create run: what its charge puts
// on each periodic dimension, in the period of now. It runs under the writer.
func (e *Execution) chargePeriod(rec pluginObject, n int, node string) {
	periodic := e.periodic()
	row := pluginPeriod{ID: rec.Run, Plugin: rec.Plugin, Record: rec.ID, Node: node, Site: rec.Site, TenantN: n,
		Charge: map[string]float64{}, Starts: map[string]int64{}}
	for d, v := range rec.Charge {
		if q, ok := periodic[d]; ok {
			start, _ := periodBounds(q, periodClock())
			row.Charge[d], row.Starts[d] = v, start.Unix()
		}
	}
	if len(row.Charge) == 0 || rec.Run == "" {
		return
	}
	if _, ok := rowOf[pluginPeriod](e.S, pluginPeriodRows, rec.Run); ok {
		// A retry of the same run charged it already.
		return
	}
	e.Put(pluginPeriodRows, rec.Run, n, row)
}

// dropPeriod forgets the period charge of a create run proved to have made
// nothing.
func (e *Execution) dropPeriod(run string) {
	if run != "" {
		e.S.Remove(pluginPeriodRows, run)
	}
}

// periodUsage adds to used what tenant n was charged in the current period
// of each periodic dimension. For a site, a per-site dimension takes only
// the rows of that site.
func (e *Execution) periodUsage(n int, site string, periodic map[string]PluginQuota, used D) {
	if len(periodic) == 0 {
		return
	}
	at := periodClock()
	starts := map[string]int64{}
	for d, q := range periodic {
		start, _ := periodBounds(q, at)
		starts[d] = start.Unix()
	}
	for _, r := range rowsOf[pluginPeriod](e.S, pluginPeriodRows, n) {
		for d, v := range r.Charge {
			start, ok := starts[d]
			if !ok || r.Starts[d] != start {
				continue
			}
			if site != "" && periodic[d].PerSite && !sameQuotaSite(e.P.privateNamed, e.P.recordSite(r.Site), site) {
				continue
			}
			used[d] = math.Round((num(used[d])+v)*100) / 100
		}
	}
}

// quotaPeriods adds to a quota_get answer, per periodic dimension, the
// period it counts in, when that began and when it starts again from zero.
func (e *Execution) quotaPeriods(out D) D {
	periodic := e.periodic()
	if len(periodic) == 0 {
		return out
	}
	view := D{}
	for d, q := range periodic {
		start, end := periodBounds(q, periodClock())
		view[d] = D{"period": q.Period, "time_zone": or(q.PeriodTimeZone, "UTC"),
			"started_at": start.UTC().Format(time.RFC3339), "resets_at": end.UTC().Format(time.RFC3339)}
	}
	out["periods"] = view
	return out
}

// usageAsk is one object a usage call asks a node about.
type usageAsk struct {
	query  UsageQuery
	tenant int
}

// usageQueries are the objects of plugin on node that carrel asks about: the
// live records of the node's machines with no final report, and the period
// rows of deleted objects the node answered for, while their period or the
// next one lasts.
func (e *Execution) usageQueries(plugin, node string) []usageAsk {
	out := []usageAsk{}
	live := map[string]bool{}
	for _, o := range rowsOf[pluginObject](e.S, pluginObjectRows) {
		if o.Plugin != plugin || o.Run == "" || o.Gone {
			continue
		}
		live[o.Run] = true
		if o.Final || (o.State != "ready" && o.State != "deleting") {
			continue
		}
		m := e.S.Get("machines", str(o.VMID))
		if m == nil {
			continue
		}
		if at, ok := e.P.lookupNode(m); !ok || at.Name != node {
			continue
		}
		out = append(out, usageAsk{UsageQuery{Reservation: o.ID, IdempotencyKey: o.Run}, integer(m["tenant_n"])})
	}
	limit := periodClock().AddDate(0, -2, 0).Unix()
	for _, r := range rowsOf[pluginPeriod](e.S, pluginPeriodRows) {
		if r.Plugin != plugin || r.Final || r.Node != node || live[r.ID] {
			continue
		}
		recent := false
		for _, s := range r.Starts {
			recent = recent || s >= limit
		}
		if recent {
			out = append(out, usageAsk{UsageQuery{Reservation: r.Record, IdempotencyKey: r.ID}, -1})
		}
	}
	slices.SortFunc(out, func(a, b usageAsk) int {
		if a.query.IdempotencyKey < b.query.IdempotencyKey {
			return -1
		}
		if a.query.IdempotencyKey > b.query.IdempotencyKey {
			return 1
		}
		return 0
	})
	if len(out) > MaxUsageQueries {
		out = out[:MaxUsageQueries]
	}
	return out
}

// RefreshPluginUsage asks every contract 2 plugin on every node what its
// objects use, outside the writer, and applies each answer under it. A node
// or plugin that does not answer changes nothing: the last charge stays.
func (e *Execution) RefreshPluginUsage() {
	at := time.Now()
	for _, n := range e.P.nodeConfigs() {
		for _, pl := range e.P.Hub.Plugins(n.Name, at) {
			e.refreshUsageOf(n, pl)
		}
	}
}

// refreshPluginUsageAfter asks the node of an object operation that just
// ended, when its plugin reports usage: a job that said what it used is
// charged that now, not at the next maintenance pass.
func (e *Execution) refreshPluginUsageAfter(node, plugin string) {
	for _, n := range e.P.nodeConfigs() {
		if n.Name != node {
			continue
		}
		if pl, ok := e.P.pluginInfo(node, plugin); ok {
			e.refreshUsageOf(n, pl)
		}
	}
}

// refreshUsageOf asks one plugin on one node. It takes the writer itself.
func (e *Execution) refreshUsageOf(n NodeConfig, pl PluginInfo) {
	if !pl.Supported || pl.Contract < PluginUsageContract || len(pl.Objects) == 0 {
		return
	}
	e.P.writer.Lock()
	asks := e.usageQueries(pl.Name, n.Name)
	e.P.writer.Unlock()
	if len(asks) == 0 {
		return
	}
	queries := make([]UsageQuery, len(asks))
	for i, a := range asks {
		queries[i] = a.query
	}
	var answer any
	if err := attempt(func() {
		answer = e.Call(D{"op": "plugin", "plugin": pl.Name, "call": "usage", "objects": queries}, n.Target)
	}); err != nil {
		return
	}
	reports := []ObjectUsage{}
	for _, u := range dicts(obj(answer)["objects"]) {
		amount := map[string]float64{}
		for d, v := range obj(u["amount"]) {
			amount[d] = num(v)
		}
		q := UsageQuery{Reservation: str(u["reservation"]), IdempotencyKey: str(u["idempotency_key"])}
		if r, ok := CheckObjectUsage(q, amount, boolean(u["final"]), str(u["outcome"])); ok {
			fields := map[string]string{}
			for k, v := range obj(u["fields"]) {
				s, isText := v.(string)
				if !isText {
					fields = nil
					break
				}
				fields[k] = s
			}
			r.Fields = CheckObjectFields(fields)
			reports = append(reports, r)
		}
	}
	e.P.writer.Lock()
	defer e.P.writer.Unlock()
	_ = attempt(func() { e.applyUsage(pl.Name, n.Name, reports) })
}

// applyUsage applies a node's reports for plugin. It runs under the writer
// and reads every row again: an object deleted or made again since the
// question takes nothing, as its key no longer matches. A report counts
// only for a record whose machine is on the answering node, or for the
// period row of a deleted object that node answered for before.
func (e *Execution) applyUsage(plugin, node string, reports []ObjectUsage) {
	for _, u := range reports {
		periodNode := node
		rec, live := rowOf[pluginObject](e.S, pluginObjectRows, u.Reservation)
		live = live && rec.Plugin == plugin && rec.Run == u.IdempotencyKey && !rec.Gone
		if live {
			m := e.S.Get("machines", str(rec.VMID))
			at, ok := e.P.lookupNode(m)
			if m == nil || !ok || at.Name != node || rec.Final || (rec.State != "ready" && rec.State != "deleting") {
				continue
			}
			changed := false
			for _, d := range slices.Sorted(maps.Keys(u.Amount)) {
				if _, charged := rec.Charge[d]; charged && rec.Charge[d] != u.Amount[d] {
					rec.Charge[d], changed = u.Amount[d], true
				}
			}
			if u.Fields != nil && !maps.Equal(u.Fields, rec.Fields) {
				rec.Fields, changed = u.Fields, true
			}
			finished := u.Final && !rec.Final
			if finished && u.Outcome != "" {
				rec.Outcome = u.Outcome
			}
			if !rec.Reported || u.Final {
				rec.Reported, rec.Final, changed = true, u.Final, true
			}
			if changed {
				e.Put(pluginObjectRows, rec.ID, integer(m["tenant_n"]), rec)
			}
			if finished {
				e.emitObjectFinal(rec, m, u.Outcome)
			}
		}
		pr, ok := rowOf[pluginPeriod](e.S, pluginPeriodRows, u.IdempotencyKey)
		if !ok || pr.Plugin != plugin || pr.Record != u.Reservation || pr.Final || (!live && pr.Node != node) {
			continue
		}
		for d := range pr.Charge {
			if v, reported := u.Amount[d]; reported {
				pr.Charge[d] = v
			}
		}
		pr.Final, pr.Node = u.Final, periodNode
		e.Put(pluginPeriodRows, pr.ID, pr.TenantN, pr)
	}
}

// emitObjectFinal tells the tenant an object reported final (#1700): a job
// that ended, with its outcome and what it was charged.
func (e *Execution) emitObjectFinal(rec pluginObject, m D, outcome string) {
	data := D{"plugin": rec.Plugin, "kind": rec.Kind, "name": rec.Name, "machine": m["name"], "usage": rec.Charge}
	if outcome != "" {
		data["outcome"] = outcome
	}
	e.emit(integer(m["tenant_n"]), "plugin.object.final", data)
}

// usageView says how a record's charge stands, for a member: "reported"
// once its plugin reported it, "final" once it will change no more.
func usageView(o pluginObject) string {
	if o.Final {
		return "final"
	}
	if o.Reported {
		return "reported"
	}
	return "declared"
}
