package carrel

// Site attributes (#1648): what a site is, as independent properties. Code
// asks a site one of the questions below, never which kind it is: a private
// site, a lab zone and a GPU zone are combinations of the same attributes.
//
//	shape          placement  link  trust      role
//	B09            access     evpn  trusted    home
//	private site   owner      star  untrusted  member
//	lab zone       access     star  trusted    member
//
// A stored row keeps its kind ("lab" or "private") as before; the
// attributes are derived from it when the row is read (siteAttributesOf),
// so the store is unchanged.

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

// autoEntry is whether a machine on the site gets its public SSH port and
// publications on the home site's address without an approval. A trusted
// star site will (#1648); until the exit node routes them it does not.
func (s site) autoEntry() bool { return !s.untrusted() && !s.onStar() }
