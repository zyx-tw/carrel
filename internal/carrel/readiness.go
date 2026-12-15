package carrel

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"
)

// Readiness observations expire independently of power state and allocations.
func fresh(at any) bool { return num(at) > now()-120 && num(at) <= now()+5 }

func presentReadiness(m D, report guestReport) {
	r := obj(m["readiness"])
	r["freshness"] = "unknown"
	if report.ReportedAt != nil {
		r["freshness"] = "stale"
		if fresh(*report.ReportedAt) {
			r["freshness"] = "fresh"
		}
	}
	if m["kind"] == "ct" {
		r["freshness"] = "not_applicable"
	}
	r["ssh_checked_at"] = m["ssh_checked_at"]
	r["ssh_status"] = "unknown"
	if fresh(m["ssh_checked_at"]) {
		r["ssh_status"] = "unavailable"
		if boolean(m["ssh_ready"]) {
			r["ssh_status"] = "verified"
		}
	} else {
		m["ssh_ready"], r["ssh_ready"] = false, false
	}
	if m["kind"] == "vm" && r["freshness"] != "fresh" {
		unknownReport(r)
	}
	if contains([]string{"stopped", "paused"}, m["state"]) {
		m["ssh_ready"], r["ssh_ready"], r["ssh_status"] = false, false, "unavailable"
	}
	readinessState(m)
}

func unknownReport(r D) {
	r["initialization_status"], r["application_status"] = "unknown", "unknown"
	delete(r, "checks")
	delete(r, "failed_step")
	delete(r, "private_interfaces")
}

func readinessState(m D) {
	if contains([]string{"stopped", "paused", "deleting", "error", "provisioning", "initializing"}, m["state"]) {
		return
	}
	// An import gate is lifted by the import alone, not by an observation.
	if contains(importNotNormalized, m["state"]) {
		return
	}
	if unmanaged(m) {
		// No guest reports: SSH is only a hint for these machines. One with
		// service ports keeps the state its port probe gave it.
		if len(servicePortsOf(m)) > 0 && m["state"] == "ready" {
			return
		}
		// A failed import verification is the only needs_owner_fix of an
		// unmanaged machine (#920): it stays until SSH answers.
		if m["state"] == "needs_owner_fix" {
			if boolean(m["ssh_ready"]) {
				m["state"] = bootState(m)
				delete(m, "reason")
			}
			return
		}
		if m["power_state"] == "running" || m["state"] == "readiness_unknown" {
			m["state"] = bootState(m)
		}
		return
	}
	r := obj(m["readiness"])
	if r["initialization_status"] == "failed" || r["application_status"] == "failed" {
		m["state"] = "needs_owner_fix"
	} else if boolean(m["ssh_ready"]) && r["initialization_status"] == "complete" && contains([]string{"healthy", "not_checked"}, r["application_status"]) && (m["network_verification"] == nil || m["network_verification"] == "verified") {
		m["state"] = "ready"
	} else if m["state"] == "ready" || m["state"] == "running" {
		m["state"] = "readiness_unknown"
	}
}

func (e *Execution) ObserveSSH(m D) { e.observeSSH(m, m) }

// observeSSH updates view's readiness from probes of stored, the machine's
// own row: a public view has no node, and without it a private machine was
// dialed from the control plane, which cannot reach it (staging run, #568).
func (e *Execution) observeSSH(m, stored D) {
	ready := m["power_state"] == "running" && e.probeGuest(stored)
	if m["power_state"] == "running" {
		e.P.guestProbes.record(stored, ready, now())
	}
	applyProbe(m, ready, now())
}

// probeGuest asks a running machine whether it answers: its SSH banner, or
// its first declared port when it has no SSH (issue #94).
func (e *Execution) probeGuest(stored D) bool {
	if len(servicePortsOf(stored)) == 0 {
		return e.sshProbe()(e.Ctx, stored)
	}
	if e.P.serviceProbe != nil {
		return e.P.serviceProbe(e.Ctx, stored)
	}
	return probeServicePort(e.Ctx, stored)
}

// applyProbe puts a probe's answer, made at at, on a public view. machine_get
// and machine_list both end here, so they say the same about one answer.
func applyProbe(m D, ready bool, at float64) {
	r := obj(m["readiness"])
	if ports := servicePortsOf(m); len(ports) > 0 {
		r["service_port"], r["service_checked_at"] = ports[0], at
		r["service_status"] = "unavailable"
		if ready {
			r["service_status"] = "verified"
			if contains([]string{"initializing", "needs_owner_fix"}, m["state"]) {
				m["state"] = "ready"
				delete(m, "reason")
			}
		} else if m["state"] == "ready" {
			m["state"] = "initializing"
		}
		return
	}
	if m["power_state"] != "running" {
		m["ssh_ready"], r["ssh_ready"] = false, false
		r["ssh_status"] = "unavailable"
		return
	}
	m["ssh_ready"], r["ssh_ready"] = ready, ready
	r["ssh_checked_at"] = at
	r["ssh_status"] = "unavailable"
	if ready {
		r["ssh_status"] = "verified"
	}
	readinessState(m)
}

