package carrel

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// group_machines_power and group_machines_delete (#1860): the reverse of
// group_machines_create, for the end of a course or a plan. Two separate
// tools: stop is a graceful shutdown that keeps every disk; delete never
// runs as a side effect of stop.
//
// Scope. With group, a call reaches only the machines group_machines_create
// made for that group (the creator mark), never a member's other machines.
// With accounts, the admin names each person's machine, so a machine without
// the mark is reached too; dry_run says which ones are the member's own.
// A machine with snapshots or backups is listed and skipped with group;
// with accounts it is reached, and the final delete stops at whatever the
// plugin holds (machine_delete refuses it).
//
// Delete is not final at once. The machine is shut down and marked for
// removal (admin_action) for grace_days, 7 by default. During that time the
// member still sees it, can start it and copy their data off, and sees who
// removes it and when it goes. The admin takes the removal back with undo.
// After grace_days the maintenance pass deletes it with machine_delete in
// the member's tenant. machine_freeze would free the node too, but it needs
// the freeze plugin and backup storage, which a site of accounts may lack.
//
// Delete asks for confirm: the group's name, or "accounts", and the number
// of machines, as dry_run gives it, so a mistyped group or a list that grew
// since the preview deletes nothing.

const (
	groupPowerTool  = "group_machines_power"
	groupDeleteTool = "group_machines_delete"
	groupGraceDays  = 7
	maxGraceDays    = 30
)

// groupJobTools are the admin jobs runGroupJob runs.
var groupJobTools = []string{groupMachinesTool, groupPowerTool, groupDeleteTool}

// adminAction is what an admin did to a member's machine, on its record:
// stopped, or removal with the time it is deleted.
func adminAction(m D) D { return obj(m["admin_action"]) }

func inRemoval(m D) bool { return adminAction(m)["action"] == "removal" }

// planEnd plans a stop or a delete: one row per person, with the machine,
// its disks and its snapshots and backups. pending holds the rows with work.
func (e *Execution) planEnd(tool string, a D) ([]D, D) {
	name := str(a["machine"])
	if name == "" {
		fail("invalid", "Name the machine: the name it has in every member's tenant", D{"recovery": "revise_request"})
	}
	group, undo := str(a["group"]), boolean(a["undo"])
	members, rows := e.groupMembersFor(a)
	pending := D{}
	verb := "shutdown"
	if tool == groupDeleteTool {
		verb = "delete"
		if undo {
			verb = "restore"
		}
	}
	for _, mem := range members {
		row := D{"username": mem.username, "machine": name}
		skip := func(code, message string) {
			row["action"], row["code"], row["message"] = "skipped", code, message
		}
		rows = append(rows, row)
		if mem.tenant == nil {
			skip("no_tenant", "The account has no tenant")
			continue
		}
		n := integer(mem.tenant["n"])
		row["tenant"] = mem.tenant["slug"]
		m := find(e.S.Objects("machines", n), func(v D) bool { return v["name"] == name })
		if m == nil {
			skip("no_machine", "The member has no machine of that name")
			continue
		}
		by := obj(m["created_by"])
		marked := madeByGroupTool(m) && (group == "" || by["group"] == group)
		row["vmid"], row["machine_state"], row["disk_gb"] = m["vmid"], m["state"], m["disk_gb"]
		if m["data_disk_gb"] != nil {
			row["data_disk_gb"] = m["data_disk_gb"]
		}
		if marked {
			row["made_by"] = by["username"]
		} else {
			row["made_by"] = "member"
		}
		if act := adminAction(m); act["action"] != nil {
			row["admin_action"] = pick(act, "action", "username", "at", "delete_after", "held")
		}
		var kept []string
		for _, o := range rowsOf[pluginObject](e.S, pluginObjectRows, n) {
			if o.VMID == integer(m["vmid"]) && !o.Gone {
				kept = append(kept, o.Kind+" "+o.Name)
			}
		}
		if len(kept) > 0 {
			slices.Sort(kept)
			row["kept"] = kept
		}
		switch {
		case !marked && group != "":
			skip("not_made_for_group", "This tool did not make this machine for the group; name the account to reach it")
		case len(kept) > 0 && group != "":
			skip("has_snapshots", "The machine has snapshots or backups; name the account to reach it")
		case verb == "restore" && !inRemoval(m):
			skip("not_in_removal", "The machine is not being removed")
		case verb == "delete" && inRemoval(m):
			row["action"] = "exists"
		case contains([]string{"provisioning", "deleting", "migrating"}, m["state"]):
			skip("busy", "The machine is "+str(m["state"]))
		default:
			row["action"] = verb
			pending[mem.username] = D{"who": mem.who(e.S), "tenant_n": n, "vmid": m["vmid"]}
		}
	}
	slices.SortFunc(rows, func(x, y D) int { return strings.Compare(str(x["username"]), str(y["username"])) })
	return rows, pending
}

