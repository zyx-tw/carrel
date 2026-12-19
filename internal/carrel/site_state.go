package carrel

import (
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
)

// labMachineDrops are the machine fields no node's state carries: a guest's
// bootstrap, which create already sent and a node would keep on disk.
var labMachineDrops = []string{"ssh_keys", "runcmd", "user_data"}

// privateMachineDrops are the machine fields a private site never gets, on
// top of the ones no node gets (#1119): its owner has root there, so a
// credential or another site's backup detail would leave carrel's hands.
var privateMachineDrops = []string{"ssh_keys", "runcmd", "user_data", "readiness_token", "ca_principals",
	"ca_grants", "ca_applied", "ca_sync", "thaw_backup", "freeze_backup", "freeze_runs", "disk_volume",
	"resize_from", "access_operation"}

// siteState is the state a site's nodes get. A lab site gets the lab
// state as it is. A star site gets the rows of the tenants it serves only
// (PLAN 8.4, #1119, #1120, #1651): their tenant entries, their machines on
// that site's nodes, and their networks, ports, peers, domains, virtual
// addresses, public addresses and VPN clients, with the site's prefix and
// its peer at the exit node. A private site serves its owner; a remote lab site
// every tenant with a machine on it. It never gets the fetch network,
// certificates, domain grants or delegated names, and an untrusted site
// never gets a machine's credentials.
func (e *Execution) siteState(lab D, st site) D {
	if !st.onStar() {
		return lab
	}
	tenants := e.siteTenants(st)
	serves := func(n int) bool { return slices.Contains(tenants, n) }
	out := e.desiredOf(tenants)
	// Lab public addresses bind lab machines only, on the lab's uplink.
	delete(out, "public_ips")
	slim := []D{}
	for _, t := range dicts(out["tenants"]) {
		if serves(integer(t["n"])) {
			slim = append(slim, D{"n": t["n"], "slug": t["slug"], "status": t["status"]})
		}
	}
	out["tenants"] = slim
	machines := []D{}
	for _, m := range dicts(out["machines"]) {
		if !st.admits(m) {
			continue
		}
		m = without(m, labMachineDrops...)
		if st.untrusted() {
			m = without(m, privateMachineDrops...)
		}
		machines = append(machines, m)
	}
	out["machines"] = machines
	// A peer admits another tenant's address into a served tenant's
	// network: that address would point the site at the other tenant, so it
	// stays off. On a remote lab site a peer between 2 tenants it serves goes, as
	// on a lab site: the zone is trusted and holds both tenants' machines.
	peers := []D{}
	for _, g := range dicts(out["peers"]) {
		if slices.ContainsFunc(tenants, func(n int) bool { return ownsSource(str(g["source"]), n, st) }) {
			peers = append(peers, g)
			continue
		}
		slog.Warn("private_site_peer_left_out", "site", st.Name, "peer", str(g["id"]))
	}
	out["peers"] = peers
	// The lab list already holds the frozen machines' names and the ready
	// state; only the served tenants' rows go.
	domains := []D{}
	for _, d := range dicts(lab["domains"]) {
		if serves(integer(d["tenant_n"])) {
			domains = append(domains, d)
		}
	}
	out["domains"] = domains
	// The node's tenant ranges, 10.O.N.0/24 (#1185).
	out["site_prefix"] = st.Prefix
	if own := e.ownEntryState(st); own != nil {
		out["own_entry"] = own
	}
	if peer := e.labPeer(st); peer != nil {
		out["lab_peer"] = peer
	}
	return out
}

// siteTenants are the tenants a star site serves, in order: a private
// site's owner, or each tenant with a machine on a remote lab site's nodes.
func (e *Execution) siteTenants(st site) []int {
	if st.ownerPlaced() {
		return []int{st.Owner}
	}
	out := []int{}
	for _, m := range e.S.Objects("machines") {
		if n := integer(m["tenant_n"]); st.admits(m) && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// desiredOf is the desired state of the given tenants: Desired for one,
// their rows together for more, and no rows for none.
func (e *Execution) desiredOf(tenants []int) D {
	if len(tenants) == 1 {
		return e.S.Desired(tenants[0])
	}
	out := D{"tenants": e.S.Tenants(), "machines": []D{}, "networks": []D{}, "ports": []D{}, "peers": []D{}, "domains": []D{}}
	for _, n := range tenants {
		for k, v := range e.S.Desired(n) {
			if k != "tenants" {
				out[k] = append(dicts(out[k]), dicts(v)...)
			}
		}
	}
	return out
}

// ownsSource reports whether a peer source is inside tenant n's own
// addresses: its lab /24 or its /24 on the star site.
func ownsSource(source string, owner int, st site) bool {
	if !strings.Contains(source, "/") {
		source += "/32"
	}
	p, err := netip.ParsePrefix(source)
	if err != nil {
		return false
	}
	for _, own := range []string{tenantPrefix(owner), privateTenantPrefix(st.Prefix, owner)} {
		if n, err := netip.ParsePrefix(own); err == nil && n.Bits() <= p.Bits() && n.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

// privateTenantPrefix is tenant n's /24 in a private site's 10.O.0.0/16
// (PLAN 8.4), or "" for a prefix that is not one.
func privateTenantPrefix(prefix string, n int) string {
	p, err := netip.ParsePrefix(prefix)
	if err != nil || !p.Addr().Is4() || p.Bits() != 16 {
		return ""
	}
	a := p.Addr().As4()
	return fmt.Sprintf("%d.%d.%d.0/24", a[0], a[1], n)
}

// withoutPrivateMachines is the lab state with no machine of a private
// site: a lab node, the gateway's hosts and the jump host never hold one,
// and its address is in another site's pool (#1098). Reconcile builds every
// lab request from it.
func (e *Execution) withoutPrivateMachines(state D) D {
	machines := []D{}
	for _, m := range dicts(state["machines"]) {
		if !e.P.siteOf(m).onStar() {
			machines = append(machines, m)
		}
	}
	state["machines"] = machines
	return state
}