// Every running machine is probed about once a minute, so machine_list knows
// what machine_get would say without probing on each call (#1733). The worst
// age of an answer is 2 passes, the wait and its jitter between them, and stays
// under the 120 seconds fresh allows.
const (
	guestProbeEvery   = 45 * time.Second
	guestProbeJitter  = 10 * time.Second
	guestProbePass    = 30 * time.Second
	guestProbeWorkers = 16
)

// guestProbes holds the last answer of each machine, by VMID. It is kept in
// memory: an answer is worth 2 minutes, and a restart asks again at once.
type guestProbes struct {
	mu   sync.Mutex
	last map[string]guestProbe
}

type guestProbe struct {
	row   string
	ready bool
	at    float64
}

// probedRow is what an answer holds for. A power change, a rebuild or a newer
// recorded check changes it, so an answer from before a reboot is dropped.
func probedRow(m D) string {
	return string(encoded([]any{machineIdentity(m), m["node"], m["ip"], m["state"], m["power_state"], m["ssh_ready"], m["ssh_checked_at"], m["network_configured_at"]}))
}

func (g *guestProbes) record(m D, ready bool, at float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.last == nil {
		g.last = map[string]guestProbe{}
	}
	g.last[str(m["vmid"])] = guestProbe{probedRow(m), ready, at}
}

// of is the fresh answer for m's row as it is now.
func (g *guestProbes) of(m D) (guestProbe, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	a, ok := g.last[str(m["vmid"])]
	return a, ok && m["power_state"] == "running" && fresh(a.at) && a.row == probedRow(m)
}

func (g *guestProbes) keep(machines []D) {
	live := map[string]bool{}
	for _, m := range machines {
		live[str(m["vmid"])] = true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for id := range g.last {
		if !live[id] {
			delete(g.last, id)
		}
	}
}

// probeGuests runs one pass over the running machines. Each site has workers
// of its own, so an owner's slow host does not hold up the lab's machines.
func (e *Execution) probeGuests() {
	machines := e.S.Objects("machines")
	e.P.guestProbes.keep(machines)
	sites := map[string][]D{}
	for _, m := range machines {
		if m["power_state"] != "running" || contains([]string{"provisioning", "deleting"}, m["state"]) {
			continue
		}
		st := e.P.siteOf(m)
		// The node dials a star site's machine. With its agent away nothing
		// can be observed, and the machine stays unknown.
		if st.onStar() && !e.P.Hub.Live(str(m["node"]), time.Now()) {
			continue
		}
		sites[st.Name] = append(sites[st.Name], m)
	}
	var wg sync.WaitGroup
	for _, ms := range sites {
		queue := make(chan D, len(ms))
		for _, m := range ms {
			queue <- m
		}
		close(queue)
		for range min(guestProbeWorkers, len(ms)) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for m := range queue {
					if e.Ctx.Err() != nil {
						return
					}
					_ = attemptLogged("guest_probe", func() {
						ready := e.probeGuest(m)
						// A probe the pass cut short says nothing.
						if e.Ctx.Err() == nil {
							e.P.guestProbes.record(m, ready, now())
						}
					})
				}
			}()
		}
	}
	wg.Wait()
}

// watchGuests runs probeGuests until the platform closes.
func (p *Platform) watchGuests() {
	for {
		ctx, cancel := context.WithTimeout(p.ctx, guestProbePass)
		_ = attemptLogged("guest_probes", func() { p.execution(ctx).probeGuests() })
		cancel()
		select {
		case <-p.ctx.Done():
			return
		case <-time.After(guestProbeEvery + rand.N(guestProbeJitter)):
		}
	}
}

// Configure offline guests without starting them or waiting for impossible reports.
func (e *Execution) NICReadiness(m, nic D) {
	if m["kind"] != "vm" || nic["ip"] == nil {
		return
	}
	state := powerState(obj(e.Call(D{"op": "status", "machine": m})))
	if !contains([]string{"running", "stopped", "paused"}, state) {
		fail("conflict", "Cannot determine guest power state after NIC configuration", D{"recovery": "retry_infrastructure"})
	}
	m["power_state"], m["state"], m["ssh_ready"] = state, state, false
	m["network_configured_at"] = now()
	m["network_verification"] = "pending_guest_start"
	if state == "paused" {
		m["network_verification"] = "pending_guest_resume"
	}
	if state == "running" && unmanaged(m) {
		m["state"] = bootState(m)
	} else if state == "running" {
		m["state"], m["network_verification"] = "initializing", "pending_guest_report"
	}
	e.Put("machines", m["vmid"], integer(m["tenant_n"]), m)
}

// The caller holds the writer. Deadlines survive process restarts, but explicit
// retries start a new verification window after the owner resolves the cause.
func (e *Execution) readinessDeadline(vmid, phase string, seconds int) float64 {
	if e.Op == nil {
		return now() + float64(seconds)
	}
	deadlines := obj(e.Op["readiness_deadlines"])
	key := vmid + ":" + phase
	if deadlines[key] == nil {
		deadlines[key] = now() + float64(seconds)
		e.Op["readiness_deadlines"] = deadlines
		e.P.Operations.Save(e.Op)
	}
	return num(deadlines[key])
}