// deleteConfirm is the confirmation a delete of rows takes.
func deleteConfirm(a D, rows []D) string {
	count := 0
	for _, r := range rows {
		if r["action"] == "delete" {
			count++
		}
	}
	scope := str(a["group"])
	if scope == "" {
		scope = "accounts"
	}
	return fmt.Sprintf("%s %d", scope, count)
}

func graceDays(a D) int {
	days := intAt(a, "grace_days", groupGraceDays)
	if days < 1 || days > maxGraceDays {
		failSaying("invalid", "", "grace_days is 1 to {max}", D{"max": maxGraceDays}, D{"recovery": "revise_request"})
	}
	return days
}

// groupEndCheck refuses a stop or a delete the job could not run, before it
// is queued: the delete's confirmation is checked against the plan now.
func (e *Execution) groupEndCheck(tool string, a D) {
	e.requireAccounts()
	if tool == groupPowerTool && a["action"] != "shutdown" {
		// Only a shutdown for now: the end of a course keeps the disks.
		fail("invalid", "action is shutdown", D{"recovery": "revise_request"})
	}
	groupBatch(a)
	rows, _ := e.planEnd(tool, a)
	if tool == groupDeleteTool {
		graceDays(a)
		e.checkDeleteConfirm(a, rows)
	}
}

func (e *Execution) checkDeleteConfirm(a D, rows []D) {
	if boolean(a["undo"]) {
		return
	}
	if want := deleteConfirm(a, rows); str(a["confirm"]) != want {
		failSaying("invalid", "", "confirm must be the group's name, or accounts, and the number of machines: {confirm}", D{"confirm": want}, D{"recovery": "revise_request", "confirm": want})
	}
}

// groupMachinesEnd is group_machines_power and group_machines_delete.
func (e *Execution) groupMachinesEnd(tool string, a, w D) D {
	e.requireAccounts()
	if tool == groupPowerTool && a["action"] != "shutdown" {
		fail("invalid", "action is shutdown", D{"recovery": "revise_request"})
	}
	batch := groupBatch(a)
	days := groupGraceDays
	if tool == groupDeleteTool {
		days = graceDays(a)
	}
	if e.Op == nil {
		rows, _ := e.planEnd(tool, a)
		out := D{"dry_run": true, "members": rows, "counts": groupCounts(rows), "batch": batch}
		if tool == groupDeleteTool && !boolean(a["undo"]) {
			out["confirm"] = deleteConfirm(a, rows)
			out["grace_days"] = days
			out["delete_after"] = time.Now().Add(time.Duration(days) * 24 * time.Hour).Unix()
		}
		return out
	}
	return e.runGroupJob(batch, func() ([]D, D) {
		rows, pending := e.planEnd(tool, a)
		if tool == groupDeleteTool {
			// The machines may have changed since the call was checked.
			e.checkDeleteConfirm(a, rows)
		}
		return rows, pending
	}, func(r, p D) bool { return e.submitEnd(tool, r, p, w, a, days) })
}

