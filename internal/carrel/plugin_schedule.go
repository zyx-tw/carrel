package carrel

import (
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A plugin's object kind may carry a schedule (#2041): carrel starts the
// named operation on each ready object of the kind, once per interval on
// each machine, as the backup plugin's daily run does (#572). A run is an
// ordinary operation: it waits its turn for the machine like any other, and
// the schedule never runs inline in the maintenance pass.

// scheduleLastKind is the site table kind that keeps, per tenant and VMID,
// when the plugin's schedule last queued the machine's runs, so a restored
// control plane does not run every schedule at once only because its
// operations were pruned. For the backup plugin it is "backup_last", as it
// was before schedules came from the plugin's report.
func scheduleLastKind(plugin string) string { return plugin + "_last" }

// scheduleActor is who the runs of a plugin's schedule are queued as.
func scheduleActor(plugin string) string { return plugin + "-schedule" }

// pluginSchedule is the schedule of an object kind as a node reports its
// plugin, with the operation it runs, when the declaration holds. declared
// holds the schedules other nodes report, by plugin and kind: an agent older
// than #2041 drops the field, and the plugin it runs still has the operation.
func pluginSchedule(pl PluginInfo, kind string, declared map[string]PluginSchedule) (PluginSchedule, PluginOperation, bool) {
	k, ok := pl.Kind(kind)
	if !ok {
		return PluginSchedule{}, PluginOperation{}, false
	}
	if k.Schedule == nil {
		sc, ok := declared[pl.Name+"/"+kind]
		if !ok {
			return PluginSchedule{}, PluginOperation{}, false
		}
		k.Schedule = &sc
	}
	i := slices.IndexFunc(pl.Operations, func(op PluginOperation) bool { return op.Name == k.Schedule.Operation })
	if i < 0 || pluginScheduleProblem(pl, k) != "" {
		return PluginSchedule{}, PluginOperation{}, false
	}
	return *k.Schedule, pl.Operations[i], true
}

// declaredSchedules are the schedules the nodes report, by plugin and kind.
func (e *Execution) declaredSchedules() map[string]PluginSchedule {
	out := map[string]PluginSchedule{}
	now := time.Now()
	for _, n := range e.P.nodeConfigs() {
		for _, pl := range e.P.Hub.Plugins(n.Name, now) {
			for _, k := range pl.Objects {
				if pl.Supported && k.Schedule != nil && pluginScheduleProblem(pl, k) == "" {
					out[pl.Name+"/"+k.Name] = *k.Schedule
				}
			}
		}
	}
	return out
}

// hasSchedule is whether any node reports a schedule of plugin.
func hasSchedule(declared map[string]PluginSchedule, plugin string) bool {
	for key := range declared {
		if strings.HasPrefix(key, plugin+"/") {
			return true
		}
	}
	return false
}

// RunSchedules queues, for each ready object of a kind with a schedule, the
// schedule's operation when the machine's last runs were queued an interval
// ago or more, on an active tenant. A machine that already has a run of the
// operation queued or running is left for the next pass.
func (e *Execution) RunSchedules(now time.Time) []string {
	queued := []string{}
	busy := map[string]bool{}
	// Scheduled runs take at most half of a tenant's queue, so a tenant with
	// many schedules still has room for its own calls (#1249.5); the rest
	// wait for a later pass.
	active := map[int]int{}
	room := max(e.P.Config.MaxTenantPendingOperations/2, 1)
	for _, op := range e.S.ActiveOperations() {
		active[integer(op["tenant_n"])]++
		prefix := str(op["tool"]) + "|" + str(op["tenant_n"]) + "/"
		// A retry names the machine by VMID, a first run by name.
		busy[prefix+str(obj(op["args"])["machine"])] = true
		if target := obj(op["machine_target"]); target["vmid"] != nil {
			busy[prefix+str(target["vmid"])] = true
		}
	}
	declared := e.declaredSchedules()
	unscheduled := map[string]bool{}
	for _, t := range e.S.Tenants() {
		if t["status"] != "active" {
			continue
		}
		n := integer(t["n"])
		// due marks the machines whose runs this pass queues: each ready
		// object of the kind on the machine gets its run in the same pass.
		due := map[string]bool{}
		for _, o := range rowsOf[pluginObject](e.S, pluginObjectRows, n) {
			if o.State != "ready" || o.Gone {
				continue
			}
			m := e.S.Get("machines", strconv.Itoa(o.VMID))
			if m == nil || integer(m["tenant_n"]) != n {
				continue
			}
			// A run on a machine that is changing, or on a node that does not
			// report the plugin (as right after a restart), is bound to fail:
			// leave it for a later pass (#1249.4).
			pl, ok := e.P.pluginInfo(e.P.nodeOf(m).Name, o.Plugin)
			if !ok {
				continue
			}
			sc, op, ok := pluginSchedule(pl, o.Kind, declared)
			if !ok {
				if !slices.ContainsFunc(pl.Objects, func(k PluginObjectKind) bool { return k.Schedule != nil }) && !hasSchedule(declared, pl.Name) {
					unscheduled[o.Plugin] = true
				}
				continue
			}
			lastKind := scheduleLastKind(pl.Name)
			key := strconv.Itoa(n) + "/" + strconv.Itoa(o.VMID)
			// A machine due in this pass takes the runs of all its objects:
			// the first run makes it busy, and the later ones queue behind it.
			if contains([]string{"provisioning", "initializing", "importing", "deleting"}, m["state"]) || !due[lastKind+"|"+key] && e.machineBusy(n, m) {
				continue
			}
			if active[n] >= room {
				break
			}
			tool := pluginToolName(pl.Name, op.Name)
			name := str(m["name"])
			if busy[tool+"|"+str(n)+"/"+name] || busy[tool+"|"+key] {
				continue
			}
			if !due[lastKind+"|"+key] {
				if last := e.S.SiteGet(lastKind, key); last != nil && now.Sub(time.Unix(int64(num(last["queued_at"])), 0)) < time.Duration(sc.IntervalHours)*time.Hour {
					continue
				}
			}
			actor := scheduleActor(pl.Name)
			who := D{"sub": actor, "name": actor, "admin": false}
			args := D{"machine": name, op.ObjectParam: o.Name}
			var queuedOp D
			if problem := attemptLogged("plugin_schedule", func() {
				queuedOp = e.P.Operations.Submit(tool, args, who, t,
					D{"plugin": D{"plugin": pl.Name, "operation": op.Name, "admin_only": !op.Member}})
			}); problem != nil {
				slog.Warn("schedule_not_queued", "type", "maintenance", "plugin", pl.Name, "tenant", n, "machine", name, "error", describe(problem))
				continue
			}
			active[n]++
			due[lastKind+"|"+key] = true
			e.S.SitePut(lastKind, key, D{"queued_at": now.Unix(), "operation": queuedOp["id"]})
			e.S.Log(actor, n, tool, D{"machine": name, op.ObjectParam: o.Name, "operation": queuedOp["id"]}, "queued")
			queued = append(queued, key)
		}
	}
	e.warnLostSchedules(unscheduled, now)
	return queued
}

// warnLostSchedules logs an error, at most once an hour per plugin, when a plugin
// whose schedule queued runs before now declares none: a node runs a
// version older than the schedule, and its objects get no runs until the
// plugin is upgraded.
func (e *Execution) warnLostSchedules(plugins map[string]bool, now time.Time) {
	for _, plugin := range slices.Sorted(maps.Keys(plugins)) {
		if len(e.S.SiteRows(scheduleLastKind(plugin))) == 0 {
			continue
		}
		e.P.scheduleWarnMu.Lock()
		at, warned := e.P.scheduleWarned[plugin]
		if !warned || now.Sub(at) >= time.Hour {
			if e.P.scheduleWarned == nil {
				e.P.scheduleWarned = map[string]time.Time{}
			}
			e.P.scheduleWarned[plugin] = now
			slog.Error("schedule_lost", "type", "maintenance", "plugin", plugin,
				"error", "the plugin ran on a schedule before and now declares none; upgrade it on every node")
		}
		e.P.scheduleWarnMu.Unlock()
	}
}
