package carrel

// Machine context and power for plugin operations (#663). A plugin gets the
// facts of the machine it acts on. An operation that declares stopped runs
// on a stopped guest: carrel asks the plugin whether it would refuse, shuts a
// running one down before the start and,
// once the run is known to have ended, starts it again and waits until it
// is ready. A run whose fate is unknown leaves the guest stopped, so it is
// never started under a plugin that may still be writing its disk; a retry
// of the operation brings it back.
//
// The power record (plug["power"]) is written before the stop and kept until
// the guest is restored. While it exists, status is never read again: a
// second read would say "stopped" and the guest would never come back.

import (
	"log/slog"
	"strings"
	"time"
)

// pluginMachineFacts are what a plugin learns of the machine it acts on.
// allocation_id tells a machine from another that later has its VMID (#572).
func pluginMachineFacts(m D) D {
	return D{"vmid": integer(m["vmid"]), "allocation_id": m["allocation_id"], "kind": m["kind"], "node": m["node"], "cpu": m["cpu"], "memory_mb": m["memory_mb"],
		"disk_gb": m["disk_gb"], "power_state": fallback(m, "power_state", m["state"]),
		"configuration": digest(string(encoded(pick(m, "cpu", "memory_mb", "disk_gb", "nics", "iso_volume"))))}
}

// stopBlocked are the machine states a stopping operation does not run in,
// as a freeze does not. A rewinding one runs in needs_owner_fix (#2056).
var stopBlocked = []string{"provisioning", "deleting", "migrating", "needs_owner_fix"}

// preparePluginStop records, under the writer and before anything changes,
// whether the guest runs, and refuses one that cannot be stopped.
func (e *Execution) preparePluginStop(op PluginOperation, m D) {
	plug := obj(e.Op["plugin"])
	if !op.Stopped || plug["power"] != nil {
		return
	}
	if m["state"] == "needs_owner_fix" && !op.Rewinds {
		// Rolling back is one way an owner repairs such a machine (#2056).
		fail("conflict", "The machine needs its owner to fix it; fix it on the console or roll it back to a snapshot, then run this", D{"recovery": "resolve_prerequisite"})
	}
	if state := str(m["state"]); contains(stopBlocked, state) && state != "needs_owner_fix" || m["resize_from"] != nil {
		failSaying("conflict", "", "The machine is {state}; run this once that has finished", D{"state": fallback(m, "state", "resizing")}, D{"recovery": "resolve_prerequisite"})
	}
	status := obj(e.Call(D{"op": "status", "machine": m}))
	state := powerState(status)
	if state == "paused" && op.Rewinds {
		fail("conflict", "Resume or shut down the VM before disk rollback; rollback cannot preserve paused memory", D{"recovery": "resolve_prerequisite"})
	}
	if state == "paused" {
		fail("conflict", "Resume or shut down the machine first: a paused guest cannot be stopped without losing its memory", D{"recovery": "resolve_prerequisite"})
	}
	if state != "running" && state != "stopped" {
		failSaying("conflict", "", "The machine's power state is {state}", D{"state": state}, D{"recovery": "retry_infrastructure"})
	}
	report := e.S.guestReport(m["vmid"])
	pw := D{"running": state == "running", "boot_id": report.BootID}
	if m["state"] == "needs_owner_fix" {
		// A rollback may or may not repair it: the run succeeds either way
		// and the machine's state says which (#2056). Kept on the run, not
		// the power record, since a retry reads the state after the stop.
		plug["owner_fix"] = true
	}
	if state == "running" && waitsForReport(m) && (report.ReportedAt == nil || !fresh(*report.ReportedAt)) {
		// A guest that does not report now, such as one whose OS was
		// replaced, is not waited for once it runs again (#2050). This is
		// read before the stop: after a long run every report is stale.
		pw["silent"], pw["state"] = true, m["state"]
	}
	if state == "stopped" && boolean(plug["power_owed"]) {
		// An earlier run stopped it and could not start it again.
		pw["running"], pw["stopping"], pw["stopped"] = true, true, true
	}
	delete(plug, "power_owed")
	plug["power"] = pw
	e.P.Operations.Save(e.Op)
}

// resetPower drops a power record the guest was brought back by, so the
// run reads its power again; a new run drops any. A guest the last run
// stopped and could not start again is still owed its start.
func (e *Execution) resetPower(newRun bool) {
	plug := obj(e.Op["plugin"])
	prev := obj(plug["power"])
	if plug["power"] == nil || !newRun && !boolean(prev["restored"]) {
		return
	}
	delete(plug, "power")
	if !boolean(prev["restored"]) && boolean(prev["running"]) && boolean(prev["stopping"]) {
		plug["power_owed"] = true
	}
}