// submitEnd marks one machine and submits its shutdown in the member's
// tenant; a restore only clears the mark. It writes the audit entry the
// admin and the member both see.
func (e *Execution) submitEnd(tool string, r, p, w, a D, days int) bool {
	n := integer(p["tenant_n"])
	t := e.S.TenantN(n)
	m := e.S.Get("machines", str(p["vmid"]))
	if t == nil || m == nil || integer(m["tenant_n"]) != n {
		r["state"], r["code"] = "failed", "machine_gone"
		return false
	}
	logged := D{"name": m["name"], "for": r["username"], "job": e.Op["id"]}
	if g := str(a["group"]); g != "" {
		logged["group"] = g
	}
	if madeBy := str(r["made_by"]); madeBy == "member" {
		// Reached by name: the audit says it was the member's own.
		logged["made_by"] = "member"
	}
	if r["action"] == "restore" {
		delete(m, "admin_action")
		e.Put("machines", m["vmid"], n, m)
		logged["undo"] = true
		e.S.Log(str(w["sub"]), n, tool, logged, "ok")
		r["state"] = "succeeded"
		return true
	}
	act := D{"action": "stopped", "username": w["username"], "sub": w["sub"], "at": time.Now().Unix(), "job": e.Op["id"]}
	if g := str(a["group"]); g != "" {
		act["group"] = g
	}
	if tool == groupDeleteTool {
		act["action"] = "removal"
		act["delete_after"] = time.Now().Add(time.Duration(days) * 24 * time.Hour).Unix()
		logged["delete_after"] = act["delete_after"]
	}
	var child D
	problem := attempt(func() {
		child = e.P.Operations.Submit("machine_power", D{"machine": m["name"], "action": "shutdown"}, obj(p["who"]), t, D{"admin_action": act})
	})
	if problem != nil {
		f := obj(failureResult(problem)["error"])
		if boolean(f["retryable"]) {
			return false
		}
		r["state"], r["code"], r["message"] = "failed", f["code"], f["message"]
		return false
	}
	m["admin_action"] = act
	e.Put("machines", m["vmid"], n, m)
	r["state"], r["operation_id"] = "running", child["id"]
	logged["operation_id"] = child["id"]
	e.S.Log(str(w["sub"]), n, tool, logged, "queued")
	return true
}

// FinishRemovals deletes each machine whose removal grace has ended, with
// machine_delete in its member's tenant, and records a delete the machine
// refused (a snapshot or a backup the member made meanwhile holds it): the
// admin sees it as held, and the machine stays.
func (e *Execution) FinishRemovals() {
	for _, t := range e.S.Tenants() {
		n := integer(t["n"])
		for _, m := range e.S.Objects("machines", n) {
			act := adminAction(m)
			if !inRemoval(m) || act["held"] != nil || num(act["delete_after"]) > float64(time.Now().Unix()) {
				continue
			}
			if id := str(act["delete_operation_id"]); id != "" {
				op := e.S.Get("operations", id)
				if op != nil && !contains(terminal, op["state"]) {
					continue
				}
				if op != nil && op["state"] != "succeeded" {
					act["held"] = or(str(obj(op["error"])["message"]), "The delete failed")
					e.Put("machines", m["vmid"], n, m)
					continue
				}
			}
			acct := accountGet(e.S, strings.TrimPrefix(str(t["subject"]), "user:"))
			if acct == nil || t["status"] != "active" {
				act["held"] = "The member's account or tenant is not active"
				e.Put("machines", m["vmid"], n, m)
				continue
			}
			who := machineMember{username: str(acct["username"]), acct: acct, tenant: t}.who(e.S)
			var op D
			problem := attempt(func() {
				op = e.P.Operations.Submit("machine_delete", D{"machine": m["name"], "confirm": m["name"]}, who, t, D{"admin_action": act})
			})
			if problem != nil {
				// A full queue waits for the next pass.
				continue
			}
			act["delete_operation_id"] = op["id"]
			e.Put("machines", m["vmid"], n, m)
			e.S.Log(str(act["sub"]), n, groupDeleteTool, D{"name": m["name"], "for": acct["username"], "operation_id": op["id"], "final": true}, "queued")
		}
	}
}
