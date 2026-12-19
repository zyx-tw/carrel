package carrel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// pollPlugin is a plugin that is not one carrel ships: a "watch" object per
// machine, and a "check" operation carrel runs on each watch every 2 hours
// when the plugin says so (#2041).
func pollPlugin(scheduled bool) PluginInfo {
	params := json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"},"watch":{"type":"string"}},"required":["machine","watch"]}`)
	kind := PluginObjectKind{Name: "watch", Charges: []PluginCharge{{Dimension: "watches", Amount: 1}}}
	if scheduled {
		kind.Schedule = &PluginSchedule{Operation: "check", IntervalHours: 2}
	}
	return PluginInfo{Name: "poll", Version: "0.1.0", Contract: 2, Supported: true,
		Quota:   []PluginQuota{{Name: "watches", DefaultLimit: 4}},
		Objects: []PluginObjectKind{kind},
		Operations: []PluginOperation{
			{Name: "add", Member: true, Params: params, ObjectKind: "watch", ObjectEffect: "create", ObjectParam: "watch"},
			{Name: "check", Member: true, Params: params, ObjectKind: "watch", ObjectEffect: "use", ObjectParam: "watch"},
		}}
}

// putWatch is a ready watch record of machine vmid.
func putWatch(p *Platform, vmid int, name string) {
	id := pluginObjectID("poll", "watch", vmid, name)
	p.Store.Put(pluginObjectRows, id, 1, D{"id": id, "plugin": "poll", "kind": "watch", "name": name, "vmid": vmid, "state": "ready"})
}

// Any plugin's schedule runs, by the plugin's own declaration: the operation
// it names, on each ready object, once per interval per machine. The same
// plugin with no schedule gets no runs, as before #2041.
func TestAPluginScheduleRunsItsOperation(t *testing.T) {
	p, b := fixture(t)
	f := withPlugin(t, p, b)
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			return baseInventory(), nil
		}
		return f.call(r, target)
	}
	seedMachine(p, "web", 10100)
	putWatch(p, 10100, "disk")
	putWatch(p, 10100, "load")
	e := p.execution(context.Background())
	now := time.Now()

	reportPlugins(p, []PluginInfo{pollPlugin(false)})
	if q := e.RunSchedules(now); len(q) != 0 {
		t.Fatalf("queued for a plugin that declares no schedule: %v", q)
	}
	if rows := p.Store.SiteRows(scheduleLastKind("poll")); len(rows) != 0 {
		t.Fatalf("a plugin with no schedule has a last-run row: %v", rows)
	}

	reportPlugins(p, []PluginInfo{pollPlugin(true)})
	if q := e.RunSchedules(now); len(q) != 2 {
		t.Fatalf("first pass queued %v, want a run for each of the 2 watches", q)
	}
	seen := map[string]bool{}
	for _, op := range p.Store.ActiveOperations() {
		if op["tool"] != "poll_check" {
			continue
		}
		a := obj(op["args"])
		if a["machine"] != "web" || len(a) != 2 {
			t.Fatalf("a run takes the machine and the object only: %s", encoded(a))
		}
		seen[str(a["watch"])] = true
	}
	if !seen["disk"] || !seen["load"] {
		t.Fatalf("runs: %v", seen)
	}
	last := p.Store.SiteGet(scheduleLastKind("poll"), "1/10100")
	if num(last["queued_at"]) != float64(now.Unix()) {
		t.Fatalf("the machine's last run: %v", last)
	}
	// Run the queue, so only the clock holds the next pass back.
	runQueue(p)
	for _, op := range p.Store.ActiveOperations() {
		if done := p.Operations.Wait(context.Background(), p.Store.TenantN(1), str(op["id"]), 5); done["state"] != "succeeded" {
			t.Fatalf("a run: %s", encoded(done))
		}
	}
	if q := e.RunSchedules(now.Add(time.Hour)); len(q) != 0 {
		t.Fatalf("again within the 2 hour interval: %v", q)
	}
	if q := e.RunSchedules(now.Add(2*time.Hour + time.Minute)); len(q) != 2 {
		t.Fatalf("after the interval: %v", q)
	}
}

