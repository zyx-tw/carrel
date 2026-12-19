package carrel

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// unnamedSite names a site whose config has no site key: the name every
// site had before sites were named, and B09's name (#828, #1035).
const unnamedSite = "b09"

// site is one Proxmox cluster the control plane manages (PLAN 2, 8.4): its
// nodes, its public address and what it has. The flat config describes
// the only one until a config lists several (#1036).
type site struct {
	Name          string
	PublicAddress string
	Nodes         []NodeConfig
	Fetch         bool
	NoGateway     bool
	ServiceHosts  []ServiceHostConfig
	IPv6Prefix    string
	// Owner, ID and State are set for a site kept in the store (#1088): its
	// owner tenant, its serial id and its state. Its stored kind stays in
	// the store: code reads the attributes (#1651). A config site leaves
	// them empty.
	Owner  int
	ID     int
	State  string
	Prefix string
	// The site's attributes (#1648): what code asks instead of its kind.
	siteAttributes
}

// Sites lists the lab sites the control plane manages: the config's sites,
// or the one its flat keys describe, then the active stored lab sites
// (#1088). A config site comes first, so the first site stays the home site.
// A private site is never listed: everything that walks Sites (reconcile,
// plugins, backups, quota, agent routes) is lab-wide (PLAN 8.4).
func (p *Platform) Sites() []site {
	out := p.configSites()
	for _, s := range p.storedSites() {
		// A restore holds every star site, remote lab sites too (starSites).
		if !s.ownerPlaced() && !s.untrusted() && s.State == siteActive && !(s.onStar() && p.privateSitesHeld.Load()) {
			out = append(out, s)
		}
	}
	return out
}

// configSites are the sites of config.json.
func (p *Platform) configSites() []site {
	c := p.Config
	out := []site{}
	if len(c.Sites) == 0 {
		out = append(out, site{Name: or(c.Site, unnamedSite), PublicAddress: c.PublicAddress, Nodes: c.Nodes,
			Fetch: c.Fetch, NoGateway: c.NoGateway, ServiceHosts: c.ServiceHosts, IPv6Prefix: c.IPv6Prefix,
			siteAttributes: configSiteAttributes(true)})
	}
	for _, s := range c.Sites {
		out = append(out, site{Name: s.Name, PublicAddress: s.PublicAddress, Nodes: s.Nodes, Fetch: s.Fetch,
			NoGateway: s.NoGateway, ServiceHosts: s.ServiceHosts, IPv6Prefix: s.IPv6Prefix,
			siteAttributes: configSiteAttributes(len(out) == 0)})
	}
	return out
}

// fetches is whether site s has an image fetcher (PLAN 7.8): a config
// site's fetch key, or a remote lab site whose first node's agent reports its own
// fetch container ready (#1941). A private site never has one: its host is
// its owner's, so its agent's word is not taken.
func (p *Platform) fetches(s site) bool {
	if s.untrusted() {
		return false
	}
	if !s.onStar() {
		return s.Fetch
	}
	return p.Hub != nil && len(s.Nodes) > 0 && p.Hub.Capable(s.first().Name, "fetch", time.Now())
}

// home is the first site: what serves a request that does not name a site
// yet, until placement takes one (#1038).
func (p *Platform) home() site { return p.Sites()[0] }

// siteOf is the site of a machine record, through its node.
func (p *Platform) siteOf(m D) site { return p.siteOfNode(str(m["node"])) }

// siteOfNode is the site a node belongs to. A star site's node, a private
// site's or a remote lab site's, belongs to its site in every state, so its
// machines never count on the lab (#1098, #1651). Any other node no site
// lists belongs to the first, as every node did before sites had names.
func (p *Platform) siteOfNode(node string) site {
	for _, s := range p.Sites() {
		if s.has(node) {
			return s
		}
	}
	for _, s := range p.starSites(sitePending, siteActive, siteRevoked) {
		if s.has(node) {
			return s
		}
	}
	return p.home()
}

// nodeConfigs is every node of every site.
func (p *Platform) nodeConfigs() []NodeConfig {
	out := []NodeConfig{}
	for _, s := range p.Sites() {
		out = append(out, s.Nodes...)
	}
	return out
}

// first is the node that serves what belongs to the whole site: image
// files, the fetcher and the desired state's revision.
func (s site) first() nodeRef {
	return nodeRef{Name: s.Nodes[0].Name, Target: s.Nodes[0].Target, OwnerHost: s.ownerPlaced()}
}

// refs is the site's nodes as node references.
func (s site) refs() []nodeRef {
	out := []nodeRef{}
	for _, n := range s.Nodes {
		out = append(out, nodeRef{Name: n.Name, Target: n.Target, OwnerHost: s.ownerPlaced()})
	}
	return out
}

// has is whether a node is one of the site's.
func (s site) has(node string) bool {
	for _, n := range s.Nodes {
		if n.Name == node {
			return true
		}
	}
	return false
}

// labZoneNamed is whether name is a remote lab site in any state: a star site its
// access rule opens (#1648).
func (p *Platform) labZoneNamed(name string) bool {
	for _, s := range p.starSites(sitePending, siteActive, siteRevoked) {
		if s.Name == name && !s.ownerPlaced() {
			return true
		}
	}
	return false
}

