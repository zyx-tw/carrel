package carrel

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// group_machines_create (#1860): an admin applies one machine spec in the
// personal tenant of every member of a group, or of a list of accounts, so
// each person of a class or an outside organization finds a machine of
// their own. One account in the list is the single case.
//
// The machine is the member's: it counts against the member's quota, the
// member uses, changes and deletes it like any machine of theirs, and its
// record says who made it (created_by). The admin never gets in: the
// machine takes the keys the member saved in their tenant, and the admin's
// own keys only when the admin passes them as admin_ssh_keys, which the
// audit entry records.
//
// A member with no saved key gets no machine yet (no_ssh_key): a machine
// nobody can log in to helps nobody, and a key added later would need a
// restart (machine_access_reset). The member signs in, saves a key, and a
// rerun of the same call makes the machines still missing.
//
// The call is an admin job in the admin's tenant. It plans every person
// first, as dry_run shows, then submits one machine_create operation per
// person in that person's tenant, a few at a time (batch), so 80 machines
// do not start at once. Each person's operation is an ordinary member
// operation the member sees and can retry; the job's progress lists every
// person. Cancelling the job stops it submitting more; operations already
// submitted run on. A rerun skips each person whose machine of that name
// this tool made already, so it creates only what is missing.

const (
	// maxGroupMembers bounds one call, as account_import's batch.
	maxGroupMembers   = 100
	defaultGroupBatch = 5
	maxGroupBatch     = 10
	// groupMachinesTool is the creator mark a machine made by the tool carries.
	groupMachinesTool = "group_machines_create"
)

// groupMachineArgs are the machine_create arguments a spec may carry. They
// leave out packages, runcmd and health_checks: those run in the guest at
// its first boot, and a member's machine view hides runcmd, so an admin
// could run code on every member's machine that the member never sees. The
// whole spec goes into each audit entry.
var groupMachineArgs = []string{"name", "kind", "image", "size", "cpu", "memory_mb", "disk_gb", "nested_virt", "ipv6", "network_access", "swap_mb", "public_ssh", "site", "labels"}

// machineMember is one person the call is about.
type machineMember struct {
	username string
	acct     D
	tenant   D
}

// who is the member as their own creation sees them: the identity their
// machine_create operation runs as, so the machine lands in their tenant and
// a lab CA trusts their name, not the admin's.
func (m machineMember) who(s *Store) D {
	return D{"sub": m.acct["sub"], "username": m.acct["username"], "admin": false, "projects": accountProjects(s, m.acct)}
}

// groupMembersFor resolves group or accounts to the people of the call, in
// username order. A name that has no account comes back as a problem row.
func (e *Execution) groupMembersFor(a D) ([]machineMember, []D) {
	group, names := str(a["group"]), stringList(a["accounts"])
	if (group == "") == (len(names) == 0) {
		fail("invalid", "Name a group or a list of accounts, not both", D{"recovery": "revise_request"})
	}
	if group != "" {
		if group == adminGroup {
			// The admins are the people acting, not the people served.
			fail("invalid", "The admins group gets no machines from this tool; name the accounts instead", D{"recovery": "revise_request"})
		}
		row := e.S.SiteGet(groupKind, group)
		if row == nil {
			failSaying("not_found", "group", "No group has the name {group}", D{"group": group}, D{"recovery": "use_group_list"})
		}
		if boolean(row["project"]) {
			// A project group has a shared tenant: one machine there is machine_create.
			fail("invalid", "A project group shares one tenant; create its machine there with machine_create", D{"recovery": "revise_request"})
		}
		names = groupMembers(e.S, group)
		if len(names) == 0 {
			failSaying("invalid", "", "The group {group} has no members", D{"group": group}, D{"recovery": "revise_request"})
		}
	}
	if len(names) > maxGroupMembers {
		failSaying("invalid", "", "One call serves at most {max} people", D{"max": maxGroupMembers}, D{"recovery": "revise_request"})
	}
	slices.Sort(names)
	names = slices.Compact(names)
	out, problems := []machineMember{}, []D{}
	for _, name := range names {
		acct := accountByName(e.S, name)
		switch {
		case acct == nil:
			problems = append(problems, D{"username": name, "action": "refused", "code": "no_account", "message": "No account has this username"})
		case acct["state"] != accountActive && acct["state"] != accountInvited:
			problems = append(problems, D{"username": name, "action": "refused", "code": "account_not_active", "message": "The account is " + str(acct["state"])})
		default:
			out = append(out, machineMember{username: name, acct: acct, tenant: e.S.Tenant("user:" + str(acct["sub"]))})
		}
	}
	return out, problems
}