// A schedule carrel cannot run as declared makes the kind's operations
// refused, as the SDK's contract.Check refuses it.
func TestABrokenScheduleIsRefused(t *testing.T) {
	for name, change := range map[string]func(*PluginInfo){
		"no interval": func(pl *PluginInfo) { pl.Objects[0].Schedule.IntervalHours = 0 },
		"too long":    func(pl *PluginInfo) { pl.Objects[0].Schedule.IntervalHours = MaxScheduleHours + 1 },
		"unknown":     func(pl *PluginInfo) { pl.Objects[0].Schedule.Operation = "poke" },
		"a create":    func(pl *PluginInfo) { pl.Objects[0].Schedule.Operation = "add" },
		"admin only":  func(pl *PluginInfo) { pl.Operations[1].Member = false },
		"more required": func(pl *PluginInfo) {
			pl.Operations[1].Params = json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"},"watch":{"type":"string"},"why":{"type":"string"}},"required":["machine","watch","why"]}`)
		},
		"two kinds": func(pl *PluginInfo) {
			pl.Objects = append(pl.Objects, PluginObjectKind{Name: "probe", Schedule: &PluginSchedule{Operation: "check", IntervalHours: 1}})
		},
	} {
		pl := pollPlugin(true)
		change(&pl)
		if problem := pluginObjectProblem(pl, pl.Operations[1]); !strings.Contains(problem, "schedule") {
			t.Errorf("%s: %q", name, problem)
		}
		if _, _, ok := pluginSchedule(pl, "watch", nil); ok {
			t.Errorf("%s: the schedule still runs", name)
		}
	}
	pl := pollPlugin(true)
	if problem := pluginObjectProblem(pl, pl.Operations[1]); problem != "" {
		t.Fatalf("a good schedule: %s", problem)
	}
}

// A plugin dimension counts per site only when the plugin declares it so;
// without per_site it counts once per tenant, and a site row cannot hold it.
// The stored dimension row keeps the declaration while no node reports it.
func TestAPluginDimensionCountsPerSiteWhenDeclared(t *testing.T) {
	e, alice := usageFixture(t)
	n := integer(alice["n"])
	node := addPrivateSite(t, e.P, "alice", "pve1")
	e.S.Put("machines", "103", n, D{"vmid": 103, "name": "m3", "node": node, "cpu": 1, "memory_mb": 1024, "disk_gb": 10})
	for _, w := range []struct {
		vmid int
		site string
	}{{101, "a"}, {103, "alice"}} {
		id := pluginObjectID("poll", "watch", w.vmid, "w")
		e.S.Put(pluginObjectRows, id, n, D{"id": id, "plugin": "poll", "kind": "watch", "name": "w", "vmid": w.vmid, "state": "ready", "site": w.site, "charge": D{"watches": 1}})
	}
	e.S.Put(SiteQuotaKind, siteQuotaID(n, "alice"), n, D{"watches": 1})

	e.S.SitePut(pluginQuotaRows, "watches", quotaRow(PluginQuota{Name: "watches", DefaultLimit: 4}, "poll"))
	if e.siteDimensions()["watches"] {
		t.Fatal("a dimension without per_site counts per site")
	}
	for _, site := range []string{"a", "alice", ""} {
		if got := num(e.Usage(alice, site)["watches"]); got != 2 {
			t.Fatalf("watches on %q = %v: without per_site a dimension counts every site", site, got)
		}
	}
	if got, ok := e.siteLimits(alice, "alice")["watches"]; ok {
		t.Fatalf("a site row holds a per-tenant plugin dimension: %v", got)
	}

	e.S.SitePut(pluginQuotaRows, "watches", quotaRow(PluginQuota{Name: "watches", DefaultLimit: 4, PerSite: true}, "poll"))
	if !e.siteDimensions()["watches"] {
		t.Fatal("per_site is not kept in the stored row")
	}
	for site, want := range map[string]float64{"a": 1, "alice": 1, "": 2} {
		if got := num(e.Usage(alice, site)["watches"]); got != want {
			t.Fatalf("watches on %q = %v, want %v", site, got, want)
		}
	}
	if got := num(e.siteLimits(alice, "alice")["watches"]); got != 1 {
		t.Fatalf("the site row's limit: %v", got)
	}
	if problem := attempt(func() { e.Quota(alice, "alice", D{"watches": 1}) }); problem == nil {
		t.Fatal("the private site is full at its own watches limit")
	}
}