// privateNamed is whether name is a private site. Every other name, listed
// or not, is a lab site.
func (p *Platform) privateNamed(name string) bool {
	for _, s := range p.privateSites(sitePending, siteActive, siteRevoked) {
		if s.Name == name {
			return true
		}
	}
	return false
}

// privateOwnedBy is whether name is a private site of tenant n, in any state.
func (p *Platform) privateOwnedBy(name string, n int) bool {
	for _, s := range p.privateSites(sitePending, siteActive, siteRevoked) {
		if s.Name == name && s.Owner == n {
			return true
		}
	}
	return false
}

// sameQuotaSite is whether two site names are charged to one per-site quota
// (#1406): the lab sites share one per tenant, a private site counts only on
// itself. private says whether a name is a private site.
func sameQuotaSite(private func(string) bool, a, b string) bool {
	if a == b {
		return true
	}
	return !private(a) && !private(b)
}

// siteNamed is the site with this name, and whether there is one.
func (p *Platform) siteNamed(name string) (site, bool) {
	for _, s := range p.Sites() {
		if s.Name == name {
			return s, true
		}
	}
	// A former name of the home site is the home site (#1688).
	if slices.Contains(p.Config.SiteAliases, name) {
		return p.home(), true
	}
	return site{}, false
}

// objectSite is the site a plugin record belongs to: its machine's while
// the machine is here, else the site recorded with it (#1037).
func (e *Execution) objectSite(o pluginObject) site {
	if m := e.S.Get("machines", str(o.VMID)); m != nil {
		return e.P.siteOf(m)
	}
	// An empty or unknown name is the first site, as every record from before
	// sites had names.
	if s, ok := e.P.siteNamed(o.Site); ok {
		return s
	}
	return e.P.home()
}

// storageKey is the row key of a tenant's storage sample on a site: the
// tenant number on the home site, as before sites had names, and
// "<tenant>:<site>" on another (#1048).
func (p *Platform) storageKey(tenant int, site string) string {
	if site == "" || site == p.home().Name {
		return fmt.Sprint(tenant)
	}
	return fmt.Sprintf("%d:%s", tenant, site)
}

// HomeSite is the name of the config's first site.
func (c Config) HomeSite() string { return (&Platform{Config: c}).home().Name }

// recordSite is the site a plugin record belongs to: a record from before it
// had a site reads as home (#1037).
func recordSite(o pluginObject, home string) string { return or(o.Site, home) }

// usableSites are the sites tenant t may place machines on: every lab site
// its access rule admits (siteOpenTo, #1409), and the tenant's own active
// private site (PLAN 8.4, #1098). A private site's owner is a personal
// tenant, so a group tenant never has one. A call with no tenant
// (capacity_get) sees the open lab sites only.
func (e *Execution) usableSites(t D) []site {
	out := []site{}
	for _, s := range e.P.Sites() {
		if t == nil {
			if e.siteAccessOf(s.Name).Mode == siteOpen {
				out = append(out, s)
			}
		} else if e.siteOpenTo(s.Name, t) {
			out = append(out, s)
		}
	}
	if t == nil {
		return out
	}
	for _, s := range e.P.privateSites(siteActive) {
		if s.Owner == integer(t["n"]) {
			out = append(out, s)
		}
	}
	return out
}

// entryKind is the kind of public entry a call would give a machine.
type entryKind int

const (
	entryPort     entryKind = iota // a public port
	entryName                      // a name through the HTTPS gateway
	entryVIP                       // a virtual address it may hold
	entryPublicIP                  // a lab public address bound to it
	entryPeer                      // another tenant's peer into it
)

// labZoneRefusals say why a remote lab site's machine takes no entry of a kind
// (PLAN 8.4, #1851).
var labZoneRefusals = map[entryKind]string{
	entryVIP:      "A machine on a remote lab site cannot hold a virtual address: guests move one inside a shared lab network (10.200.N.0/24 over EVPN), and a remote site's machines sit on their own routed 10.<site>.N.0/24",
	entryPublicIP: "A machine on a remote lab site cannot take a lab public address: the address binds on the lab's uplink at the home site, and a remote site has none; use port_create or domain_create",
	entryPeer:     "A machine on a remote lab site takes no peer from another tenant: the star carries each tenant's own traffic only; use port_create for a public port",
}

// refusePortEntry fails a call that would open a public port to a machine
// of a site without port entry: a private site's, which an admin approves
// one by one (#1102).
func (e *Execution) refusePortEntry(m D) { e.refuseEntry(m, entryPort) }

// refuseEntry fails a call that would give machine m public entry of this
// kind where its site takes none: a private site's machine every kind
// (an admin approves its ports and names one by one, #1102), a remote lab site's
// a virtual or public address or another tenant's peer (#1851).
func (e *Execution) refuseEntry(m D, kind entryKind) {
	if m == nil || str(m["node"]) == "" {
		return
	}
	st := e.P.siteOf(m)
	switch {
	case st.autoEntry(), kind == entryPort && st.portEntry(), kind == entryName && st.nameEntry():
	case st.untrusted():
		fail("invalid", "A machine on a private site cannot be published yet", D{"machine": m["name"], "site": st.Name, "recovery": "revise_request"})
	default:
		fail("invalid", labZoneRefusals[kind], D{"machine": m["name"], "site": st.Name, "recovery": "revise_request"})
	}
}

