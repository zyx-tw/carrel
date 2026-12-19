package carrel

import (
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

func (e *Execution) Admin(tool string, a, w D) D {
	dry := boolean(a["dry_run"])
	switch tool {
	case "error_get":
		return e.errorGet(str(a["error_id"]))
	case "error_list":
		return e.errorList(!boolean(a["all"]))
	case "tenant_list":
		out := []D{}
		grace := map[int]D{}
		for _, r := range e.S.Rows("SELECT n,grace_started_at,grace_reason FROM tenants") {
			grace[integer(r["n"])] = r
		}
		for _, t := range e.S.Tenants() {
			// images_gb is outside Quota: the admin form shows its limit too.
			// following_default: the plugin dimensions it has no limit of its
			// own for (#2084), so the admin form can show them blank.
			row := merge(t, D{"quota": e.Quota(t, ""), "images_gb": e.imageUsage(t)}, e.graceFields(grace[integer(t["n"])]))
			if f, ok := e.quotaPlugins(t, D{})["following_default"]; ok {
				row["following_default"] = f
			}
			out = append(out, row)
		}
		// skillUsage reads the whole audit log: 20 ms for 15,600 rows (#2009).
		// The summary leaves skills out; detail=full shows them. The plugins'
		// dimensions, defaults and titles are named once, as quota_get names them.
		plugins := without(e.quotaPlugins(D{}, D{}), "following_default")
		return merge(plugins, D{"default_limit": e.defaultLimit(), "tenants": out, "skills": e.skillUsage()})
	case "node_list":
		nodes := []D{}
		// Every node's inventory is asked for at once: one at a time, the
		// admin page waited for the sum of them (2.3 s on 4 nodes).
		all := e.P.Nodes()
		if a["node"] != nil {
			all = slices.DeleteFunc(slices.Clone(all), func(n nodeRef) bool { return n.Name != str(a["node"]) })
			if len(all) == 0 {
				fail("not_found", "No such node", D{"resource": a["node"]})
			}
		}
		inventories := make([]any, len(all))
		failures := make([]any, len(all))
		statuses := make([]D, len(all))
		var wg sync.WaitGroup
		for i, n := range all {
			if e.P.onAgent(n.Name) {
				if statuses[i] = e.P.Hub.Status(n.Name, time.Now()); statuses[i]["connected"] != true {
					continue
				}
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				failures[i] = attempt(func() { inventories[i] = e.Call(D{"op": "inventory"}, n.Target) })
			}()
		}
		wg.Wait()
		for i, n := range all {
			entry := D{"name": n.Name, "target": n.Target, "drained": e.drained(n.Name)}
			if since := e.drainedSince(n.Name); since > 0 {
				entry["drained_since"] = eventTime(since)
			}
			if a["node"] != nil {
				entry["guests"] = e.nodeGuests(n)
			}
			if e.P.onAgent(n.Name) {
				// The agent's own report: a node left on another protocol or
				// release shows here (#561), also when it cannot run inventory.
				status := statuses[i]
				entry["agent"] = status
				if status["connected"] != true {
					entry["error"] = D{"code": "agent_not_connected", "message": "The node's agent is not polling; see agent.protocol and agent.last_poll"}
					nodes = append(nodes, entry)
					continue
				}
			}
			// capacity is what admission makes of the inventory: committed
			// against limits, and how full the node's storage really is.
			inventory := inventories[i]
			if r := failures[i]; r != nil {
				if !e.P.onAgent(n.Name) {
					panic(r)
				}
				// An agent node that stops answering does not hide the others.
				code := "backend_unavailable"
				if f, ok := r.(Failure); ok {
					code, _ = obj(f.Result["error"])["code"].(string)
				}
				entry["error"] = D{"code": code, "message": "The node's agent did not answer inventory"}
				nodes = append(nodes, entry)
				continue
			}
			reservations, snapshots := e.nodeLoad(n, nil)
			programs := obj(obj(inventory)["programs"])
			entry = merge(entry, D{"capacity": summarize(obj(inventory), reservations, snapshots, time.Now(), n.OwnerHost), "inventory": inventory,
				"programs": programs, "programs_current": programs["version"] == Version && programs["intact"] == true})
			// Whether the node holds the last state this control plane sent
			// it; unknown until this process has reconciled the node (#603).
			if sent, ok := e.P.desired.Load(n.Name); ok {
				entry["desired_current"] = obj(obj(inventory)["desired"])["revision"] == sent
			}
			// The Proxmox services the node needs; unknown for a node whose
			// programs predate the report (#879).
			if services, ok := obj(inventory)["services"].(map[string]any); ok {
				entry["services_ok"] = servicesActive(services)
			}
			nodes = append(nodes, entry)
		}
		// A node whose programs came from another release than the control
		// plane is listed, so a half finished upgrade or rollback shows (#555).
		stale := []any{}
		for _, n := range nodes {
			if n["programs_current"] != true {
				stale = append(stale, n["name"])
			}
		}
		// A node behind on its desired state: its last reconcile failed, so
		// a reboot would replay an older one.
		lagging := []any{}
		for _, n := range nodes {
			if n["desired_current"] == false {
				lagging = append(lagging, n["name"])
			}
		}
		if len(lagging) > 0 {
			slog.Warn("nodes_lagging", "nodes", lagging)
		}
		// A node with a Proxmox service down reports guests as unknown and may
		// have lost its firewall rules (#879).
		degraded := []any{}
		for _, n := range nodes {
			if n["services_ok"] == false {
				degraded = append(degraded, n["name"])
			}
		}
		if len(degraded) > 0 {
			slog.Warn("nodes_services_down", "nodes", degraded)
		}
		if len(nodes) == 1 {
			out := D{"inventory": nodes[0]["inventory"], "capacity": nodes[0]["capacity"], "control_plane": Build(), "programs": nodes[0]["programs"], "stale_nodes": stale, "lagging_nodes": lagging, "degraded_nodes": degraded}
			for _, k := range []string{"name", "drained", "drained_since", "guests", "agent", "error", "desired_current", "services_ok"} {
				if v, ok := nodes[0][k]; ok {
					out[k] = v
				}
			}
			return out
		}
		// A site with no machines (no_machines) has no node to report.
		if len(nodes) == 0 {
			return D{"nodes": nodes, "control_plane": Build()}
		}
		return D{"inventory": nodes[0]["inventory"], "nodes": nodes, "control_plane": Build(), "stale_nodes": stale, "lagging_nodes": lagging, "degraded_nodes": degraded}
	case "machine_migrate":
		return e.PlanMigration(a)
	case "node_drain", "node_undrain":
		return e.DrainNode(tool, a, w)
	case "site_revoke":
		return e.RevokeSite(a)
	case "install_create":
		return e.installCreate(a, w)
	case "install_get":
		return e.installGet(a)
	case "install_list":
		return e.installList(a)
	case "org_create":
		return e.orgCreate(a, w)
	case "org_list":
		return e.orgList()
	case "org_claim_create":
		return e.orgClaimCreate(a)
	case "org_report_approve":
		return e.orgReportApprove(a)
	case "incident_create", "incident_update":
		return e.incidentSave(a)
	case "incident_delete":
		return e.incidentDelete(a)
	case "plugin_list":
		return e.pluginList()
	case "plugin_create":
		return e.pluginCreate(a, w)
	case "plugin_delete":
		return e.pluginDelete(a, w)
	case "upgrade_get":
		return e.upgradeGet()
	case "upgrade_update":
		return e.upgradeUpdate(a, w)
	case "account_list", "account_create", "account_import", "account_approve", "account_revoke":
		return e.accountTool(tool, a, w)
	case "client_list", "client_create", "client_delete":
		return e.clientTool(tool, a, w)
	case "group_list", "group_create", "group_update", "group_delete":
		return e.groupTool(tool, a, w)
	case "group_machines_create":
		return e.groupMachinesCreate(a, w)
	case "group_machines_power", "group_machines_delete":
		return e.groupMachinesEnd(tool, a, w)
	case "site_access_update":
		return e.SiteAccessSet(a)
	case "machine_unfence":
		return e.UnfenceMachine(a, w)
	case "plugin_record_delete":
		return e.ForgetPluginRecord(a)
	case "platform_power":
		return e.PlatformPower(a, w)
	case "reconcile_run":
		if dry {
			counts := D{}
			for k, v := range e.S.Desired() {
				counts[k] = len(arr(v))
			}
			return D{"dry_run": true, "result": counts}
		}
		var released bool
		var hold D
		if boolean(a["restore_done"]) {
			if hold, released = e.P.releaseRestoreHold(); released {
				// The reconcile must see the sites to give them back their
				// peers; one that fails leaves them held, for a retry.
				defer func() {
					if problem := recover(); problem != nil {
						if _, failed := e.holdAgain(hold); failed != nil {
							slog.Warn("private_sites_withdraw_failed", "error", describe(failed))
						}
						panic(problem)
					}
				}()
			}
		}
		r := e.Reconcile()
		var missed []string
		var withdrawn D
		var withdrawFailure any
		if released {
			// A node that missed the release, or an exit node that could not
			// apply the sites, would serve them half (#1246): hold them all
			// again, and end the hold only after a clean pass.
			for _, n := range arr(r["unreachable_nodes"]) {
				missed = append(missed, str(n))
			}
			missed = append(missed, e.siteApplyFailures(r)...)
			if len(missed) > 0 {
				withdrawn, withdrawFailure = e.holdAgain(hold)
				released = false
			} else {
				e.P.commitRestoreRelease()
			}
		}
		e.RefreshStorage()
		out := D{"dry_run": false, "result": r, "cloud_init_collected": e.CollectCloudInit(), "disk_volumes_collected": e.CollectDiskVolumes()}
		if released {
			out["private_sites_released"] = true
		} else if e.P.privateSitesHeld.Load() {
			out["private_sites_held"] = true
			if len(missed) > 0 {
				out["release_missed_nodes"] = missed
				out["next_action"] = "Bring back or fix the nodes in release_missed_nodes, then run reconcile_run with restore_done again"
				if withdrawFailure != nil {
					out["private_sites_withdraw_error"] = describe(withdrawFailure)
				} else if left := e.siteApplyFailures(withdrawn); len(left) > 0 {
					out["private_sites_withdraw_error"] = "the exit node could not withdraw the sites: " + strings.Join(left, ", ")
				}
			}
		}
		if gone := e.SweepDeletedMachines(); len(gone) > 0 {
			out["deleted_records_removed"] = gone
		}
		// Also a side task: a plugin that does not answer keeps every record.
		// The keys keep the names they had when snapshots were the only kind
		// swept; each entry names its plugin and kind.
		var dropped []D
		if problem := attempt(func() { dropped = e.SweepMissingPluginObjects() }); problem != nil {
			out["snapshot_records_error"] = describe(problem)
		} else if len(dropped) > 0 {
			out["snapshot_records_dropped"] = dropped
		}
		// The sweep is a side task: a backup server that does not answer
		// must not fail a reconcile that already ran.
		var swept D
		if problem := attempt(func() { swept = e.SweepBackups() }); problem != nil {
			swept = D{"error": describe(problem)}
		}
		if swept != nil {
			out["backups_swept"] = swept
		}
		return out
	case "zone_create", "zone_list", "zone_delete":
		return e.ZoneAction(tool, a, w)
	case "source_create":
		return e.SourceAction(a, w)
	case "machine_import":
		return e.MachineImport(a, w)
	case "domain_update":
		return e.DomainProxy(a, w)
	case "domain_transfer":
		return e.DomainTransfer(a, w)
	case "tenant_transfer":
		return e.tenantTransfer(a, w)
	case "request_approve", "request_reject":
		r := e.S.Get("requests", str(a["request_id"]))
		if r == nil {
			fail("not_found", "Request not found")
		}
		if r["status"] != "pending" {
			fail("conflict", "Request is already decided")
		}
		t := e.S.TenantN(integer(r["tenant_n"]))
		if r["kind"] != "domain" && boolean(a["adopt"]) {
			fail("invalid", "adopt applies only to domain requests", D{"recovery": "revise_request"})
		}
		if tool == "request_reject" && str(a["reason"]) != "" {
			// Every kind saves r with its decision, so the member reads
			// why in request_list; r["reason"] stays the member's own.
			r["rejection_reason"] = a["reason"]
		}
		if r["kind"] == "domain" {
			return e.approveDomain(tool, a, w, r, t)
		}
		if r["kind"] == "public_ip" {
			// Item 8 of #2009: no new public address. A request left
			// pending can only be rejected.
			if tool == "request_approve" {
				fail("unsupported", "New public addresses are no longer offered; the ones a tenant holds keep working", D{"recovery": "revise_request"})
			}
			e.decideRequest(tool, dry, w, r, nil)
			return D{"request": without(r, "idempotency_key", "fingerprint"), "dry_run": dry}
		}
		if r["kind"] == "port" {
			return e.approvePort(tool, a, w, r, t)
		}
		if r["kind"] == siteRequestKind {
			return e.approveSiteRequest(tool, dry, w, r, t)
		}
		if r["kind"] == privateSiteRequest || r["kind"] == labZoneRequest {
			if tool == "request_approve" && r["kind"] == labZoneRequest {
				return e.approveLabZone(dry, w, r)
			}
			if tool == "request_approve" {
				return e.approvePrivateSite(dry, w, r, t)
			}
			e.decideRequest(tool, dry, w, r, nil)
			return D{"request": publicRequests([]D{r})[0], "dry_run": dry}
		}
		return e.approveQuota(tool, dry, w, r, t)
	}
	t := find(e.S.Tenants(), func(t D) bool { return t["slug"] == a["tenant"] })
	if t == nil {
		fail("not_found", "Tenant not found")
	}
	switch tool {
	case "quota_update":
		dim := str(a["dimension"])
		site := e.quotaSite(t, dim, a)
		// A null amount clears a plugin dimension's limit: the tenant follows
		// the plugin's default again (#2084). carrel's own dimensions always
		// hold a number.
		q, plugin := e.pluginDims()[dim]
		if _, core := DefaultQuota[dim]; core {
			plugin = false
		}
		clear := a["amount"] == nil
		if clear && site != "" {
			fail("invalid", "Give the site's limit as an amount", D{"field": "amount", "rule": "required", "recovery": "revise_request"})
		}
		if clear && !plugin {
			e.validateQuotaLimit(t, dim, 0, false, site)
			failSaying("invalid", "amount", "Quota dimension {dimension} has no default to go back to; give an amount", D{"dimension": dim}, D{"dimension": dim, "rule": "required", "recovery": "revise_request"})
		}
		if !clear {
			e.validateQuotaLimit(t, dim, a["amount"], false, site)
		}
		// A grant carrel approved by itself gives way to an admin's limit:
		// it ends now and does not restore anything later (PLAN 5.3).
		auto := e.autoQuotaGrant(t, dim, site)
		if auto == nil {
			e.checkExpiring(t, dim, site)
		}
		supersede := func(tx *Execution) {
			if auto != nil {
				auto["status"], auto["superseded_by"] = "superseded", w["sub"]
				tx.Put("requests", auto["id"], integer(t["n"]), auto)
			}
		}
		limits := merge(obj(t["quota"]), D{dim: a["amount"]})
		effective := a["amount"]
		if clear {
			delete(limits, dim)
			effective = q.DefaultLimit
		}
		if num(limits["public_ports"]) > 10 || num(limits["networks"]) > 99 || num(limits["machines"]) > 100 {
			fail("invalid", "Quota exceeds address plan")
		}
		if num(effective) < num(e.Usage(t, site)[dim]) {
			fail("conflict", "New limit is below existing allocations")
		}
		if site != "" {
			// The tenant's own limits stay as they are: the site's row holds the change.
			if !dry {
				e.Transaction(func(tx *Execution) {
					tx.setSiteLimit(t, site, dim, a["amount"])
					supersede(tx)
				})
			}
			after := e.Quota(t, site)
			if dry {
				// Nothing was written: show the site's numbers as they would stand.
				obj(after["limit"])[dim] = a["amount"]
				obj(after["remaining"])[dim] = num(a["amount"]) - num(obj(after["used"])[dim])
			}
			return D{"dry_run": dry, "site": site, "quota_after": after}
		}
		if !dry {
			e.Transaction(func(tx *Execution) {
				tx.S.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(limits)), t["n"])
				supersede(tx)
			})
		}
		t["quota"] = limits
		if plugin {
			return D{"dry_run": dry, "quota_after": e.Quota(t, ""), "default_limit": q.DefaultLimit}
		}
	case "tenant_suspend":
		if !dry {
			e.suspendTenant(t)
		}
	case "tenant_resume":
		// The way back from tenant_suspend and the alumni schedule (#856).
		// Machines stay stopped; the owner starts them. A grace still
		// recorded is cleared, so the schedule starts a new one if Keycloak
		// still says the tenant left.
		if t["status"] != "suspended" {
			fail("conflict", "Tenant is not suspended", D{"recovery": "revise_request"})
		}
		if !dry {
			e.S.Exec("UPDATE tenants SET status='active',grace_started_at=NULL,grace_reason=NULL WHERE n=? AND status='suspended'", t["n"])
			e.P.invalidateInventory()
			if err := attempt(func() { e.Reconcile() }); err != nil {
				slog.Warn("resume_reconcile_failed", "tenant", t["n"], "error", describe(err))
			}
			t["status"] = "active"
		}
	}
	return D{"dry_run": dry, "quota_after": e.Quota(t, "")}
}
func validateDimension(dim string) {
	if _, ok := DefaultQuota[dim]; !ok {
		fail("invalid", "Quota dimension is not available")
	}
}

