package carrel

import "slices"

// RevokeSite ends a star site: a private site (PLAN 8.4, #1103) or a lab
// zone (#1648). Its certificate is
// refused at its agent's next request, the next reconcile drops its peer
// on the exit node and its routes, and its WireGuard key is forgotten. Its
// machine records stay: the member sees them, and an admin can still read
// them. Revoking a revoked site changes nothing.
func (e *Execution) RevokeSite(a D) D {
	dry := boolean(a["dry_run"])
	name := str(a["site"])
	var st *site
	names := []string{}
	for _, s := range e.P.starSites(sitePending, siteActive, siteRevoked) {
		names = append(names, s.Name)
		if s.Name == name {
			st = &s
		}
	}
	if st == nil {
		slices.Sort(names)
		fail("not_found", "No private site or remote lab site has that name", D{"sites": names, "recovery": "revise_request"})
	}
	if !dry && a["confirm"] != st.Name {
		fail("invalid", "confirm must equal the site name")
	}
	kept := 0
	// A remote lab site holds every tenant's machines; a private site its owner's.
	scope := []int{st.Owner}
	if !st.ownerPlaced() {
		scope = nil
	}
	for _, m := range e.S.Objects("machines", scope...) {
		if st.admits(m) {
			kept++
		}
	}
	out := D{"site": st.Name, "state_before": e.P.privateSiteState(*st), "machines_kept": kept, "dry_run": dry}
	if st.State == siteRevoked || dry {
		out["state"] = st.State
		if dry {
			out["state"] = siteRevoked
		}
		return out
	}
	must(e.S.PairedSiteState(st.ID, siteRevoked))
	e.S.SiteRemove(siteKeysKind, str(st.ID))
	out["own_entries_removed"] = e.forgetOwnSite(*st)
	// The exit node drops the site's peer and routes now, not at the next
	// maintenance pass; a failure there is retried by that pass.
	_ = attempt(func() { e.Reconcile() })
	out["state"] = siteRevoked
	return out
}
