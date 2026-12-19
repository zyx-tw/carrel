package carrel

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Site attributes (#1648): what a site is, as independent properties. Code
// asks a site one of the questions below, never which kind it is: a private
// site, a remote lab site and a GPU zone are combinations of the same attributes.
//
//	shape          placement  link  trust      role
//	B09            access     evpn  trusted    home
//	private site   owner      star  untrusted  member
//	remote lab site       access     star  trusted    member
//
// A stored row keeps its kind ("lab" or "private"). Its attributes column
// (schema 8) is NULL for a row whose kind says it all (siteAttributesOf),
// or holds the attributes of another shape, checked by
// storedSiteAttributes. A remote lab site is kind private with attributes.

// Who may place machines on a site.
const (
	// placementAccess: any tenant the site's access rule admits (#1409).
	placementAccess = "access"
	// placementOwner: the one personal tenant that paired the site.
	placementOwner = "owner"
)

// How a site's tenant networks reach the rest of carrel.
const (
	// linkEVPN: tenant n's 10.200.N.0/24 over the cluster's own EVPN.
	linkEVPN = "evpn"
	// linkStar: the WireGuard star to the home site's exit node, with
	// 10.<site>.<tenant>.0/24, reached only through the site's agent
	// (PLAN 8.4).
	linkStar = "star"
)

// Whether carrel trusts the site's hosts.
const (
	trustTrusted = "trusted"
	// trustUntrusted: someone outside the lab has root on the host, so its
	// answers are checked, it gets only its own tenant's state, it runs no
	// lab feature and every public entry to it is approved one by one.
	trustUntrusted = "untrusted"
)

// What part of the control plane a site hosts.
const (
	// roleHome: CT 100 and CT 101, the exit node, the gateway and the
	// public address. The first config site.
	roleHome   = "home"
	roleMember = "member"
)

// siteAttributes are a site's attributes.
type siteAttributes struct {
	Placement    string
	Link         string
	Trust        string
	Role         string
	Capabilities siteCapabilities
}

// siteCapabilities is what a site's hardware offers a machine request
// (#1648). Placement filters on it; an empty list offers nothing.
type siteCapabilities struct {
	GPUs []siteGPU `json:"gpus,omitempty"`
	DPUs []siteDPU `json:"dpus,omitempty"`
}

// siteGPU is one GPU model a site offers. Mode is how a machine gets it,
// "passthrough" or "vgpu"; which one carrel supports is not decided yet.
type siteGPU struct {
	Model string `json:"model"`
	Count int    `json:"count"`
	Mode  string `json:"mode,omitempty"`
}

// siteDPU is one DPU model a site offers.
type siteDPU struct {
	Model string `json:"model"`
	Count int    `json:"count"`
}

// configSiteAttributes are the attributes of a config site: the first is
// the home site, as home() is.
func configSiteAttributes(first bool) siteAttributes {
	role := roleMember
	if first {
		role = roleHome
	}
	return siteAttributes{Placement: placementAccess, Link: linkEVPN, Trust: trustTrusted, Role: role}
}

// siteAttributesOf are the attributes of a stored row of this kind. A lab
// row is a trusted site open by its access rule on the cluster's own EVPN,
// as a config site is; a private row is its owner's host on the star.
func siteAttributesOf(kind string) siteAttributes {
	if kind == siteKindPrivate {
		return siteAttributes{Placement: placementOwner, Link: linkStar, Trust: trustUntrusted, Role: roleMember}
	}
	return siteAttributes{Placement: placementAccess, Link: linkEVPN, Trust: trustTrusted, Role: roleMember}
}

// ownerPlaced is whether only the site's owner places machines on it.
func (s site) ownerPlaced() bool { return s.Placement == placementOwner }

// onStar is whether the site joins over the WireGuard star: its nodes are
// reached through their agents only, its machines take 10.<site>.N
// addresses and report to their node's gateway.
func (s site) onStar() bool { return s.Link == linkStar }

// untrusted is whether someone outside the lab has root on the site's hosts.
func (s site) untrusted() bool { return s.Trust == trustUntrusted }

// autoEntry is whether a machine on the site may take every kind of
// public entry without an approval: ports, names, virtual and public
// addresses, and other tenants' peers. A site on the cluster's own EVPN;
// a remote lab site takes ports and names only (portEntry, nameEntry, #1851).
func (s site) autoEntry() bool { return !s.untrusted() && !s.onStar() }

// portEntry is whether a machine on the site gets its public SSH port and
// opens ports on the home site's address without an approval: every
// trusted site. A remote lab site's ports reach it through the exit node and its
// tunnel (#1648).
func (s site) portEntry() bool { return !s.untrusted() }

// nameEntry is whether a machine on the site takes names through the home
// site's HTTPS gateway without an approval: every trusted site. A lab
// zone's names are proxied over its tunnel from the gateway's address, as
// an approved name of a private site's machine is (#1102, #1851).
func (s site) nameEntry() bool { return !s.untrusted() }

// entryAddress is the public address a site's machines are reached on: its
// own for a site on the EVPN, the home site's for a remote lab site, whose ports
// the home site's exit node forwards over the star. A private site has none
// here (its own address is PLAN 8.4.1).
func (p *Platform) entryAddress(s site) string {
	switch {
	case s.untrusted():
		return ""
	case s.onStar():
		return p.home().PublicAddress
	}
	return s.PublicAddress
}

// storedAttributes is the attributes column of a paired site.
type storedAttributes struct {
	Placement    string           `json:"placement"`
	Link         string           `json:"link"`
	Trust        string           `json:"trust"`
	Capabilities siteCapabilities `json:"capabilities"`
}

// storedSiteAttributes reads a row's attributes: its kind's when the column
// is NULL, else the column's, refused unless it is a shape carrel knows.
// A stored site is never the home site. The kind still bounds the column,
// so a reader that knows only kinds is never wider than the row: a private
// row stays on the star, a lab row stays a trusted EVPN site.
func storedSiteAttributes(kind string, column any) (siteAttributes, error) {
	if column == nil || str(column) == "" {
		return siteAttributesOf(kind), nil
	}
	var a storedAttributes
	dec := json.NewDecoder(strings.NewReader(str(column)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&a); err != nil {
		return siteAttributes{}, fmt.Errorf("attributes: %w", err)
	}
	if dec.More() {
		return siteAttributes{}, fmt.Errorf("attributes: data after the object")
	}
	out := siteAttributes{Placement: a.Placement, Link: a.Link, Trust: a.Trust, Role: roleMember, Capabilities: a.Capabilities}
	switch {
	case a.Placement != placementAccess && a.Placement != placementOwner:
		return out, fmt.Errorf("placement %q is neither access nor owner", a.Placement)
	case a.Link != linkEVPN && a.Link != linkStar:
		return out, fmt.Errorf("link %q is neither evpn nor star", a.Link)
	case a.Trust != trustTrusted && a.Trust != trustUntrusted:
		return out, fmt.Errorf("trust %q is neither trusted nor untrusted", a.Trust)
	case a.Trust == trustUntrusted && (a.Placement != placementOwner || a.Link != linkStar):
		return out, fmt.Errorf("an untrusted site is its owner's, on the star")
	case a.Placement == placementOwner && a.Trust == trustTrusted:
		// No shape has it: a site its owner alone uses is the owner's host,
		// and carrel checks what that host answers.
		return out, fmt.Errorf("a site placed by its owner is untrusted")
	case a.Link == linkEVPN && (a.Trust != trustTrusted || a.Placement != placementAccess):
		return out, fmt.Errorf("a site on the cluster's EVPN is trusted and open by its access rule")
	case kind == siteKindPrivate && a.Link != linkStar:
		return out, fmt.Errorf("a private row stays on the star")
	case kind == siteKindLab && a.Link != linkEVPN:
		return out, fmt.Errorf("a lab row stays on the EVPN")
	}
	if err := a.Capabilities.check(); err != nil {
		return out, err
	}
	return out, nil
}

// check refuses a capability list carrel could not place against.
func (c siteCapabilities) check() error {
	for _, g := range c.GPUs {
		if g.Model == "" || g.Count < 1 || g.Mode != "" && g.Mode != "passthrough" && g.Mode != "vgpu" {
			return fmt.Errorf("GPU %q: a model, a count of 1 or more and a mode of passthrough or vgpu", g.Model)
		}
	}
	for _, d := range c.DPUs {
		if d.Model == "" || d.Count < 1 {
			return fmt.Errorf("DPU %q: a model and a count of 1 or more", d.Model)
		}
	}
	return nil
}

// gpuNeed is the GPUs a machine request asks for (#1648).
type gpuNeed struct {
	Model string
	Count int
}

// gpuNeedOf reads a request's gpu argument, and whether it has one. The
// schema bounds it; count defaults to 1.
func gpuNeedOf(a D) (gpuNeed, bool) {
	g := obj(a["gpu"])
	if len(g) == 0 {
		return gpuNeed{}, false
	}
	return gpuNeed{Model: str(g["model"]), Count: max(1, integer(g["count"]))}, true
}

// offers is whether the site offers need: that model, that many.
func (s site) offers(need gpuNeed) bool {
	for _, g := range s.Capabilities.GPUs {
		if g.Model == need.Model && g.Count >= need.Count {
			return true
		}
	}
	return false
}

// public is what catalog_get shows of the capabilities: empty lists, not
// missing ones, for a site that offers nothing.
func (c siteCapabilities) public() D {
	gpus, dpus := []D{}, []D{}
	for _, g := range c.GPUs {
		gpus = append(gpus, D{"model": g.Model, "count": g.Count, "mode": or(g.Mode, "undecided")})
	}
	for _, d := range c.DPUs {
		dpus = append(dpus, D{"model": d.Model, "count": d.Count})
	}
	return D{"gpus": gpus, "dpus": dpus}
}

// refuseGPU fails a machine request that asks for GPUs (#1648). Placement
// keeps the sites the tenant can use, or the one it names, that offer the
// model and count; with none, the refusal names each site and what it
// offers. Carrel attaches no GPU yet (passthrough or vGPU is not decided),
// so a site that offers it is refused too: a machine made there would have
// no GPU. Neither refusal is a shortage a retry fixes.
func (e *Execution) refuseGPU(t, a D) {
	need, ok := gpuNeedOf(a)
	if !ok {
		return
	}
	offered, offering, name := []D{}, []string{}, str(a["site"])
	usable := e.usableSites(t)
	if name != "" && !slices.ContainsFunc(usable, func(s site) bool { return s.Name == name }) {
		// A site the tenant cannot use: siteFor refuses it with the list.
		return
	}
	for _, s := range usable {
		if name != "" && s.Name != name {
			continue
		}
		offered = append(offered, D{"site": s.Name, "gpus": s.Capabilities.public()["gpus"]})
		if s.offers(need) {
			offering = append(offering, s.Name)
		}
	}
	want := fmt.Sprintf("%d %s", need.Count, need.Model)
	if len(offering) == 0 {
		failSaying("capacity_exhausted", "", "No site this tenant can use offers {gpu} GPU", D{"gpu": want}, D{"gpu": D{"model": need.Model, "count": need.Count},
			"sites": offered, "recovery": "revise_request"})
	}
	failSaying("unsupported", "", "Carrel does not attach GPUs to machines yet; {sites} offers {gpu}", D{"sites": strings.Join(offering, ", "), "gpu": want}, D{"gpu": D{"model": need.Model, "count": need.Count},
		"sites": offering, "recovery": "revise_request"})
}