// autoQuotaGrant is the approved request with an end date that carrel
// approved by itself for the dimension, or nil.
func (e *Execution) autoQuotaGrant(t D, dim, site string) D {
	return find(e.S.Objects("requests", integer(t["n"])), func(r D) bool {
		return r["status"] == "approved" && str(r["until"]) != "" && r["dimension"] == dim && str(r["site"]) == site && r["decided_by"] == autoApprover
	})
}
func (e *Execution) checkExpiring(t D, dim, site string) {
	if find(e.S.Objects("requests", integer(t["n"])), func(r D) bool {
		return r["status"] == "approved" && str(r["until"]) != "" && r["dimension"] == dim && str(r["site"]) == site
	}) != nil {
		fail("conflict", "An expiring grant controls this dimension")
	}
}
func (e *Execution) ExpireGrants() {
	for _, r := range e.S.Objects("requests") {
		if r["status"] != "approved" || str(r["until"]) == "" || parseExpiry(str(r["until"])).After(time.Now()) {
			continue
		}
		t := e.S.TenantN(integer(r["tenant_n"]))
		site := str(r["site"])
		if site == "" {
			obj(t["quota"])[str(r["dimension"])] = r["previous_limit"]
		}
		e.Transaction(func(tx *Execution) {
			if site != "" {
				// A site that had no override of its own follows the tenant limit again.
				var restore any = r["previous_limit"]
				if had, _ := r["previous_override"].(bool); !had {
					restore = nil
				}
				tx.setSiteLimit(t, site, str(r["dimension"]), restore)
			} else {
				tx.S.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(t["quota"])), t["n"])
			}
			r["status"] = "expired"
			tx.Put("requests", r["id"], integer(t["n"]), r)
		})
		e.S.Log("system", t["n"], "quota_expired", D{"request": r["id"]}, "ok")
	}
}

