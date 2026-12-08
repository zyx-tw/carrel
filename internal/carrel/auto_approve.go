package carrel

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
)

// Automatic approval (PLAN 5.3, 6.10). A request that passes every check a
// filing runs, needs no judgment and stays inside what the tenant already
// owns is approved by carrel itself, at filing time, with the same approval
// an admin would run. Anything else waits for an admin, and the request says
// why in "review".
//
// A special name is approved by itself only when all of these hold:
//   - it is outside the site's own zone (never winlab.tw or a name under it,
//     so auth.winlab.tw and every lab name always reach an admin);
//   - it is outside the control plane's origin host;
//   - no address record exists at the name, so nothing is adopted;
//   - it asks for no private site's machine (that trust boundary stays with
//     an admin);
//   - the tenant owns it: the zone is open to this tenant alone, or the
//     zone holds a TXT record _carrel-owner.<name> whose value is
//     carrel-tenant=<slug>. Carrel never writes such a record, so only the
//     zone's holder can.
//
// A special port is approved by itself only when it is 1024 or above, is not
// on the sensitive list and asks for no private site's machine.

// maxAutoGrants bounds the grants of one kind a tenant may hold when carrel
// approves another by itself: public ports are shared by the whole site and
// every name costs certificate orders on the site's ACME account, so a
// tenant past it asks an admin.
const maxAutoGrants = 5

// autoApprover is who decides an automatic approval.
const autoApprover = "carrel:auto"

// ownerRecordPrefix names the TXT record that proves a tenant owns a name.
const ownerRecordPrefix = "_carrel-owner."

// sensitivePorts are well-known service ports above 1023 that a public
// forward should only open after an admin looks: databases, remote desktops,
// container and cluster control planes, caches and search engines.
var sensitivePorts = []int{
	1433, 1521, 2049, 2375, 2376, 2379, 2380, 3306, 3389, 4369, 5432, 5672,
	5900, 5901, 5984, 5985, 5986, 6379, 6443, 7001, 8086, 9000, 9042, 9092,
	9200, 9300, 10250, 10255, 11211, 15672, 27017, 27018, 50000,
	2181, 2377, 8200, 8500, 8888, 11434,
}

// sensitivePort reports whether a public port needs an admin's look.
func sensitivePort(port int) bool { return port < 1024 || slices.Contains(sensitivePorts, port) }

// ownerRecordName is the TXT record that proves ownership of a name.
func ownerRecordName(kind, name string) string {
	base := strings.TrimPrefix(name, "*.")
	if kind == "srv" {
		base = srvBase(name)
	}
	return ownerRecordPrefix + base
}

// ownerRecordValue is the value the owner record must hold for tenant t.
func ownerRecordValue(t D) string { return "carrel-tenant=" + str(t["slug"]) }

// domainReview says why a domain request needs an admin, or "" when carrel
// may approve it itself.
func (e *Execution) domainReview(r, t D) string {
	kind, name, zone := str(r["domain_kind"]), str(r["name"]), str(r["zone"])
	base := strings.TrimPrefix(name, "*.")
	if kind == "srv" {
		base = srvBase(name)
	}
	switch {
	case zone == "" || zone == specialZone || under(base, specialZone) || under(name, specialZone):
		return "Names in " + specialZone + " are shared by the lab; an admin decides"
	case e.platformName(base):
		return "This name belongs to the platform; an admin decides"
	case boolean(r["existing_record"]):
		return "The name already has records; an admin decides whether to adopt them"
	case r["vmid"] != nil:
		return "A name for a private site's machine is decided by an admin"
	case len(e.grants(integer(t["n"]))) >= maxAutoGrants:
		return fmt.Sprintf("This tenant already holds %d special names; an admin decides on more", maxAutoGrants)
	case e.zoneOnlyFor(zone, integer(t["n"])):
		return ""
	case e.ownerRecordHeld(zone, kind, name, t):
		return ""
	}
	return fmt.Sprintf("The zone %s is shared; add a TXT record %s with the value %s to approve it without an admin, or wait for an admin", zone, ownerRecordName(kind, name), ownerRecordValue(t))
}

// platformName reports whether a name is, sits under, or (as a wildcard's
// base) sits over one of the control plane's own hosts.
func (e *Execution) platformName(base string) bool {
	for _, host := range []string{e.P.Config.OriginHost(), publicHost} {
		if host != "" && (under(base, host) || under(host, base)) {
			return true
		}
	}
	return false
}

// ownerRecordHeld reports whether the zone holds the owner record for tenant
// t, written by someone else than carrel.
func (e *Execution) ownerRecordHeld(zone, kind, name string, t D) bool {
	want, value := ownerRecordName(kind, name), ownerRecordValue(t)
	for _, rec := range e.zoneRecords(e.zoneNamed(zone)) {
		if rec["type"] != "TXT" || str(rec["name"]) != want || strings.HasPrefix(str(rec["comment"]), "carrel") {
			continue
		}
		if strings.Trim(str(rec["content"]), `"`) == value {
			return true
		}
	}
	return false
}

// portReview says why a port request needs an admin, or "" when carrel may
// approve it itself.
func (e *Execution) portReview(r, t D) string {
	port := integer(r["public_port"])
	switch {
	case r["vmid"] != nil || r["machine"] != nil:
		return "A port for a private site's machine is decided by an admin"
	case sensitivePort(port):
		return fmt.Sprintf("Port %d is a well-known service port; an admin decides", port)
	case len(e.specialPorts(integer(t["n"]))) >= maxAutoGrants:
		return fmt.Sprintf("This tenant already holds %d special ports; an admin decides on more", maxAutoGrants)
	}
	return ""
}

// autoApprove approves a filed request of kind k when its review is empty,
// with the approval an admin would run. A review, or an approval that fails
// (the platform cannot serve the name now), leaves the request pending with
// the reason in "review".
func (e *Execution) autoApprove(r, t D, review func() string, approve func(r, a, w D) D) D {
	why := review()
	if why == "" {
		// The approval writes into the request it is given before its
		// transaction commits; a copy keeps a failed commit out of r.
		problem := attempt(func() { approve(clone(r), D{}, D{"sub": autoApprover}) })
		if problem == nil {
			return e.S.Get("requests", str(r["id"]))
		}
		// Only a refusal's own message reaches the member; anything else
		// is the platform's and goes to the log.
		reason := "the platform could not record it"
		if f, ok := problem.(Failure); ok {
			reason = f.Error()
		} else {
			slog.Warn("auto_approve_failed", "request", r["id"], "error", describe(problem))
		}
		why = "Automatic approval failed (" + reason + "); an admin decides"
	}
	r["review"] = why
	e.Put("requests", r["id"], integer(r["tenant_n"]), r)
	return r
}