// A row written before #2041 has no per_site key, and a plugin that sets
// neither field writes the row it wrote before.
func TestAQuotaRowWithoutPerSiteIsUnchanged(t *testing.T) {
	q := PluginQuota{Name: "watches", DefaultLimit: 4, Unit: "GiB", Title: "Watches"}
	if got := string(encoded(quotaRow(q, "poll"))); strings.Contains(got, "per_site") {
		t.Fatalf("row: %s", got)
	}
	if back := quotaOfRow(quotaRow(q, "poll")); back != q {
		t.Fatalf("round trip: %+v", back)
	}
	q.PerSite = true
	if back := quotaOfRow(quotaRow(q, "poll")); back != q {
		t.Fatalf("round trip: %+v", back)
	}
}

// A plugin that queued scheduled runs before and declares no schedule now,
// as an older version on a node does, is logged as schedule_lost.
func TestALostScheduleIsLogged(t *testing.T) {
	p, b := fixture(t)
	withPlugin(t, p, b)
	seedMachine(p, "web", 10100)
	putWatch(p, 10100, "disk")
	reportPlugins(p, []PluginInfo{pollPlugin(false)})
	e := p.execution(context.Background())
	e.RunSchedules(time.Now())
	if _, warned := p.scheduleWarned["poll"]; warned {
		t.Fatal("warned for a plugin that never ran on a schedule")
	}
	p.Store.SitePut(scheduleLastKind("poll"), "1/10100", D{"queued_at": 1})
	e.RunSchedules(time.Now())
	if _, warned := p.scheduleWarned["poll"]; !warned {
		t.Fatal("no schedule_lost for a plugin whose schedule ran before")
	}
}

// An agent older than #2041 drops per_site and schedule from its report. One
// node that reports them is enough, whichever node reports first.
func TestAnOlderAgentDoesNotHideTheDeclaration(t *testing.T) {
	p, _, _ := nodeFixture(t)
	newer := pollPlugin(true)
	newer.Quota[0].PerSite = true
	older := pollPlugin(false)
	for _, order := range [][]PluginInfo{{newer, older}, {older, newer}} {
		for i, pl := range order {
			node := []string{"carrel01", "carrel02"}[i]
			p.Hub.Hello(node, "s", AgentProtocol, "test", []PluginInfo{pl})
			p.Hub.Heartbeat(node, "s", uint64(time.Now().UnixNano()), nil)
		}
		e := p.execution(context.Background())
		if !e.pluginDims()["watches"].PerSite {
			t.Fatalf("order %s first: per_site lost", order[0].Version)
		}
		for _, r := range p.reportedQuota(time.Now()) {
			if r["name"] == "watches" && r["per_site"] != true {
				t.Fatalf("the stored row lost per_site: %v", r)
			}
		}
		if sc, op, ok := pluginSchedule(older, "watch", e.declaredSchedules()); !ok || op.Name != "check" || sc.IntervalHours != 2 {
			t.Fatal("a machine on the older agent's node gets no schedule")
		}
		// Both nodes still list the tools: the digest leaves the fields out.
		tools, left := p.pluginRegistry()
		for _, name := range []string{"poll_add", "poll_check"} {
			if tools[name] == nil {
				t.Fatalf("order %s first: %s left out: %v", order[0].Version, name, left)
			}
		}
	}
}
