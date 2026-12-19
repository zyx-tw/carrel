package carrel

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"slices"
)

// SweepMissingPluginObjects drops the records of disk objects whose thing on
// the node is gone (#738). A record can outlive its object (#736): quota
// still charges it and nothing shows it. The plugin's own report says which
// kinds this covers: a kind that holds disk space (Disk) and a read-only list
// operation of that kind whose output names the list (Output.List), which
// answers the names on the machine. For each machine with ready records of
// such a kind it calls that list, and drops a record only when the call
// succeeded and its answer is well formed and lacks the record's name. A
// plugin error, a timeout, a plugin no node reports, a missing or malformed
// result, a machine that is changing, and a record that is not ready (a
// create or delete may be in flight) all keep the record: an unknown answer
// never deletes. Removing the row releases its quota, as a delete does.
func (e *Execution) SweepMissingPluginObjects() []D {
	type group struct {
		plugin, kind string
		vmid         int
	}
	groups := map[group][]pluginObject{}
	tenants := map[string]int{}
	for _, r := range e.S.Rows("SELECT tenant, data FROM objects WHERE kind=? ORDER BY id", pluginObjectRows) {
		var o pluginObject
		if json.Unmarshal([]byte(str(r["data"])), &o) != nil || o.State != "ready" {
			continue
		}
		g := group{o.Plugin, o.Kind, o.VMID}
		groups[g] = append(groups[g], o)
		tenants[o.ID] = integer(r["tenant"])
	}
	order := slices.SortedFunc(func(yield func(group) bool) {
		for g := range groups {
			if !yield(g) {
				return
			}
		}
	}, func(a, b group) int {
		return cmp.Or(cmp.Compare(a.vmid, b.vmid), cmp.Compare(a.plugin, b.plugin), cmp.Compare(a.kind, b.kind))
	})
	dropped := []D{}
	for _, g := range order {
		var names []string
		var m D
		listed := false
		if err := attempt(func() { m, names, listed = e.listMachineObjects(g.plugin, g.kind, g.vmid) }); err != nil || !listed {
			if err != nil {
				slog.Warn("plugin_object_list_failed", "plugin", g.plugin, "kind", g.kind, "vmid", g.vmid, "error", describe(err))
			}
			continue
		}
		for _, o := range groups[g] {
			if slices.Contains(names, o.Name) {
				continue
			}
			n := tenants[o.ID]
			removed := false
			e.Transaction(func(tx *Execution) {
				// Read again under the writer: a delete or a new create of
				// the name since the list makes the answer stale.
				cur, ok := rowOf[pluginObject](tx.S, pluginObjectRows, o.ID)
				if !ok || cur.State != "ready" || cur.OperationID != o.OperationID || cur.Run != o.Run {
					return
				}
				tx.S.Remove(pluginObjectRows, o.ID)
				removed = true
			})
			if removed {
				slog.Info("plugin_object_record_dropped", "plugin", g.plugin, "kind", g.kind, "machine", m["name"], "vmid", g.vmid, "name", o.Name, "tenant", n)
				dropped = append(dropped, D{"machine": m["name"], "vmid": g.vmid, "name": o.Name, "tenant_n": n, "plugin": g.plugin, "kind": g.kind})
			}
		}
	}
	return dropped
}

// listOperation is the read-only list operation of plugin pl for its disk
// kind kind, with the name of the list in its answer, or false when the
// report declares none.
func listOperation(pl PluginInfo, kind string) (PluginOperation, string, bool) {
	if k, ok := pl.Kind(kind); !ok || !k.Disk {
		return PluginOperation{}, "", false
	}
	for _, op := range pl.Operations {
		if op.ObjectKind == kind && op.ObjectEffect == "list" && op.ReadOnly && op.Output != nil && op.Output.List != "" {
			return op, op.Output.List, true
		}
	}
	return PluginOperation{}, "", false
}

// listMachineObjects asks the plugin for the names of the machine's objects
// of kind. It reports listed only for a successful, well formed answer.
func (e *Execution) listMachineObjects(plugin, kind string, vmid int) (m D, names []string, listed bool) {
	m = e.S.Get("machines", str(vmid))
	if m == nil || contains(stopBlocked, m["state"]) {
		return nil, nil, false
	}
	node := e.P.nodeOf(m).Name
	pl, ok := e.P.pluginInfo(node, plugin)
	if !ok {
		return nil, nil, false
	}
	op, list, ok := listOperation(pl, kind)
	if !ok {
		return nil, nil, false
	}
	job := D{"op": "plugin", "plugin": plugin, "operation": op.Name, "call": "start",
		"idempotency_key": "inline-" + randomID(), "params": D{"machine": str(vmid)},
		"machine": pluginMachineFacts(m), "operation_spec": PluginOperationSpec(pl, op)}
	r := obj(e.Call(job, e.P.nodeTarget(node)))
	if !boolean(r["done"]) || r["state"] != "succeeded" {
		return m, nil, false
	}
	names, listed = listAnswerNames(r["result"], list)
	return m, names, listed
}

// listAnswerNames reads a list result: an object, or its JSON text, with an
// array of strings under list. Anything else is not an answer.
func listAnswerNames(v any, list string) ([]string, bool) {
	if s, ok := v.(string); ok {
		var parsed D
		if json.Unmarshal([]byte(s), &parsed) != nil {
			return nil, false
		}
		v = parsed
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	items, ok := m[list].([]any)
	if !ok {
		return nil, false
	}
	names := make([]string, 0, len(items))
	for _, x := range items {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		names = append(names, s)
	}
	return names, true
}
