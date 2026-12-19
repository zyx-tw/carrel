package carrel

import (
	"net/netip"
	"slices"
)

// A remote lab site pairs as a private site does (#1648): an admin mints a code
// with site_pair lab_zone, carrel-agent -pair redeems it, and an admin
// approves the request. The zone and its name come from the admin's code,
// never from the agent, and a leaked token alone files a request, nothing
// more: approval is a separate step that shows the agent's key.
//
// A remote lab site is trusted and serves every tenant its access rule opens, so
// its row differs from a private site's in 3 ways: its attributes say so,
// its octet is below 10.64, where no tenant's default networks are, and
// it starts closed (site_access limited, nobody named).

// labZoneAttributes is the attributes column of a remote lab site.
const labZoneAttributes = `{"placement":"access","link":"star","trust":"trusted"}`

// lastZoneOctet is the last octet a remote lab site takes: 10.64.0.0/10 holds the
// tenants' default networks (defaultNetworks), and a zone serves them all.
const lastZoneOctet = 63

// labZoneNameFree fails unless name can be a new remote lab site's: a site name
// no config site and no stored row, in any state, has.
func (e *Execution) labZoneNameFree(name string, _ string) {
	// A letter first, as site_revoke and site_access_update take it.
	if !sitePattern.MatchString(name) || name[0] < 'a' || name[0] > 'z' {
		fail("invalid", "A remote lab site's name starts with a letter, then lowercase letters, digits and hyphens, at most 32", D{"recovery": "revise_request"})
	}
	for _, s := range e.P.configSites() {
		if s.Name == name {
			fail("conflict", "A lab site already has that name", D{"site": name, "recovery": "revise_request"})
		}
	}
	for _, v := range e.S.queryPairedSites() {
		if v.Name == name {
			fail("conflict", "A paired site already has that name, in any state", D{"site": name, "state": v.State, "recovery": "revise_request"})
		}
	}
}

// peekZoneOctet is the octet the next remote lab site takes, read only. It must
// overlap no tenant's managed network: every tenant may come to use the
// zone.
func (s *Store) peekZoneOctet(rows []site, m siteMarks) int {
	taken := []netip.Prefix{}
	for _, v := range s.Objects("networks") {
		if p, err := netip.ParsePrefix(str(v["cidr"])); err == nil && v["mode"] == "managed" {
			taken = append(taken, p)
		}
	}
	next := s.peekOctet(rows, m, lastZoneOctet, func(o int) bool {
		p := netip.MustParsePrefix(privatePrefix(o))
		return slices.ContainsFunc(taken, p.Overlaps)
	})
	if next > lastZoneOctet {
		fail("capacity_exhausted", "No address pool below 10.64 is left for a remote lab site", D{"pool": "lab_zone_octets",
			"limit": lastZoneOctet, "recovery": "contact_administrator"})
	}
	return next
}

// carrelNodeTaken fails when a config node or an active stored node
// already uses carrel, the new site's node name, as its name or target:
// storedSites would leave the new row out.
func (e *Execution) carrelNodeTaken(rows []site, carrel string) {
	taken := []NodeConfig{}
	for _, c := range e.P.configSites() {
		taken = append(taken, c.Nodes...)
	}
	for _, v := range rows {
		// As in storedSites, an active row takes precedence over a pending
		// or revoked one, so only an active row blocks.
		if v.State != siteActive {
			continue
		}
		for _, vn := range v.Nodes {
			taken = append(taken, NodeConfig{Name: pairedNodeName(v.ID, vn.Name), Target: vn.Target})
		}
	}
	for _, cn := range taken {
		if cn.Name == carrel || cn.Target == carrel {
			failSaying("conflict", "", "A lab node already uses the node name {node}; rename that node or reject the request", D{"node": carrel}, D{"recovery": "revise_request"})
		}
	}
}

// approveLabZone approves or previews a remote lab site request. The zone does
// not depend on the tenant of the admin who paired it, so that tenant's
// state is not checked; its name and key are checked again here.
func (e *Execution) approveLabZone(dry bool, w, r D) D {
	n, name := integer(r["tenant_n"]), str(r["lab_zone"])
	e.labZoneNameFree(name, str(r["id"]))
	_, key, err := checkPairingCSR(str(r["csr"]))
	if err != nil || !secureEqual(key, str(r["key_sha256"])) {
		fail("conflict", "The request's certificate request does not match its key; reject it", D{"recovery": "revise_request"})
	}
	nodes, err := starNodes(name, []NodeConfig{{Name: str(r["node"])}})
	if err != nil {
		fail("conflict", "The request names no usable node; reject it", D{"recovery": "revise_request"})
	}
	// What the admin approves: a trusted site every tenant its access rule
	// opens may use, holding the key the agent showed.
	zone := D{"name": name, "kind": "lab_zone", "trust": trustTrusted, "key_sha256": key, "node": nodes[0].Name, "access": siteLimited}
	if dry {
		rows, marks := e.S.queryPairedSites(), e.readSiteMarks()
		zone["prefix"] = privatePrefix(e.S.peekZoneOctet(rows, marks))
		e.carrelNodeTaken(rows, pairedNodeName(e.S.nextSiteID(rows, marks), nodes[0].Name))
		r["status"] = "planned_approval"
		return D{"request": publicRequests([]D{r})[0], "dry_run": true, "site": zone}
	}
	var out D
	defer e.S.reloadPairedSites()
	e.Transaction(func(tx *Execution) {
		rows := tx.S.queryPairedSites()
		tx.labZoneNameFree(name, str(r["id"]))
		marks := tx.readSiteMarks()
		octet := tx.S.peekZoneOctet(rows, marks)
		tx.S.SitePut(privatePoolKind, privatePoolID, D{"next": octet + 1})
		id := tx.S.nextSiteID(rows, marks)
		if err := tx.S.insertLabZone(id, n, name, privatePrefix(octet), nodes); err != nil {
			fail("backend_unavailable", "The store could not be written", D{"recovery": "retry_infrastructure"})
		}
		carrel := pairedNodeName(id, nodes[0].Name)
		tx.carrelNodeTaken(rows, carrel)
		// Closed until an admin names who may use it (site_access_update).
		tx.putSiteAccess(siteAccess{Site: name, Mode: siteLimited})
		tx.writeSiteMarks(siteMarks{NextSiteID: id + 1, NextOctet: octet + 1})
		r["status"], r["decided_by"] = "approved", w["sub"]
		r["site_id"], r["site"], r["prefix"] = id, name, privatePrefix(octet)
		tx.Put("requests", r["id"], n, r)
		tx.S.Log(str(w["sub"]), n, "lab_zone_approve", D{"request": r["id"], "site": name, "site_id": id, "prefix": privatePrefix(octet), "key_sha256": key}, "ok")
		zone["id"], zone["state"], zone["prefix"], zone["node"] = id, siteActive, privatePrefix(octet), carrel
		out = D{"request": publicRequests([]D{r})[0], "dry_run": false, "site": zone,
			"next_action": "The zone is closed: open it to tenants with site_access_update once its agent has signed in."}
	})
	e.P.siteMarksChanged()
	out["site_marks_offsite"] = e.P.siteMarksOffsite()
	return out
}