// groupMachineSpec checks the spec once for the whole call and returns it
// with the admin's keys apart.
func groupMachineSpec(a D) (D, []any) {
	spec := obj(a["spec"])
	for k := range spec {
		if !slices.Contains(groupMachineArgs, k) {
			failSaying("invalid", "", "The spec takes machine_create's {args}; not {arg}", D{"args": strings.Join(groupMachineArgs, ", "), "arg": k}, D{"recovery": "revise_request"})
		}
	}
	if str(spec["name"]) == "" {
		fail("invalid", "The spec needs a name: every member's machine has that name", D{"recovery": "revise_request"})
	}
	admin := arr(a["admin_ssh_keys"])
	if len(admin) > 0 {
		validateKeys(admin)
	}
	return pick(spec, groupMachineArgs...), admin
}

// madeByGroupTool says whether m was made by this tool, from any call.
func madeByGroupTool(m D) bool {
	return obj(m["created_by"])["tool"] == groupMachinesTool
}

// planMember says what the call does for one person: create, exists (this
// tool made the machine before, so a rerun skips it) or refused with a code.
// The dry run of machine_create in the member's tenant is the check, so the
// refusals are the ones machine_create gives: quota, capacity, image, site.
func (e *Execution) planMember(m machineMember, spec D, adminKeys []any) (row D, args D) {
	row = D{"username": m.username}
	refuse := func(code, message string) (D, D) {
		row["action"], row["code"], row["message"] = "refused", code, message
		return row, nil
	}
	if m.tenant == nil {
		return refuse("no_tenant", "The account has no tenant yet; it is made at the first sign-in")
	}
	t := m.tenant
	row["tenant"] = t["slug"]
	if t["status"] != "active" {
		return refuse("tenant_suspended", "The tenant is "+str(t["status"]))
	}
	name := spec["name"]
	n := integer(t["n"])
	if old := find(e.S.Objects("machines", n), func(v D) bool { return v["name"] == name }); old != nil {
		if madeByGroupTool(old) {
			row["action"], row["machine"] = "exists", D{"name": old["name"], "vmid": old["vmid"], "state": old["state"]}
			return row, nil
		}
		return refuse("name_taken", "The member has a machine of that name already")
	}
	if e.frozenMachine(t, name) != nil || e.goneMachine(t, name) != nil {
		return refuse("name_taken", "The member has a frozen or deleted machine that keeps that name")
	}
	keys := []any{}
	saved := rowsOf[sshKey](e.S, "keys", n)
	for _, k := range saved {
		if wholeKey(k.Key) {
			keys = append(keys, k.Key)
		}
	}
	if len(keys) == 0 {
		return refuse("no_ssh_key", "The member has saved no SSH key yet; after they sign in and save one, run the call again")
	}
	if len(keys)+len(adminKeys) > 20 {
		return refuse("too_many_keys", "The member's saved keys and admin_ssh_keys come to more than 20")
	}
	for _, k := range adminKeys {
		if !containsKey(keys, k) {
			keys = append(keys, k)
		}
	}
	args = merge(spec, D{"ssh_keys": keys})
	if e.P.Config.SSHUserCA != "" && portalUsername.MatchString(m.username) {
		args["ca_principal"] = m.username
	}
	// The dry run as a plain call, outside the job: no operation of its own.
	plain := *e
	plain.Op = nil
	var planned D
	if problem := attempt(func() { planned = plain.Member("machine_create", merge(args, D{"dry_run": true}), m.who(e.S), t) }); problem != nil {
		f := obj(failureResult(problem)["error"])
		code := str(f["code"])
		if code == "" {
			code = "refused"
		}
		return refuse(code, str(f["message"]))
	}
	row["action"] = "create"
	row["site"] = planned["site"]
	// What is left of the member's quota after this machine.
	row["quota_remaining"] = obj(planned["quota_after"])["remaining"]
	return row, args
}