// graceFields shows a tenant's alumni grace: when it started (RFC 3339 or
// null), why, and the date the machines stop (start plus 30 days).
func (e *Execution) graceFields(t D) D {
	out := D{"grace_started_at": nil, "grace_reason": nil, "stop_after": nil}
	if t["grace_started_at"] == nil {
		return out
	}
	start := time.Unix(int64(integer(t["grace_started_at"])), 0).UTC()
	days := e.P.Config.AlumniGraceDays
	if days <= 0 {
		days = defaultAlumniGrace
	}
	out["grace_started_at"] = start.Format(time.RFC3339)
	out["stop_after"] = start.AddDate(0, 0, days).Format(time.RFC3339)
	if t["grace_reason"] != nil {
		out["grace_reason"] = str(t["grace_reason"])
	}
	return out
}

// servicesActive reports whether every service a node lists is active. An
// empty list is not healthy: the node should always name at least pve-cluster.
func servicesActive(services map[string]any) bool {
	if len(services) == 0 {
		return false
	}
	for _, state := range services {
		if state != "active" {
			return false
		}
	}
	return true
}

// suspendTenant stops every machine of the tenant and suspends it, as
// tenant_suspend does; the alumni schedule uses it too (#864).
func (e *Execution) suspendTenant(t D) {
	for _, m := range e.S.Objects("machines", integer(t["n"])) {
		// A database branch still copying has no VM to stop yet; its create
		// step refuses the suspended tenant (RequireActive), #1265. Once
		// copied, create may have reached the node, so it stops as any VM.
		if m["branch_copy"] == "pending" {
			continue
		}
		stop := func() { e.Call(D{"op": "action", "machine": m, "action": "stop"}) }
		// A star site's host, a private site's or a remote lab site's, may be off
		// or revoked: the suspension stands, and the site loses its tunnel
		// and entries (#1651). A copied
		// branch may still be the untagged clone, which the node refuses
		// to touch; it has onboot 0 and create refuses the tenant now.
		if e.P.siteOf(m).onStar() || m["branch_copy"] != nil {
			if err := attempt(stop); err != nil {
				slog.Warn("suspend_private_stop_failed", "tenant", t["n"], "vmid", m["vmid"], "error", describe(err))
			}
		} else {
			stop()
		}
		m = merge(m, D{"state": "stopped", "power_state": "stopped", "onboot": false, "ssh_ready": false})
		e.Put("machines", m["vmid"], integer(t["n"]), m)
		e.P.notifyReport(integer(m["vmid"]))
	}
	e.S.Exec("UPDATE tenants SET status='suspended' WHERE n=?", t["n"])
	e.P.invalidateInventory()
	// The gateway answers delegated names it knows itself (#166):
	// it must forget the suspended tenant's names now. The suspension
	// stands if it is unreachable; the maintenance pass retries.
	if err := attempt(func() { e.Reconcile() }); err != nil {
		slog.Warn("suspend_reconcile_failed", "tenant", t["n"], "error", describe(err))
	}
}