// siteFor is the site a call that places machines uses (PLAN 8.4): the one
// it names; else the home site when the tenant can use it, so opening a
// zone to a tenant changes nothing for calls that name no site (#1648);
// else the only one the tenant can use. Naming none while the tenant can
// use 2 or more and not the home site is refused with the list. An operation keeps the
// site it chose, so a retry places on the same one; the arguments stay as
// sent, so an idempotency key still matches them.
func (e *Execution) siteFor(t, a D) site {
	usable := e.usableSites(t)
	if e.Op != nil && e.Op["site"] != nil {
		// A private site is found among the tenant's own sites only; a lab
		// site the configuration dropped is refused as before.
		for _, s := range usable {
			if s.ownerPlaced() && s.Name == str(e.Op["site"]) {
				return s
			}
		}
		return e.P.savedSite(str(e.Op["site"]))
	}
	names := []string{}
	for _, s := range usable {
		names = append(names, s.Name)
	}
	var chosen site
	switch name := str(a["site"]); {
	case name != "":
		i := slicesIndex(names, name)
		if i < 0 {
			failSaying("invalid", "", "Unknown site {site}; this tenant can use {sites}", D{"site": name, "sites": strings.Join(names, ", ")}, D{"sites": names, "recovery": "revise_request"})
		}
		chosen = usable[i]
	case slicesIndex(names, e.P.home().Name) >= 0:
		chosen = usable[slicesIndex(names, e.P.home().Name)]
	case len(usable) == 1:
		chosen = usable[0]
	default:
		failSaying("invalid", "", "Name a site with site: this tenant can use {sites}", D{"sites": strings.Join(names, ", ")}, D{"sites": names, "recovery": "revise_request"})
	}
	if e.Op != nil {
		e.Op["site"] = chosen.Name
	}
	e.site = chosen.Name
	return chosen
}

// recordSite saves the site an operation acts on, before its backend call, so
// a failure names it (#1302). Placement that chose a site keeps its choice.
func (e *Execution) recordSite(at site) {
	if e.Op != nil && e.Op["site"] == nil {
		e.Op["site"] = at.Name
	}
	if e.site == "" {
		e.site = at.Name
	}
}

// failureSite is the site a refused call names: the one it acts on, else
// a configured site the arguments name, else none, which is the home site
// (#1957). A request on a remote lab site refused before placement, an unknown
// ISO say, names the zone, not the home site.
func (e *Execution) failureSite(a D) string {
	if e.site != "" {
		return e.site
	}
	name := str(a["site"])
	if name == "" {
		return ""
	}
	if s, ok := e.P.siteNamed(name); ok {
		return s.Name
	}
	for _, s := range e.P.storedSites() {
		if s.Name == name {
			return s.Name
		}
	}
	return ""
}

func slicesIndex(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return -1
}

// frozenSite is the site a frozen machine thaws on: the site it froze on,
// or, for a row from before rows named it, the site of its last node. A node
// no site lists is refused, as a gone site is: with two or more sites a guess
// could act on the wrong site's storage. A row with neither site nor node
// falls back to the only site, and only when exactly one is configured.
func (p *Platform) frozenSite(f D) site {
	if name := str(f["site"]); name != "" {
		return p.savedSite(name)
	}
	if node := str(f["node"]); node != "" {
		for _, s := range p.Sites() {
			if s.has(node) {
				return s
			}
		}
		failSaying("conflict", "", "Node {node} is no longer configured", D{"node": node}, D{"node": node})
	}
	if sites := p.Sites(); len(sites) == 1 {
		return sites[0]
	}
	fail("conflict", "The frozen record names neither a site nor a node", D{})
	return site{}
}

// savedSite is the site a record names. A name the configuration no longer
// lists is refused: placing the record on another site would move it to
// another cluster.
func (p *Platform) savedSite(name string) site {
	if s, ok := p.siteNamed(name); ok {
		return s
	}
	failSaying("conflict", "", "Site {site} is no longer configured", D{"site": name}, D{"site": name})
	return site{}
}

// namedSite is the site of the node node_drain acts on, or the site an
// import names, which fetches there (#1941); none for any other tool, whose
// handler checks the site it acts on (a migrate's node is its target, not
// where the machine is). A name no site has is left to the handler, which
// says which sites the tenant can use.
func (e *Execution) namedSite(tool string, a D) []site {
	if name := str(a["node"]); name != "" && tool == "node_drain" {
		for _, s := range e.P.Sites() {
			if s.has(name) {
				return []site{s}
			}
		}
	}
	if name := str(a["site"]); name != "" && (tool == "iso_import" || tool == "image_import") {
		if s, ok := e.P.siteNamed(name); ok {
			return []site{s}
		}
	}
	return nil
}