// checkBeforeStop asks the plugin, with a dry run, whether it would refuse
// the operation, before a running guest is shut down for it (#1789). An
// operation without dry_run is not asked: it would run.
func (e *Execution) checkBeforeStop(target string) {
	plug := obj(e.Op["plugin"])
	pw := obj(plug["power"])
	if !boolean(plug["dry_run"]) || boolean(plug["start_sent"]) || !boolean(pw["running"]) || boolean(pw["stopping"]) {
		return
	}
	name, node := str(plug["plugin"]), str(plug["node"])
	request := merge(e.pluginStart(), D{"dry_run": true, "idempotency_key": str(plug["key"]) + "-check"})
	for started := time.Now(); ; {
		v, err := e.P.Backend.Call(e.Ctx, request, target)
		if e.Ctx.Err() != nil {
			panic(e.Ctx.Err())
		}
		if err == nil {
			if r := obj(v); !boolean(r["done"]) {
				failSaying("plugin_failed", "", "Plugin {plugin} did not answer a dry run at once", D{"plugin": name}, D{"recovery": "retry_infrastructure"})
			} else if r["state"] != "succeeded" {
				pluginFailure(name, r)
			}
			return
		}
		pluginRefusal(err, name, node)
		if time.Since(started) > pluginPatience {
			failSaying("backend_unavailable", "", "Plugin {plugin} on node {node} did not answer", D{"plugin": name, "node": node}, D{"recovery": "retry_infrastructure"})
		}
		if !sleep(e.Ctx, pluginPoll) {
			panic(e.Ctx.Err())
		}
	}
}

// stopForPlugin shuts the guest down gracefully, outside the writer.
func (e *Execution) stopForPlugin() {
	plug := obj(e.Op["plugin"])
	pw := obj(plug["power"])
	if plug["power"] == nil || !boolean(pw["running"]) || boolean(pw["stopped"]) {
		return
	}
	// Marked before the shutdown is sent: from here the guest may be down,
	// so a failure restores it.
	e.P.writer.Lock()
	pw["stopping"] = true
	e.P.Operations.Save(e.Op)
	e.P.writer.Unlock()
	m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"]))
	if m == nil {
		fail("not_found", "The operation's original machine no longer exists")
	}
	result := obj(e.Call(D{"op": "action", "machine": m, "action": "shutdown"}))
	if state := powerState(result); state != "stopped" {
		fail("conflict", "The machine did not shut down", D{"expected": "stopped", "observed": state, "recovery": "retry"})
	}
	e.P.writer.Lock()
	defer e.P.writer.Unlock()
	pw["stopped"] = true
	if m = e.S.Get("machines", str(m["vmid"])); m != nil {
		m["state"], m["power_state"], m["ssh_ready"] = "stopped", "stopped", false
		e.Put("machines", m["vmid"], integer(e.Op["tenant_n"]), m)
	}
	e.P.invalidateInventory()
	e.P.Operations.Save(e.Op)
}