// groupDelta is what one machine of the spec takes from a member's quota.
func groupDelta(e *Execution, spec D) D {
	var delta D
	_ = attempt(func() {
		installed := find(dicts(Contract["images"]), func(i D) bool {
			return i["name"] == textAt(spec, "image", "") || (spec["image"] == nil && i["kind"] == textAt(spec, "kind", "vm") && boolean(i["default"]))
		})
		size := merge(obj(obj(Contract["sizes"])[textAt(spec, "size", textAt(installed, "default_size", "tiny"))]), pick(spec, "cpu", "memory_mb", "disk_gb"))
		delta = machineDelta(merge(size, pick(spec, "public_ssh")))
	})
	return delta
}

// groupMachinesPlan plans every person: the dry run's answer and the real
// run's first step.
func (e *Execution) groupMachinesPlan(a D) ([]D, map[string]D, map[string]D) {
	spec, adminKeys := groupMachineSpec(a)
	members, rows := e.groupMembersFor(a)
	args, who := map[string]D{}, map[string]D{}
	for _, m := range members {
		row, margs := e.planMember(m, spec, adminKeys)
		rows = append(rows, row)
		if margs != nil {
			args[m.username], who[m.username] = margs, m.who(e.S)
		}
	}
	slices.SortFunc(rows, func(x, y D) int { return strings.Compare(str(x["username"]), str(y["username"])) })
	e.refuseBeyondCapacity(rows, groupDelta(e, spec), args)
	return rows, args, who
}

// refuseBeyondCapacity refuses, in username order, each machine past what
// its site's nodes have left to allocate. Each person's dry run sees the
// site as it is, without the others' machines of the same call: 10 tiny
// machines each fit, and together they may not. A site that cannot be read
// is left to the node's own admission when the machines are made.
func (e *Execution) refuseBeyondCapacity(rows []D, delta D, args map[string]D) {
	if delta == nil {
		return
	}
	left := map[string]D{}
	for _, r := range rows {
		if r["action"] != "create" {
			continue
		}
		name := str(r["site"])
		room, ok := left[name]
		if !ok {
			_ = attempt(func() {
				c := obj(e.Capacity(nil, true, e.siteFor(nil, D{"site": name}))["allocatable"])
				room = D{"vcpu": obj(c["vcpu"])["remaining"], "memory_gib": obj(c["memory_gib"])["remaining"], "disk_gib": obj(c["disk_gib"])["remaining"]}
			})
			left[name] = room
		}
		if room == nil || room["vcpu"] == nil {
			continue
		}
		need := D{"vcpu": num(delta["vcpu"]), "memory_gib": num(delta["memory_mb"]) / 1024, "disk_gib": num(delta["disk_gb"])}
		short := ""
		for _, k := range []string{"disk_gib", "memory_gib", "vcpu"} {
			if num(need[k]) > num(room[k]) {
				short = k
				break
			}
		}
		if short != "" {
			r["action"], r["code"] = "refused", "capacity_exhausted"
			r["message"] = fmt.Sprintf("The site has no room left for this machine in this call (%s)", short)
			delete(args, str(r["username"]))
			continue
		}
		for k, v := range need {
			room[k] = num(room[k]) - num(v)
		}
	}
}

func groupCounts(rows []D) D {
	out := D{"people": len(rows)}
	for _, r := range rows {
		k := str(fallback(r, "state", r["action"]))
		out[k] = integer(out[k]) + 1
	}
	return out
}

