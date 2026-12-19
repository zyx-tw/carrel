package carrel

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
)

func (p *Platform) Execute(ctx context.Context, tool string, a, w D) (result D) {
	e := p.execution(ctx)
	defer func() {
		if r := recover(); r != nil {
			if callerLeft(ctx, tool, a, r) {
				slog.Info("caller_left", "tool", tool, "error_id", errorID(ctx), "error", describe(r))
				r = errCallerLeft
			}
			logPanic(ctx, "execute", r, "tool", tool)
			result = p.failureResultAt(r, e.failureSite(a))
			logged := a
			if id := errorID(ctx); id != "" {
				logged = merge(a, D{"error_id": id})
			}
			_ = attempt(func() { e.S.Log(str(w["sub"]), nil, tool, logged, str(obj(result["error"])["code"])) })
		}
	}()
	validateBootstrapArguments(tool, a)
	a = e.withPortalKeys(tool, a, w)
	a = e.withCAPrincipal(tool, a, w)
	if !coreTools[tool] {
		if pt := p.pluginTools()[tool]; pt != nil {
			return e.submitPlugin(pt, a, w)
		}
		e.refuseUnreported(tool, w)
	}
	if named("async_tools", tool) && !boolean(a["dry_run"]) {
		var t D
		if named("admin_tools", tool) {
			if !boolean(w["admin"]) {
				fail("forbidden", "admin membership required")
			}
			t = find(e.S.Tenants(), func(t D) bool { return t["slug"] == a["tenant"] })
			if t == nil && (tool == "tenant_suspend" || tool == "machine_migrate") {
				fail("not_found", "Tenant not found")
			}
			if tool == groupMachinesTool {
				// Refused before a job is queued: the site, the spec, the people.
				e.groupMachinesCheck(a)
			} else if tool == groupPowerTool || tool == groupDeleteTool {
				e.groupEndCheck(tool, a)
			}
			if t == nil {
				e.Register(w, "", false)
				t = e.Tenant(w, "")
			}
		} else {
			e.Register(w, str(a["tenant"]), false)
			t = e.Tenant(w, str(a["tenant"]))
		}
		if t["status"] != "active" && tool != "tenant_suspend" {
			fail("forbidden", "Tenant is suspended")
		}
		p.writer.Lock()
		var op D
		err := attempt(func() {
			op = p.Operations.Submit(tool, a, w, t)
			if tool == "tenant_suspend" {
				e.S.Exec("UPDATE tenants SET status='suspending' WHERE n=? AND status='active'", t["n"])
			}
			e.S.Log(str(w["sub"]), t["n"], tool, a, "queued")
		})
		p.writer.Unlock()
		if err != nil {
			panic(err)
		}
		if !named("admin_tools", tool) || tool == "machine_migrate" {
			op = p.Operations.Wait(ctx, t, str(op["id"]), intAt(a, "wait_seconds", 55))
		}
		r := D{"ok": true, "operation": op}
		e.addSuggestions(tool, a, integer(t["n"]), r)
		return r
	}
	if named("mutations", tool) && !boolean(a["dry_run"]) && tool != "operation_retry" {
		p.writer.Lock()
		defer p.writer.Unlock()
	}
	r, n := e.Dispatch(tool, a, w)
	logged := a
	if tool == "skill_get" {
		// The version read is kept, so tenant_list can tell versions apart.
		logged = merge(a, D{"skill_version": obj(r["skill"])["version"]})
	}
	// The upgrade timer reads its setting every hour: that read would bury
	// the audit people read (review of 2026-12-07).
	if tool != "upgrade_get" || w["sub"] != rootCaller["sub"] {
		e.S.Log(str(w["sub"]), n, tool, logged, "ok")
	}
	result = merge(D{"ok": true}, r)
	e.addSuggestions(tool, a, integer(n), result)
	return result
}
func (e *Execution) Dispatch(tool string, a, w D) (D, any) {
	if e.Op != nil && e.Op["plugin"] != nil {
		return e.dispatchPlugin(a, w), e.Op["tenant_n"]
	}
	dry := boolean(a["dry_run"])
	e.awaitFreezePlugin(tool)
	if srvCall(tool, a) {
		e.P.requireNamed("srv_names")
	} else if !named("admin_tools", tool) {
		e.P.requireFeature(tool, e.namedSite(tool, a)...)
	}
	switch tool {
	case "catalog_get":
		return D{"service": merge(D{"name": "carrel"}, Build()), "images": e.catalogImages(), "vm_environment": e.P.Config.VMEnvironment, "sizes": Contract["sizes"], "units": Units, "capabilities": e.capabilities(), "sites": e.catalogSites(e.catalogTenant(w, a)), "control_plane": e.P.controlPlane(), "machine_kinds": D{"vm": "Supports packages, runcmd, health_checks and nested virtualization; use for Docker, Mininet and databases.", "ct": "Lightweight container; packages, runcmd, health_checks and nested virtualization are unsupported. Configure applications over SSH after creation."}}, nil
	case "capacity_get":
		if str(a["site"]) != "" {
			return D{"capacity": e.Capacity(nil, true, e.siteFor(nil, a))}, nil
		}
		c := e.Capacity(nil, true, e.P.home())
		// A tenant that may use more than one site sees each one: the sum
		// would hide a site that is full (#1924).
		if sites := e.capacitySites(w, a); len(sites) > 1 {
			each := []D{}
			for _, s := range sites {
				each = append(each, merge(D{"site": s.Name}, e.Capacity(nil, true, s)))
			}
			c = merge(c, D{"sites": each})
		}
		return D{"capacity": c}, nil
	case "status_get":
		return e.statusGet(w), nil
	case "skill_list":
		return e.skillsList(), nil
	case "skill_get":
		return e.skillGet(str(a["skill"])), nil
	}
	if named("admin_tools", tool) {
		if !boolean(w["admin"]) {
			fail("forbidden", "admin membership required")
		}
		// After the admin check: a member learns nothing more here.
		e.P.requireFeature(tool, e.namedSite(tool, a)...)
		t := find(e.S.Tenants(), func(t D) bool { return t["slug"] == a["tenant"] })
		if tool == "request_approve" || tool == "request_reject" {
			r := e.S.Get("requests", str(a["request_id"]))
			if r != nil {
				t = e.S.TenantN(integer(r["tenant_n"]))
			}
		}
		var before D
		var n any
		if t != nil {
			before = e.Quota(t, "")
			n = t["n"]
		}
		r := e.Admin(tool, a, w)
		if before != nil && named("mutations", tool) {
			r = mutationResult(before, r, dry)
		} else if tool == "reconcile_run" && dry {
			r = merge(r, D{"state": "planned", "reserved": false, "resource_changes": false})
		}
		return r, n
	}
	if tool == "operation_get" && boolean(w["admin"]) && a["operation_id"] != nil {
		// Admin jobs such as machine_migrate run in the machine's tenant, which
		// the admin may name or leave out (#1775).
		if op := e.S.Get("operations", str(a["operation_id"])); op != nil && (a["tenant"] == nil || a["tenant"] == obj(e.S.TenantN(integer(op["tenant_n"])))["slug"]) {
			t := e.S.TenantN(integer(op["tenant_n"]))
			e.P.Operations.Wait(e.Ctx, t, str(a["operation_id"]), intAt(a, "wait_seconds", 55))
			return D{"operations": []D{publicOperation(e.P.Operations.Find(t, str(a["operation_id"])))}}, t["n"]
		}
	}
	if tool == "operation_cancel" && boolean(w["admin"]) && a["tenant"] == nil {
		// The same for cancelling one of them.
		if op := e.S.Get("operations", str(a["operation_id"])); op != nil && named("admin_tools", str(op["tool"])) {
			t := e.S.TenantN(integer(op["tenant_n"]))
			return e.P.Operations.Cancel(t, str(a["operation_id"]), w, dry), t["n"]
		}
	}
	if tool == "audit_list" && boolean(a["all"]) {
		// The latest entries of the whole site, for the admin's view.
		if !boolean(w["admin"]) {
			fail("forbidden", "admin membership required")
		}
		if a["tenant"] != nil {
			fail("invalid", "all lists every tenant; leave out tenant", D{"recovery": "revise_request"})
		}
		rows := e.S.Rows("SELECT * FROM audit ORDER BY id DESC LIMIT 100")
		for _, r := range rows {
			if t := e.S.TenantN(integer(r["tenant"])); r["tenant"] != nil && t != nil {
				r["tenant_slug"] = t["slug"]
			}
			// A Carrel account's actor is its id; the page shows its name.
			if acct := accountGet(e.S, str(r["actor"])); acct != nil {
				r["actor_username"] = acct["username"]
			}
		}
		return D{"entries": rows}, nil
	}
	if tool == "request_list" && boolean(a["all"]) {
		// Every tenant's requests: the caller's own tenant plays no part, so
		// an admin without one is not registered for asking.
		if !boolean(w["admin"]) {
			fail("forbidden", "admin membership required")
		}
		if a["tenant"] != nil {
			fail("invalid", "all lists every tenant; leave out tenant", D{"recovery": "revise_request"})
		}
		all := publicRequests(e.S.Objects("requests"))
		for _, r := range all {
			if t := e.S.TenantN(integer(r["tenant_n"])); t != nil {
				r["tenant_slug"] = t["slug"]
			}
		}
		return D{"requests": all}, nil
	}
	// A read-only endpoint must not write: a fresh identity is registered
	// by its first call on /mcp, not by a read.
	var onboarding []D
	if sel, _ := e.Ctx.Value(selectionKey{}).(selection); !sel.readOnly {
		onboarding = e.Register(w, str(a["tenant"]), tool == "whoami")
	}
	if tool == "whoami" {
		ts := []D{}
		for _, s := range subjects(e.S, w) {
			if t := e.S.Tenant(s[0]); t != nil {
				kind := "project"
				if strings.HasPrefix(s[0], "user:") {
					kind = "personal"
				}
				ts = append(ts, D{"slug": t["slug"], "kind": kind, "status": t["status"], "quota": e.Quota(t, "")})
			}
		}
		return D{"service": merge(D{"name": "carrel"}, Build()), "username": w["username"], "admin": w["admin"], "default_tenant": obj(e.S.Tenant(personalSubject(e.S, w)))["slug"], "onboarding": onboarding, "default_limit": e.defaultLimit(), "tenants": ts, "capabilities": e.capabilities()}, nil
	}
	t := e.Tenant(w, str(a["tenant"]))
	if (named("mutations", tool) || tool == "deployment_plan") && t["status"] != "active" {
		fail("forbidden", "Tenant is suspended")
	}
	before := e.Quota(t, "")
	r := e.Member(tool, a, w, t)
	if named("mutations", tool) {
		r = mutationResult(before, r, dry)
	}
	return r, t["n"]
}
func (e *Execution) Member(tool string, a, w, t D) D {
	dry, n := boolean(a["dry_run"]), integer(t["n"])
	switch tool {
	case "operation_get":
		if a["operation_id"] == nil {
			panic(Failure{D{"ok": false, "error": operationGetWithoutID()}})
		}
		if old := e.S.Get("operations", str(a["operation_id"])); old != nil && adminOnly(old) && !boolean(w["admin"]) {
			fail("not_found", "Operation not found in this tenant")
		}
		e.P.Operations.Wait(e.Ctx, t, str(a["operation_id"]), intAt(a, "wait_seconds", 55))
		return D{"operations": []D{publicOperation(e.P.Operations.Find(t, str(a["operation_id"])))}}
	case "operation_list":
		return e.operationList(n, textAt(a, "state", "all"), boolean(w["admin"]))
	case "operation_retry":
		// A member must not read or reset an admin's operation (#758).
		if old := e.S.Get("operations", str(a["operation_id"])); old != nil && adminOnly(old) && !boolean(w["admin"]) {
			fail("not_found", "Operation not found in this tenant")
		}
		if dry {
			return D{"operation": publicOperation(e.P.Operations.Find(t, str(a["operation_id"])))}
		}
		r := e.P.Operations.Retry(t, str(a["operation_id"]), w)
		r["operation"] = e.P.Operations.Wait(e.Ctx, t, str(a["operation_id"]), intAt(a, "wait_seconds", 55))
		return r
	case "operation_cancel":
		return e.P.Operations.Cancel(t, str(a["operation_id"]), w, dry)
	case "deployment_plan":
		return e.DeploymentPlan(t, a)
	case "deployment_apply":
		return e.DeploymentApply(t, a, w)
	case "quota_get":
		// Images and ISOs count in bytes against images_gb, outside Quota's
		// admission dimensions, so they are listed here on their own (PLAN 7.8).
		return e.quotaPlugins(e.quotaPeriods(e.quotaStorage(t, e.quotaSites(t, D{"quota": e.Quota(t, ""), "images_gb": e.imageQuota(t)}))))
	case "plugin_object_list":
		return D{"objects": e.pluginObjectList(n)}
	case "audit_list":
		return D{"entries": e.S.Rows("SELECT * FROM audit WHERE tenant=? OR (tenant IS NULL AND actor=?) ORDER BY id DESC LIMIT 100", n, w["sub"])}
	case "ssh_key_list":
		return D{"keys": rowsOf[sshKey](e.S, "keys", n)}
	case "ssh_key_create":
		validateKeys([]any{a["key"]})
		id := digest(strings.Fields(str(a["key"]))[1])[:16]
		if e.S.Get("keys", fmt.Sprintf("%d-%s", n, id)) == nil && len(rowsOf[sshKey](e.S, "keys", n)) >= maxSavedKeys {
			failSaying("quota_exceeded", "", "A tenant saves at most {max} keys", D{"max": maxSavedKeys}, D{"recovery": "revise_request"})
		}
		if !dry {
			e.Put("keys", fmt.Sprintf("%d-%s", n, id), n, D{"id": id, "key": a["key"], "by": w["username"]})
		}
		return D{"id": id, "dry_run": dry, "quota_after": e.Quota(t, "")}
	case "ssh_key_delete":
		if !dry {
			e.S.Remove("keys", fmt.Sprintf("%d-%s", n, str(a["ssh_key_id"])))
		}
		return D{"dry_run": dry, "quota_after": e.Quota(t, "")}
	case "machine_list", "machine_get":
		ms := e.S.Objects("machines", n)
		if tool == "machine_get" {
			if f := e.frozenMachine(t, a["machine"]); f != nil && find(ms, func(m D) bool { return m["vmid"] == f["vmid"] }) == nil {
				return D{"machines": []D{e.PublicFrozen(f)}}
			}
			if g := e.goneMachine(t, a["machine"]); g != nil && find(ms, func(m D) bool { return m["vmid"] == g.VMID }) == nil {
				return D{"machines": []D{publicGone(*g)}}
			}
			ms = []D{e.Machine(t, a["machine"])}
		}
		out := []D{}
		for _, m := range ms {
			pub := e.PublicMachine(m, e.ports(n))
			if tool == "machine_get" {
				status := obj(e.Call(D{"op": "status", "machine": m}))
				observePower(pub, status)
				e.observeSSH(pub, m)
			} else if a, ok := e.P.guestProbes.of(m); ok {
				applyProbe(pub, a.ready, a.at)
			}
			out = append(out, pub)
		}
		if tool == "machine_list" {
			for _, f := range frozenRows(e.S, n) {
				// Seen as a machine too while a freeze is being finished.
				if find(ms, func(m D) bool { return m["vmid"] == f["vmid"] }) == nil {
					out = append(out, e.PublicFrozen(f))
				}
			}
			for _, g := range e.goneRecords(n) {
				if find(ms, func(m D) bool { return m["vmid"] == g.VMID }) == nil {
					out = append(out, publicGone(g))
				}
			}
		}
		if want := obj(a["labels"]); tool == "machine_list" && len(want) > 0 {
			out = slices.DeleteFunc(out, func(m D) bool { return !hasLabels(m, want) })
		}
		return D{"machines": out}
	case "machine_create":
		// A resumed creation finds the allocation its operation already made.
		if m := find(e.S.Objects("machines", n), func(m D) bool { return m["name"] == a["name"] && e.Op != nil && m["operation_id"] == e.Op["id"] }); m != nil {
			// A branch still to copy is provisioned by PerformBranchCopy.
			if m["branch_copy"] == nil {
				e.Provision(m, false)
			}
			return D{"machine": e.PublicMachine(m, e.ports(n)), "quota_after": e.Quota(t, "")}
		}
		// GPUs are a placement filter only, for now (#1648).
		e.refuseGPU(t, a)
		m := e.MachineSpec(t, a, dry)
		var at site
		var others []string
		if branch := obj(m["branch_of"]); len(branch) == 0 {
			at = e.siteFor(t, a)
			refusePortsOnPrivate(at, m)
			e.refuseForeignImage(t, m, at)
		} else {
			// A branch is copied on its parent's node, in its parent's site.
			at = e.P.siteOfNode(str(branch["node"]))
			if a["site"] != nil && str(a["site"]) != at.Name {
				fail("invalid", "A branch is made in its parent's site", D{"recovery": "revise_request", "site": at.Name})
			}
			if !slices.ContainsFunc(e.usableSites(t), func(s site) bool { return s.Name == at.Name }) {
				fail("forbidden", "The parent's site no longer takes new machines from this tenant", D{"recovery": "resolve_prerequisite", "site": at.Name})
			}
			for _, r := range at.refs() {
				if r.Name != str(branch["node"]) {
					others = append(others, r.Name)
				}
			}
		}
		e.recordSite(at)
		after := e.Quota(t, at.Name, machineDelta(m))
		node, admission := e.PlaceNew(at, num(m["cpu"]), num(m["memory_mb"]), diskGB(m), []D{m}, others...)
		m = node.record(m)
		if dry {
			planned := plannedMachine(m)
			return D{"site": at.Name, "machine": planned, "quota_after": after, "admission": admission, "requirements": planned["requirements"], "units": Units, "connection": D{"available_after": "create", "public_ssh": m["public_ssh"] != false}}
		}
		var grant portGrant
		branch := len(obj(m["branch_of"])) > 0 && e.Op != nil
		if branch {
			// The disk copy runs in PerformBranchCopy, with the writer
			// released (#1260): the record and its quota are taken now.
			m["branch_copy"] = "pending"
		}
		if e.Op != nil && e.Op["created_by"] != nil {
			// Made by an admin for this member (group_machines_create, #1860).
			m["created_by"] = e.Op["created_by"]
		}
		e.Transaction(func(tx *Execution) {
			m, grant = tx.AllocateMachine(t, m)
			if e.Op != nil {
				if branch {
					e.Op["branch_parent"] = obj(m["branch_of"])["vmid"]
				}
				e.Op["reserved"] = true
				e.Op["resource_changes"] = true
				e.Op["phase"] = "provisioning"
				tx.S.Put("operations", e.Op["id"], n, e.Op)
			}
		})
		e.P.invalidateInventory()
		if branch {
			return D{"machine": e.PublicMachine(m, []portGrant{grant}), "quota_after": e.Quota(t, "")}
		}
		e.Provision(m, false)
		return D{"machine": e.PublicMachine(m, []portGrant{grant}), "quota_after": e.Quota(t, "")}
	case "machine_power", "machine_delete", "machine_update", "machine_metrics_get":
		return e.MachineAction(tool, a, w, t)
	case "machine_freeze":
		return e.FreezeMachine(a, t)
	case "machine_thaw":
		return e.ThawMachine(a, t)
	case "machine_iso_attach", "machine_iso_detach":
		return e.Media(tool, e.Machine(t, a["machine"]), a, t)
	case "machine_rename":
		return e.RenameMachine(a, t)
	case "machine_labels_update":
		return e.LabelMachine(a, t)
	case "machine_access_update":
		return e.MachineAccess(a, w, t)
	case "database_access_update":
		return e.DatabaseAccess(a, w, t)
	case "database_create", "database_list", "database_update", "database_delete", "database_rollback":
		return e.SharedDatabaseAction(tool, a, w, t)
	case "machine_access_reset":
		return e.ResetAccess(a, w, t)
	case "machine_console_create":
		return e.ConsoleURL(a, w, t)
	case "network_create", "network_list", "network_delete", "machine_nic_attach", "machine_nic_detach", "port_create", "port_list", "port_delete", "peer_create", "peer_list", "peer_delete", "vip_create", "vip_list", "vip_delete":
		return e.NetworkAction(tool, a, t)
	case "domain_create", "domain_list", "domain_delete":
		return e.DomainAction(tool, a, t)
	case "vpn_client_create", "vpn_client_list", "vpn_client_delete":
		return e.VPNAction(tool, a, t)
	case "iso_import", "image_import":
		return e.PlanImport(tool, a, t)
	case "image_list", "image_delete":
		return e.ImageAction(tool, a, t)
	case "request_list":
		return D{"requests": publicRequests(e.S.Objects("requests", n))}
	case "quota_request":
		return e.FileRequest(quotaRequestKind, a, w, t)
	case "domain_request":
		return e.FileRequest(domainRequestKind, a, w, t)
	case "port_request":
		return e.FileRequest(portRequestKind, a, w, t)
	case "site_request":
		return e.FileRequest(siteRequestFlow, a, w, t)
	case "public_ip_request":
		return e.FileRequest(publicIPRequestKind, a, w, t)
	case "public_ip_list", "public_ip_attach", "public_ip_delete":
		return e.PublicIPAction(tool, a, t)
	case "app_create", "app_list", "app_get", "app_logs_get", "app_deploy", "app_rollback", "app_delete", "app_webhook_rotate":
		return e.AppTool(tool, a, t)
	case "service_deploy", "service_list", "service_get", "service_rollback", "service_schedule_create", "service_schedule_delete", "service_delete", "service_logs_get":
		return e.ServiceTool(tool, a, t)
	case "service_update":
		return e.serviceUpdate(a, w, t)
	case "runner_create", "runner_list", "runner_delete":
		return e.RunnerTool(tool, a, t)
	case "env_list", "env_upload", "env_access_update", "env_trust", "env_delete":
		return e.EnvTool(tool, a, w, t)
	case "site_pair", "site_pair_cancel":
		return e.SitePair(tool, a, w, t)
	case "webhook_create", "webhook_list", "webhook_delete", "webhook_rotate", "webhook_test":
		return e.WebhookTool(tool, a, t)
	}
	fail("invalid", "Unknown tool")
	return nil
}

