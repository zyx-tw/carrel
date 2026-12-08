package carrel

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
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

// A quota request is approved by itself (PLAN 5.2, 5.3) only when it is small
// and short: the increase is at most half the default limit of the
// dimension, it ends within autoQuotaDays, it names no site (a private site's
// quota stays with an admin), no other end date controls the dimension, the
// dimension is one whose growth the site can measure, and the lab sites have
// that much room left with storage at the ok watermark.

// autoQuotaDays is the longest end date carrel grants by itself.
const autoQuotaDays = 30

// autoQuotaShare is the share of a dimension's default limit carrel adds by
// itself.
const autoQuotaShare = 0.5

// autoQuotaDims are the dimensions carrel raises by itself. Public ports,
// domains and addresses are shared by the site and stay with an admin.
var autoQuotaDims = map[string]bool{"vcpu": true, "memory_mb": true, "disk_gb": true, "frozen_gb": true, "machines": true, "networks": true, "images_gb": true, "services": true, "service_gb": true}

// quotaReview says why a quota request needs an admin, or "" when carrel may
// approve it itself.
func (e *Execution) quotaReview(r, t D) string {
	dim, site := str(r["dimension"]), str(r["site"])
	current, amount := num(e.limitAt(t, dim, site)), num(r["amount"])
	most := num(DefaultQuota[dim]) * autoQuotaShare
	switch {
	case !autoQuotaDims[dim]:
		return "Quota " + dim + " is raised only by an admin"
	case site != "":
		return "A site's own quota is decided by an admin"
	case str(r["until"]) == "":
		return fmt.Sprintf("Give until, at most %d days ahead, to have it approved without an admin; a lasting limit is decided by an admin", autoQuotaDays)
	case parseExpiry(str(r["until"])).After(time.Now().AddDate(0, 0, autoQuotaDays)):
		return fmt.Sprintf("until is more than %d days ahead; an admin decides", autoQuotaDays)
	case current < num(DefaultQuota[dim]):
		// An admin set this tenant below the default on purpose.
		return "This limit was set below the default by an admin; an admin decides"
	case amount-current > most:
		return fmt.Sprintf("The increase is %g; carrel grants at most %g (half the default limit of %s) by itself, an admin decides on more", amount-current, most, dim)
	case e.expiringGrant(t, dim, site):
		return "An end date already controls " + dim + "; an admin decides"
	case e.recentAutoQuota(t, dim):
		return fmt.Sprintf("Carrel raised %s by itself in the last %d days; an admin decides on another raise", dim, 2*autoQuotaDays)
	}
	return e.roomFor(dim, amount-current)
}

// expiringGrant reports whether an approved request with an end date holds
// the dimension.
func (e *Execution) expiringGrant(t D, dim, site string) bool {
	return find(e.S.Objects("requests", integer(t["n"])), func(r D) bool {
		return r["status"] == "approved" && str(r["until"]) != "" && r["dimension"] == dim && str(r["site"]) == site
	}) != nil
}

// recentAutoQuota reports whether carrel raised the dimension by itself in
// the last 2 * autoQuotaDays days, so a raise cannot be renewed for ever.
func (e *Execution) recentAutoQuota(t D, dim string) bool {
	since := float64(time.Now().AddDate(0, 0, -2*autoQuotaDays).Unix())
	return find(e.S.Objects("requests", integer(t["n"])), func(r D) bool {
		return r["kind"] == "quota" && r["dimension"] == dim && r["decided_by"] == autoApprover && num(r["created_at"]) >= since
	}) != nil
}

// roomFor says why the lab sites cannot take an increase of a dimension, or
// "" when they can: every node answers, storage is at the ok watermark, and
// the allocatable room left covers the increase.
func (e *Execution) roomFor(dim string, increase float64) string {
	var c D
	if problem := attempt(func() { c = e.Capacity(nil, true) }); problem != nil || c["unavailable_nodes"] != nil || len(obj(c["allocatable"])) == 0 {
		return "The site's capacity is unknown right now; an admin decides"
	}
	policy := obj(c["policy"])
	if str(policy["storage_watermark"]) != "ok" || boolean(policy["storage_admission_blocked"]) {
		return "The site's storage is past its ok watermark; an admin decides"
	}
	left := func(key string) float64 { return num(obj(obj(c["allocatable"])[key])["remaining"]) }
	switch dim {
	case "vcpu":
		if left("vcpu") < increase {
			return fmt.Sprintf("The site has %g vCPU left to allocate; an admin decides", left("vcpu"))
		}
	case "memory_mb":
		if left("memory_gib")*1024 < increase {
			return fmt.Sprintf("The site has %g GiB of memory left to allocate; an admin decides", left("memory_gib"))
		}
	case "disk_gb", "frozen_gb", "images_gb", "service_gb":
		if left("disk_gib") < increase {
			return fmt.Sprintf("The site has %g GiB of disk left to allocate; an admin decides", left("disk_gib"))
		}
	}
	return ""
}