func groupBatch(a D) int {
	b := intAt(a, "batch", defaultGroupBatch)
	if b < 1 || b > maxGroupBatch {
		failSaying("invalid", "", "batch is 1 to {max} machines started at once", D{"max": maxGroupBatch}, D{"recovery": "revise_request"})
	}
	return b
}

// groupMachinesCheck refuses a call the job could not run at all.
func (e *Execution) groupMachinesCheck(a D) {
	e.requireAccounts()
	groupBatch(a)
	groupMachineSpec(a)
	e.groupMembersFor(a)
}

// groupMachinesCreate is the tool: a dry run answers the plan; the job
// plans once, then submits and follows each person's operation.
func (e *Execution) groupMachinesCreate(a, w D) D {
	e.requireAccounts()
	batch := groupBatch(a)
	if e.Op == nil {
		rows, _, _ := e.groupMachinesPlan(a)
		creates := 0
		for _, r := range rows {
			if r["action"] == "create" {
				creates++
			}
		}
		out := D{"dry_run": true, "members": rows, "counts": groupCounts(rows), "batch": batch, "admin_ssh_keys": len(arr(a["admin_ssh_keys"]))}
		if d := groupDelta(e, obj(a["spec"])); d != nil {
			total := D{}
			for k, v := range d {
				total[k] = num(v) * float64(creates)
			}
			out["per_machine"], out["total"] = d, total
			out["capacity"] = e.Capacity(nil, true, e.siteFor(nil, pick(obj(a["spec"]), "site")))
		}
		return out
	}
	return e.groupMachinesRun(a, w, batch)
}

// groupMachinesRun is one pass of the create job.
func (e *Execution) groupMachinesRun(a, w D, batch int) D {
	return e.runGroupJob(batch, func() ([]D, D) {
		rows, args, who := e.groupMachinesPlan(a)
		pending := D{}
		for _, r := range rows {
			if r["action"] == "create" {
				pending[str(r["username"])] = D{"args": args[str(r["username"])], "who": who[str(r["username"])]}
			}
		}
		return rows, pending
	}, func(r, p D) bool { return e.submitMemberMachine(r, obj(p["args"]), obj(p["who"]), w, a) })
}

// runGroupJob is one pass of a group job (create, stop or delete). The first
// pass plans every person; each row with work becomes waiting. Every pass
// reads the state of the operations it submitted and submits the next rows,
// at most batch of them running at once. It returns when every row is
// settled, and otherwise asks to be run again shortly.
func (e *Execution) runGroupJob(batch int, plan func() ([]D, D), submit func(r, p D) bool) D {
	op := e.Op
	rows := dicts(obj(op["progress"])["members"])
	if op["progress"] == nil {
		var pending D
		rows, pending = plan()
		for _, r := range rows {
			if pending[str(r["username"])] != nil {
				r["state"] = "waiting"
			}
		}
		// The member arguments stay out of the public progress.
		op["group_pending"] = pending
	}
	pending := obj(op["group_pending"])
	running := 0
	for _, r := range rows {
		if id := str(r["operation_id"]); id != "" && r["state"] == "running" {
			child := e.S.Get("operations", id)
			switch {
			case child == nil:
				r["state"], r["code"] = "failed", "operation_gone"
			case child["state"] == "succeeded":
				r["state"] = "succeeded"
				if m := obj(obj(child["result"])["machine"]); child["tool"] == "machine_create" && m["name"] != nil {
					r["machine"] = pick(m, "name", "vmid", "state", "ip")
				}
			case contains(terminal, child["state"]):
				r["state"] = "failed"
				r["code"], r["message"] = obj(child["error"])["code"], obj(child["error"])["message"]
			default:
				running++
			}
		}
	}
	for _, r := range rows {
		if running >= batch {
			break
		}
		if r["state"] != "waiting" {
			continue
		}
		if submit(r, obj(pending[str(r["username"])])) {
			if r["state"] == "running" {
				running++
			}
		} else if r["state"] == "waiting" {
			// The queue is full: try again on the next pass.
			break
		}
	}
	op["progress"] = D{"members": rows, "counts": groupCounts(rows), "batch": batch}
	if running > 0 || slices.ContainsFunc(rows, func(r D) bool { return r["state"] == "waiting" }) {
		panic(Waiting{"waiting_for_member_machines", now() + 2})
	}
	return D{"members": rows, "counts": groupCounts(rows), "resource_changes": slices.ContainsFunc(rows, func(r D) bool { return r["state"] == "succeeded" })}
}