func (e *Execution) MachineAction(tool string, a, w, t D) D {
	dry, n := boolean(a["dry_run"]), integer(t["n"])
	if f := e.frozenMachine(t, a["machine"]); f != nil && tool == "machine_delete" {
		live := find(e.S.Objects("machines", n), func(m D) bool { return m["vmid"] == f["vmid"] })
		// A live row with a frozen row left over is a thaw that already restored the machine.
		if live == nil || str(f["thaw_node"]) != "" {
			return e.DeleteFrozen(f, a, t)
		}
	}
	m := e.Machine(t, a["machine"])
	request := D{"op": "action", "machine": m}
	if tool == "machine_metrics_get" {
		return D{"metrics": e.Call(D{"op": "metrics", "machine": m})}
	}
	var delta, spec, nested, disks D
	shrinking := false
	switch tool {
	case "machine_delete":
		if a["confirm"] != m["name"] {
			fail("invalid", "confirm must equal the machine name")
		}
		request["action"] = "delete"
		request["confirm"] = a["confirm"]
		e.refusePluginHeld(n, m["vmid"], "delete")
		delta = machineDelta(m)
		for k, v := range delta {
			delta[k] = -num(v)
		}
		for kind, dim := range map[string]string{"ports": "public_ports", "domains": "domains"} {
			owned := filter(e.S.Objects(kind, n), func(x D) bool { return integer(x["vmid"]) == integer(m["vmid"]) })
			delta[dim] = -len(owned)
		}
		e.pluginObjectsFreed(n, m, delta)
	case "machine_power":
		return e.PowerMachine(m, a, t)
	case "machine_update":
		refuseUnnormalizedImport(m)
		spec = merge(pick(m, "cpu", "memory_mb", "disk_gb"), pick(a, "cpu", "memory_mb", "disk_gb"))
		// nested_virt switches the CPU type between host and x86-64-v3 on
		// the existing VM; it takes effect at the next shutdown and start.
		if v, ok := a["nested_virt"]; ok && boolean(v) != boolean(m["nested_virt"]) {
			if m["kind"] != "vm" {
				fail("invalid", "Use a VM for nested virtualization")
			}
			nested = D{"nested_virt": boolean(v)}
		}
		if num(spec["disk_gb"]) < num(m["disk_gb"]) {
			fail("invalid", "Virtual disks cannot shrink")
		}
		// data_disks is the whole list: the disks there, then new ones (#1937).
		if a["data_disks"] != nil {
			if list := parseDataDisks(m, a["data_disks"], dicts(m["data_disks"])); !equal(list, dicts(m["data_disks"])) {
				disks = D{"data_disks": list}
			}
		}
		shrinking = num(spec["cpu"]) < num(m["cpu"]) || num(spec["memory_mb"]) < num(m["memory_mb"])
		if shrinking && !dry {
			status := obj(e.Call(D{"op": "status", "machine": m}))
			if fallback(status, "status", status["state"]) != "stopped" {
				fail("conflict", "Stop the machine before reducing CPU or RAM", D{"recovery": "resolve_prerequisite"})
			}
		}
		delta = D{"vcpu": num(spec["cpu"]) - num(m["cpu"]), "memory_mb": num(spec["memory_mb"]) - num(m["memory_mb"]), "disk_gb": num(spec["disk_gb"]) - num(m["disk_gb"])}
		if disks != nil {
			delta["disk_gb"] = num(delta["disk_gb"]) + dataDisksGB(disks) - dataDisksGB(m)
		}
		if num(delta["disk_gb"]) > 0 {
			e.refusePluginHeld(n, m["vmid"], "resize")
		}
		e.Quota(t, e.P.siteOf(m).Name, delta)
		for _, v := range delta {
			if num(v) > 0 {
				e.admitResize(m, merge(spec, disks), w)
				break
			}
		}
		request = merge(request, spec, nested, disks, D{"action": "resize"})
	}
	reconcileFailed := false
	if !dry {
		if tool == "machine_update" {
			m["resize_from"] = fallback(m, "resize_from", pick(m, "cpu", "memory_mb", "disk_gb"))
			for k, v := range spec {
				m[k] = max(num(m[k]), num(v))
			}
			// Counted from now on, like a larger disk: a failed call leaves
			// them reserved, and the same machine_update again finishes it.
			if disks != nil {
				m["resize_from"] = merge(obj(m["resize_from"]), D{"data_disks": fallback(obj(m["resize_from"]), "data_disks", dicts(m["data_disks"]))})
				m["data_disks"] = disks["data_disks"]
			}
			e.Put("machines", m["vmid"], n, m)
		}
		// A machine kept on a revoked private site has no node to call: carrel
		// drops its record and returns the quota, and the guest stays on the
		// owner's host (#1201).
		_, keptOnRevoked := e.P.revokedSiteOf(m)
		if !(tool == "machine_delete" && keptOnRevoked) {
			result := obj(e.Call(request))
			if disks != nil {
				requireDataDisks(disks, result)
			}
		}
		e.P.invalidateInventory()
		switch tool {
		case "machine_delete":
			m["state"] = "deleting"
			e.Put("machines", m["vmid"], n, m)
			// A backup a thaw could not remove, or one a failed freeze kept:
			// the machine is going, so is its backup.
			for _, field := range []string{"thaw_backup", "freeze_backup"} {
				if backup := obj(m[field]); len(backup) > 0 {
					if problem := attempt(func() {
						e.freezeAdmin(e.P.nodeOf(m).Name, "frozen-delete", D{"volid": backup["volid"], "note": backup["note"]})
					}); problem != nil {
						slog.Warn(field+"_not_removed", "vmid", m["vmid"], "volid", backup["volid"])
					}
				}
			}
			// The VM is gone: a reconcile that fails (a node or the gateway
			// not answering) must not leave the record behind, since the next
			// reconcile pass catches up on the rest.
			// Anything else is a bug: the record still goes (the VM is gone,
			// SweepDeletedMachines covers leftovers), then the panic is rethrown.
			problem := attempt(func() { e.Reconcile() })
			if problem != nil {
				if _, ok := problem.(Failure); ok {
					slog.Warn("delete_reconcile_failed", "vmid", m["vmid"], "error", describe(problem))
					problem = nil
					reconcileFailed = true
				} else {
					slog.Error("delete_reconcile_failed", "vmid", m["vmid"], "error", describe(problem))
				}
			}
			e.removeMachineRecord(n, m)
			if problem != nil {
				// The VM and record are gone: say so, instead of the generic
				// "allocation retained" failure.
				if e.Op != nil {
					e.Op["resource_changes"] = true
				}
				fail("internal", "The machine was deleted, but the follow-up reconcile hit an internal error; the next reconcile pass will catch up", D{"recovery": "contact_administrator"})
			}
		case "machine_update":
			previous := obj(m["resize_from"])
			m["resize"] = resizeCompletion(m, previous, merge(spec, disks), nested)
			m = merge(m, spec, nested, disks)
			delete(m, "resize_from")
			e.Put("machines", m["vmid"], n, m)
		}
	}
	q := e.Quota(t, "")
	if dry {
		q = e.Quota(t, e.P.siteOf(m).Name, delta)
	}
	r := D{"dry_run": dry, "quota_after": q}
	if !dry {
		if tool == "machine_delete" {
			r["deleted"] = D{"name": m["name"], "state": "deleted"}
			if s, ok := e.P.revokedSiteOf(m); ok {
				r["deleted"] = D{"name": m["name"], "state": "deleted", "site": s.Name, "site_state": s.State, "guest_kept": true}
				msg := "The private site is revoked, so carrel removed its record and returned the quota without calling the node. The guest stays on the owner's host, which carrel no longer manages."
				if !s.ownerPlaced() {
					msg = "The remote lab site is revoked, so carrel removed its record and returned the quota without calling the node. The guest stays on the zone's host, which carrel no longer manages."
				}
				r["warnings"] = []D{{"code": "guest_kept", "message": msg}}
			}
			if reconcileFailed {
				r["warnings"] = append(dicts(r["warnings"]), D{"code": "reconcile_failed", "message": "the machine is deleted, but the follow-up reconcile failed; the next reconcile pass will catch up"})
			}
		} else if tool == "machine_update" {
			r["machine"] = e.PublicMachine(m, e.ports(n))
			r["configuration"] = "allocated; see machine.resize for guest verification and required owner actions"
		}
	}
	if dry && shrinking {
		r["requirements"] = []string{"machine_stopped"}
		r["ready_to_apply"] = m["state"] == "stopped"
	}
	return r
}
func parseExpiry(v string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, e := time.Parse(layout, v); e == nil {
			return t
		}
	}
	fail("invalid", "Use an ISO date for until")
	return time.Time{}
}

// capabilities is the contract's list with what this site turns on:
// imports need the fetch container (PLAN 7.8).
func (e *Execution) capabilities() D {
	c := clone(obj(Contract["capabilities"]))
	c["custom_image_import"] = e.P.home().Fetch
	// Freezing needs a node that runs the freeze plugin (#190, #720).
	c["machine_freeze"] = e.P.freezeProblem(e.P.home()) == ""
	// Public addresses per machine (issue #91): how many the pool has free.
	c["public_ips"] = D{"offered": len(e.publicPool()) > 0, "free": len(e.freePublicIPs())}
	// Routed IPv6 per machine (issue #142): machine_create ipv6=true. Shown
	// only where the site has it, so other sites answer as before.
	if e.P.home().IPv6Prefix != "" {
		c["ipv6"] = true
	}
	return c
}