// holdAgain puts a lifted restore hold back after a reconcile_run with
// restore_done that a node missed, and reconciles once more with the hold
// set, so the nodes that took the release drop the sites' peers again
// (#1246). It returns that pass and its failure: the hold stays either way,
// and the next reconcile withdraws the peers.
func (e *Execution) holdAgain(hold D) (D, any) {
	e.P.reapplyRestoreHold(hold)
	var r D
	failure := attempt(func() { r = e.Reconcile() })
	return r, failure
}

// siteApplyFailures names the nodes whose reconcile reply says the
// private-site star could not be applied (node-agent.py "sites"). The exit
// node's reply is result.node on every site size, and also in result.nodes
// when the lab has more than 1 node.
func (e *Execution) siteApplyFailures(r D) []string {
	failed := map[string]bool{}
	for name, node := range obj(r["nodes"]) {
		if obj(obj(node)["sites"])["error"] != nil {
			failed[name] = true
		}
	}
	if obj(obj(r["node"])["sites"])["error"] != nil {
		failed[e.P.home().first().Name] = true
	}
	out := []string{}
	for name := range failed {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// approveQuota decides a quota request; the rules are checked again. An
// approval sets the limit and remembers the previous one for an end date.
func (e *Execution) approveQuota(tool string, dry bool, w, r, t D) D {
	dim := str(r["dimension"])
	site := str(r["site"])
	// Read before the transaction: it holds the store's only connection.
	previous := e.limitAt(t, dim, site)
	_, overridden := e.S.Get(SiteQuotaKind, siteQuotaID(integer(t["n"]), site))[dim]
	var auto D
	if tool == "request_approve" {
		if site != "" {
			e.quotaSite(t, dim, r)
		}
		// An admin's approval replaces a grant carrel approved by itself,
		// as quota_update does (PLAN 5.3). The new grant counts from the
		// limit before that one and, with an end date, restores it.
		if w["sub"] != autoApprover {
			auto = e.autoQuotaGrant(t, dim, site)
		}
		if auto != nil {
			previous = auto["previous_limit"]
			overridden, _ = auto["previous_override"].(bool)
			if num(r["amount"]) < num(e.Usage(t, site)[dim]) {
				fail("conflict", "New limit is below existing allocations")
			}
		}
		e.validateQuotaLimit(t, dim, r["amount"], auto == nil, site)
		if auto != nil && num(r["amount"]) <= num(previous) {
			fail("invalid", "Request a total limit greater than the current limit", D{"dimension": dim, "current_limit": previous})
		}
		validateGrantExpiry(r["until"])
		if auto == nil {
			e.checkExpiring(t, dim, site)
		} else {
			r["supersedes"] = auto["id"]
		}
	}
	if !dry {
		e.Transaction(func(tx *Execution) {
			if tool == "request_approve" {
				if auto != nil {
					auto["status"], auto["superseded_by"] = "superseded", w["sub"]
					tx.Put("requests", auto["id"], integer(t["n"]), auto)
				}
				r["previous_limit"] = previous
				if site != "" {
					r["previous_override"] = overridden
					tx.setSiteLimit(t, site, dim, r["amount"])
				} else {
					limits := obj(t["quota"])
					limits[dim] = r["amount"]
					tx.S.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(limits)), t["n"])
				}
				r["status"] = "approved"
			} else {
				r["status"] = "rejected"
			}
			r["decided_by"] = w["sub"]
			tx.Put("requests", r["id"], integer(t["n"]), r)
		})
	} else if tool == "request_approve" {
		if site == "" {
			obj(t["quota"])[dim] = r["amount"]
		}
		r["status"] = "planned_approval"
	} else {
		r["status"] = "planned_rejection"
	}
	return D{"request": without(r, "idempotency_key", "fingerprint"), "dry_run": dry, "quota_after": e.Quota(t, "")}
}