// submitMemberMachine submits one person's machine_create in their tenant,
// as them, with the admin as its creator, and writes the audit entry the
// admin and the member both see. It returns whether the operation is in.
func (e *Execution) submitMemberMachine(r, args, who, w, a D) bool {
	t := e.S.Tenant("user:" + str(who["sub"]))
	if t == nil || t["status"] != "active" {
		r["state"], r["code"] = "failed", "tenant_unavailable"
		return false
	}
	// A machine of that name made since the plan is the member's own.
	if old := find(e.S.Objects("machines", integer(t["n"])), func(v D) bool { return v["name"] == args["name"] }); old != nil {
		if madeByGroupTool(old) {
			r["state"] = "exists"
		} else {
			r["state"], r["code"] = "failed", "name_taken"
		}
		return false
	}
	by := D{"tool": groupMachinesTool, "username": w["username"], "sub": w["sub"], "at": time.Now().Unix(), "operation_id": e.Op["id"]}
	if g := str(a["group"]); g != "" {
		by["group"] = g
	}
	var child D
	problem := attempt(func() {
		child = e.P.Operations.Submit("machine_create", args, who, t, D{"created_by": by})
	})
	if problem != nil {
		f := obj(failureResult(problem)["error"])
		if boolean(f["retryable"]) {
			return false
		}
		r["state"], r["code"], r["message"] = "failed", f["code"], f["message"]
		return false
	}
	r["state"], r["operation_id"] = "running", child["id"]
	// The spec as the member's machine got it, without the keys: the audit
	// entry says everything the admin chose.
	logged := D{"name": args["name"], "for": r["username"], "operation_id": child["id"], "job": e.Op["id"], "spec": pick(args, groupMachineArgs...)}
	if g := str(a["group"]); g != "" {
		logged["group"] = g
	}
	if n := len(arr(a["admin_ssh_keys"])); n > 0 {
		// The admin's own keys on a member's machine are on the record.
		logged["admin_ssh_keys"] = n
	}
	e.S.Log(str(w["sub"]), t["n"], groupMachinesTool, logged, "queued")
	return true
}

// cancelGroupJob ends a group job between passes: it submits nothing more,
// and each person's operation still queued and untouched is cancelled too.
// Operations already started run on.
func (o *Operations) cancelGroupJob(op, w D, dry bool) D {
	if contains(terminal, op["state"]) {
		fail("conflict", "The job has finished", D{"state": op["state"]})
	}
	if dry {
		return D{"operation": publicOperation(op)}
	}
	rows := dicts(obj(op["progress"])["members"])
	for _, r := range rows {
		switch r["state"] {
		case "waiting":
			r["state"] = "cancelled"
		case "running":
			child := o.p.Store.Get("operations", str(r["operation_id"]))
			if child != nil && child["state"] == "queued" && integer(child["attempts"]) == 0 {
				child = merge(child, D{"state": "failed", "phase": "cancelled", "cancelled_by": w["sub"], "error": D{"code": "cancelled", "message": "The group job was cancelled before this machine started", "recovery": "retry"}})
				o.Save(child)
				r["state"] = "cancelled"
			}
		}
	}
	if len(rows) > 0 {
		op["progress"] = merge(obj(op["progress"]), D{"members": rows, "counts": groupCounts(rows)})
	}
	op = merge(op, D{"state": "failed", "phase": "cancelled", "cancelled_by": w["sub"],
		"error": D{"code": "cancelled", "message": "Cancelled: no more machines are submitted; the ones started run on", "recovery": "retry"}})
	for _, k := range []string{"ready_at", "waiting_for", "group_pending"} {
		delete(op, k)
	}
	o.Save(op)
	return D{"operation": publicOperation(op)}
}