// restorePluginPower starts a guest the operation stopped and waits until it
// is ready, outside the writer. It may run again: a restored guest is left.
func (e *Execution) restorePluginPower() {
	plug := obj(e.Op["plugin"])
	pw := obj(plug["power"])
	if plug["power"] == nil || boolean(pw["restored"]) {
		return
	}
	finish := func() {
		e.P.writer.Lock()
		pw["restored"] = true
		if m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"])); m != nil && m["plugin_fence"] == e.Op["id"] {
			delete(m, "plugin_fence")
			e.Put("machines", m["vmid"], integer(e.Op["tenant_n"]), m)
		}
		e.P.Operations.Save(e.Op)
		e.P.writer.Unlock()
	}
	if boolean(plug["rewinds"]) && !boolean(pw["firewall"]) {
		// A restore can bring back the guest's firewall file as it was;
		// carrel writes the current one before the guest runs again (#572).
		if m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"])); m != nil {
			// A node agent older than this action leaves it to the next
			// reconcile, which writes every guest's file, rather than
			// keeping the guest stopped.
			if problem := attemptLogged("plugin_firewall", func() {
				e.Call(D{"op": "action", "machine": m, "action": "firewall"})
			}); problem != nil {
				if !strings.Contains(describe(problem), "unsupported machine operation") {
					panic(problem)
				}
				e.P.kickMaintenance()
			}
		}
		e.P.writer.Lock()
		pw["firewall"] = true
		e.P.Operations.Save(e.Op)
		e.P.writer.Unlock()
	}
	if !boolean(pw["running"]) || !boolean(pw["stopping"]) {
		finish()
		return
	}
	m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"]))
	if m == nil {
		fail("not_found", "The operation's original machine no longer exists")
	}
	request := D{"op": "action", "machine": m, "action": "start"}
	if files := e.cloudInitFiles(m); files != nil {
		request["cloud_init"] = files
	}
	result := obj(e.Call(request))
	if state := powerState(result); state != "running" {
		fail("conflict", "The machine was not started again", D{"expected": "running", "observed": state, "recovery": "retry"})
	}
	e.P.writer.Lock()
	kept := false
	m = e.S.Get("machines", str(m["vmid"]))
	if m != nil {
		m["state"], m["power_state"], m["ssh_ready"], m["onboot"] = bootState(m), "running", false, true
		if boolean(pw["silent"]) {
			// Not waited for: the machine keeps the state it had, so it is
			// not left initializing with nothing to settle it.
			m["state"] = fallback(pw, "state", m["state"])
		}
		if boolean(plug["owner_fix"]) && !contains([]string{"initializing", "provisioning"}, m["state"]) {
			// Nothing settles it by a wait, such as a machine imported
			// without a guest agent: it stays as it was until SSH answers.
			m["state"], kept = "needs_owner_fix", true
		}
		if boolean(plug["rewinds"]) || m["ca_sync"] == "push" && !equal(m["ca_applied"], caPrincipals(m)) {
			e.caRestored(m, true)
		}
		e.Put("machines", m["vmid"], integer(e.Op["tenant_n"]), m)
	}
	// A report from before the stop cannot count, even with no boot id.
	pw["reported_after"] = now()
	e.P.invalidateInventory()
	e.P.Operations.Save(e.Op)
	e.P.writer.Unlock()
	if m != nil && !boolean(pw["silent"]) && !kept && contains([]string{"initializing", "provisioning", "needs_owner_fix"}, m["state"]) {
		if problem := attempt(func() { e.WaitReady(m, str(pw["boot_id"])) }); problem != nil {
			if !boolean(plug["owner_fix"]) || obj(failureResult(problem)["error"])["code"] != "guest_not_ready" {
				panic(problem)
			}
			// WaitReady left the machine needs_owner_fix again.
			e.P.writer.Lock()
			pw["guest_not_ready"] = true
			e.P.Operations.Save(e.Op)
			e.P.writer.Unlock()
		}
	}
	finish()
}

// waitsForReport is true of a machine whose start waits for a guest report:
// a managed VM without service ports. A container and a machine with ports
// are waited for by their probes.
func waitsForReport(m D) bool {
	return m["kind"] != "ct" && !unmanaged(m) && len(servicePortsOf(m)) == 0
}

// restoreAfterFailure brings the guest back when a run failed, if the run is
// known to have ended or never began; any other failure leaves it stopped.
func (e *Execution) restoreAfterFailure() {
	plug := obj(e.Op["plugin"])
	if plug["power"] == nil || e.Ctx.Err() != nil {
		return
	}
	if !boolean(plug["ended"]) && boolean(plug["start_sent"]) {
		// The run may go on: the machine is fenced until a retry of this
		// operation learns how it ended.
		e.P.writer.Lock()
		defer e.P.writer.Unlock()
		obj(plug["power"])["left_stopped"] = true
		if m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"])); m != nil {
			m["plugin_fence"] = e.Op["id"]
			e.Put("machines", m["vmid"], integer(e.Op["tenant_n"]), m)
		}
		e.P.Operations.Save(e.Op)
		return
	}
	if err := attempt(e.restorePluginPower); err != nil {
		slog.Warn("plugin_power_restore_failed", "operation", e.Op["id"], "error", describe(err))
	}
}

// pluginPowerResult is what a stopping operation reports of the guest.
func (e *Execution) pluginPowerResult(r D) {
	plug := obj(e.Op["plugin"])
	if plug["power"] == nil {
		return
	}
	m := e.S.Get("machines", str(obj(e.Op["machine_target"])["vmid"]))
	state := "stopped"
	if boolean(obj(plug["power"])["running"]) {
		state = "running"
	}
	r["power_state"], r["power_state_restored"] = state, true
	if boolean(obj(plug["power"])["silent"]) {
		// The guest did not report before the stop, so carrel started it
		// again without waiting for a report (#2050).
		r["guest_wait"] = "skipped_not_reporting"
	}
	if boolean(obj(plug["power"])["guest_not_ready"]) {
		// The machine still needs its owner to fix it after the run.
		r["guest_wait"] = "not_ready"
	}
	if m != nil {
		r["machine"] = e.PublicMachine(m, e.ports(integer(e.Op["tenant_n"])))
	}
}
