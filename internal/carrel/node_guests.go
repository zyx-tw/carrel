package carrel

import "sort"

// nodeGuests is the machines carrel keeps on one node, the largest first: what
// an admin picks from before a move (#1775). held names what stops a move.
func (e *Execution) nodeGuests(n nodeRef) []D {
	slugs := map[int]any{}
	for _, t := range e.S.Tenants() {
		slugs[integer(t["n"])] = t["slug"]
	}
	out := []D{}
	for _, m := range e.S.Objects("machines") {
		if at, ok := e.P.lookupNode(m); !ok || at.Name != n.Name {
			continue
		}
		tenant := integer(m["tenant_n"])
		row := merge(D{"tenant": slugs[tenant]}, pick(m, "name", "kind", "state", "cpu", "memory_mb", "disk_gb"))
		if held := e.pluginHeld(tenant, m["vmid"], "migrate"); len(held) > 0 {
			row["held"] = heldReason(held)
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return num(out[i]["memory_mb"]) > num(out[j]["memory_mb"]) })
	return out
}
