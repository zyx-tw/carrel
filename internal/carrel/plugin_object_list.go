package carrel

import (
	"cmp"
	"maps"
	"slices"
)

// pluginObjectList is what plugin_object_list shows a member: every object
// a plugin keeps for the tenant's machines, newest first, with its state,
// what it uses and the facts its plugin reported (ObjectUsage.fields).
// Machine records of other kinds (gone and frozen machines) are left out:
// machine_list shows them.
func (e *Execution) pluginObjectList(n int) []D {
	names := map[int]string{}
	for _, m := range e.S.Objects("machines", n) {
		names[integer(m["vmid"])] = str(m["name"])
	}
	recs := []pluginObject{}
	for _, o := range rowsOf[pluginObject](e.S, pluginObjectRows, n) {
		if !o.Gone && !isFrozenRecord(o) {
			recs = append(recs, o)
		}
	}
	slices.SortStableFunc(recs, func(a, b pluginObject) int {
		return cmp.Or(cmp.Compare(b.CreatedAt, a.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	out := []D{}
	for _, o := range recs {
		v := D{"plugin": o.Plugin, "kind": o.Kind, "name": o.Name, "machine": names[o.VMID], "state": o.State,
			"usage": anyMap(o.Charge), "reported": usageView(o)}
		if o.CreatedAt != "" {
			v["created_at"] = o.CreatedAt
		}
		if o.Outcome != "" {
			v["outcome"] = o.Outcome
		}
		if len(o.Fields) > 0 {
			f := D{}
			for k, s := range o.Fields {
				f[k] = s
			}
			v["fields"] = f
		}
		out = append(out, v)
	}
	return out
}

// quotaPlugins names, in a quota_get answer, the dimensions plugins declare,
// and the titles they give them, so a page can show them without a list of
// its own. defaults are the plugins' default limits, and following_default
// the dimensions where the tenant has no limit of its own (#2084).
func (e *Execution) quotaPlugins(t, out D) D {
	all := e.pluginDims()
	if dims := slices.Sorted(maps.Keys(all)); len(dims) > 0 {
		out["plugin_dimensions"] = dims
	}
	defaults, following := D{}, []string{}
	for _, d := range slices.Sorted(maps.Keys(all)) {
		if _, core := DefaultQuota[d]; core {
			continue
		}
		defaults[d] = all[d].DefaultLimit
		if obj(t["quota"])[d] == nil {
			following = append(following, d)
		}
	}
	if len(defaults) > 0 {
		out["defaults"], out["following_default"] = defaults, following
	}
	titles := D{}
	for d, q := range all {
		if q.Title != "" {
			titles[d] = q.Title
		}
	}
	if len(titles) > 0 {
		out["titles"] = titles
	}
	return out
}
