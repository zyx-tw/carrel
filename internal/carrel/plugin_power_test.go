package carrel

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

func rewindPlugin() []PluginInfo {
	return []PluginInfo{{Name: "disks", Version: "1.0.0", Contract: 1, Supported: true, Operations: []PluginOperation{
		{Name: "rewind", Member: true, Stopped: true, Rewinds: true, Params: json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`)},
	}}}
}

// guest is a node's view of one guest's power: it records every power call
// and, after a start, reports a new boot a little later.
type guest struct {
	mu                          sync.Mutex
	power                       string
	calls                       []string
	refuseStart, ignoreShutdown int
	boots                       int
	// oldAgent: the node agent does not know the firewall action.
	oldAgent bool
	// silent: the guest never reports, as one whose OS was replaced.
	silent bool
	// failing: the guest reports that its initialization failed.
	failing bool
}

func (g *guest) seen() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string{}, g.calls...)
}

func withRewindPlugin(t *testing.T, power string) (*Platform, *fakePlugins, *guest) {
	t.Helper()
	p, b := fixture(t)
	f := withPlugin(t, p, b)
	pluginPatience = 100 * time.Millisecond
	// A loaded runner can delay the fake guest report past the fixture's 3s readiness wait.
	p.Config.GuestReadyTimeout = 30
	restoreAfterClose(t, p, func() { pluginPatience = 10 * time.Minute })
	g := &guest{power: power}
	b.call = func(r D, target string) (any, error) {
		switch r["op"] {
		case "inventory":
			return baseInventory(), nil
		case "status":
			g.mu.Lock()
			defer g.mu.Unlock()
			g.calls = append(g.calls, "status")
			if g.power == "paused" {
				return D{"status": "running", "qmpstatus": "paused"}, nil
			}
			return D{"status": g.power}, nil
		case "action":
			g.mu.Lock()
			defer g.mu.Unlock()
			action := str(r["action"])
			g.calls = append(g.calls, action)
			switch action {
			case "firewall":
				if g.oldAgent {
					return nil, fmt.Errorf("unsupported machine operation")
				}
			case "shutdown":
				if g.ignoreShutdown > 0 {
					g.ignoreShutdown--
					return D{"power_state": g.power}, nil
				}
				g.power = "stopped"
			case "start":
				if g.refuseStart > 0 {
					g.refuseStart--
					return D{"power_state": "stopped"}, nil
				}
				g.power = "running"
				g.boots++
				boot := fmt.Sprintf("boot-%d", g.boots)
				if g.silent {
					break
				}
				init := "complete"
				if g.failing {
					init = "failed"
				}
				go func() {
					time.Sleep(200 * time.Millisecond)
					p.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": boot, "reported_at": now(), "initialization_status": init, "application_status": "not_checked"})
					p.notifyReport(10100)
				}()
			}
			return D{"power_state": g.power, "changed": true}, nil
		case "plugin":
			g.mu.Lock()
			if r["call"] == "start" {
				g.calls = append(g.calls, "plugin:"+str(obj(r["machine"])["power_state"]))
			}
			g.mu.Unlock()
		}
		return f.call(r, target)
	}
	p.sshProbe = func(context.Context, D) bool { return true }
	reportPlugins(p, rewindPlugin())
	runQueue(p)
	m := seedMachine(p, "web", 10100)
	m["power_state"] = power
	if power == "stopped" {
		m["state"] = "stopped"
	}
	p.Store.Put("machines", 10100, 1, m)
	p.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": "old", "reported_at": now(), "initialization_status": "complete", "application_status": "not_checked"})
	return p, f, g
}

func pluginStarts(calls []string) int {
	n := 0
	for _, c := range calls {
		if c == "plugin:stopped" || c == "plugin:running" || c == "plugin:ready" {
			n++
		}
	}
	return n
}

// A running guest is shut down before the plugin starts, started again once
// the run ended, and is ready only on a report from the new boot.
func TestAStoppingPluginOperationStopsAndRestores(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	r := member(p, "disks_rewind", D{"machine": "web", "dry_run": true})
	if r["downtime_expected"] != true || len(g.seen()) != 0 {
		t.Fatalf("dry run: %s, calls %v", encoded(r), g.seen())
	}
	r = member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	op := obj(r["operation"])
	result := obj(op["result"])
	if op["state"] != "succeeded" || result["power_state"] != "running" || result["power_state_restored"] != true || obj(result["machine"])["state"] != "ready" {
		t.Fatalf("rewind: %s", encoded(r))
	}
	if want := []string{"status", "shutdown", "plugin:stopped", "firewall", "start"}; !equal(g.seen(), want) {
		t.Fatalf("calls %v, want %v", g.seen(), want)
	}
	if start := f.starts[0]; start["operation_spec"] == "" || obj(start["machine"])["configuration"] == nil {
		t.Fatalf("the plugin got %v", start)
	}

	// A guest that was stopped stays stopped, its firewall file written.
	p2, _, g2 := withRewindPlugin(t, "stopped")
	r = member(p2, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if obj(r["operation"])["state"] != "succeeded" || obj(obj(r["operation"])["result"])["power_state"] != "stopped" {
		t.Fatalf("stopped: %s", encoded(r))
	}
	if want := []string{"status", "plugin:stopped", "firewall"}; !equal(g2.seen(), want) {
		t.Fatalf("calls %v, want %v", g2.seen(), want)
	}

	// A paused guest is refused before anything changes.
	p3, _, g3 := withRewindPlugin(t, "paused")
	if r := member(p3, "disks_rewind", D{"machine": "web", "wait_seconds": 10}); failure(r)["code"] != "conflict" || len(g3.seen()) != 1 {
		t.Fatalf("paused: %s, calls %v", encoded(r), g3.seen())
	}
}

// A refused start never began, so the guest comes back. A run whose fate is
// unknown leaves it stopped, and a retry finishes the run and restores it.
func TestAStoppedGuestComesBackOnlyOnceTheRunEnded(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	f.mu.Lock()
	f.fail = "plugin_refused"
	f.mu.Unlock()
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if obj(r["operation"])["state"] != "failed" || g.seen()[len(g.seen())-1] != "start" {
		t.Fatalf("refused: %s, calls %v", encoded(r), g.seen())
	}
	// The retry is a new run: it stops the guest again.
	f.mu.Lock()
	f.fail = ""
	f.mu.Unlock()
	first := str(obj(r["operation"])["id"])
	p.Operations.Retry(p.Store.TenantN(1), first, person("alice", false))
	awaitState(t, p, first, "succeeded")
	if want := []string{"status", "shutdown", "plugin:stopped", "firewall", "start", "status", "shutdown", "plugin:stopped", "firewall", "start"}; !equal(g.seen(), want) {
		t.Fatalf("calls %v, want %v", g.seen(), want)
	}

	p2, f2, g2 := withRewindPlugin(t, "running")
	f2.mu.Lock()
	f2.fail = "plugin_unavailable"
	f2.mu.Unlock()
	r = member(p2, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	id := str(obj(r["operation"])["id"])
	if failure(r)["machine_left_stopped"] != true || g2.seen()[len(g2.seen())-1] == "start" {
		t.Fatalf("unknown fate: %s, calls %v", encoded(r), g2.seen())
	}
	// Fenced: nothing starts the guest while the plugin may still write.
	if r := member(p2, "machine_power", D{"machine": "web", "action": "start", "wait_seconds": 5}); failure(r)["code"] != "conflict" {
		t.Fatalf("a start on a fenced machine: %s", encoded(r))
	}
	f2.mu.Lock()
	f2.fail = ""
	f2.mu.Unlock()
	p2.Operations.Retry(p2.Store.TenantN(1), id, person("alice", false))
	op := awaitState(t, p2, id, "succeeded")
	calls := g2.seen()
	if calls[len(calls)-1] != "start" || obj(op["plugin"])["key"] != id+"-1" {
		t.Fatalf("retry: calls %v, op %s", calls, encoded(op["plugin"]))
	}
	if p2.Store.Get("machines", "10100")["plugin_fence"] != nil {
		t.Fatal("the fence outlived the run")
	}
}

// A plugin that shows no run of the key proves nothing: its worker may
// still wait for its lock. The fence stays, and the operation can be
// retried (#682).
func TestANoRecordAnswerKeepsTheFence(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	f.mu.Lock()
	f.fail = "plugin_unavailable"
	f.mu.Unlock()
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	id := str(obj(r["operation"])["id"])
	f.mu.Lock()
	f.fail = "conflict"
	f.mu.Unlock()
	p.Operations.Retry(p.Store.TenantN(1), id, person("alice", false))
	op := awaitState(t, p, id, "failed")
	if e := obj(op["error"]); e["recovery"] != "retry" || e["machine_left_stopped"] != true || p.Store.Get("machines", "10100")["plugin_fence"] != id {
		t.Fatalf("a refused retry: %s", encoded(op["error"]))
	}
	if calls := g.seen(); calls[len(calls)-1] == "start" {
		t.Fatalf("the guest was started: %v", calls)
	}
	// Retryable: once the plugin answers, the run ends and the fence goes.
	f.mu.Lock()
	f.fail = ""
	f.mu.Unlock()
	if r := p.Operations.Retry(p.Store.TenantN(1), id, person("alice", false)); r["operation"] == nil {
		t.Fatalf("not retryable: %v", r)
	}
	awaitState(t, p, id, "succeeded")
	if p.Store.Get("machines", "10100")["plugin_fence"] != nil {
		t.Fatal("the fence outlived the run")
	}

	p2, f2, g2 := withRewindPlugin(t, "running")
	f2.mu.Lock()
	f2.forget = true
	f2.mu.Unlock()
	r = member(p2, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	id = str(obj(r["operation"])["id"])
	if f := failure(r); f["code"] != "plugin_failed" || f["recovery"] != "retry" || p2.Store.Get("machines", "10100")["plugin_fence"] != id {
		t.Fatalf("a lost run: %s", encoded(r))
	}
	if calls := g2.seen(); calls[len(calls)-1] == "start" {
		t.Fatalf("a lost run started the guest: %v", calls)
	}
}

// A run that succeeded is never repeated: when the guest does not come back,
// a retry only starts it again.
func TestARetryAfterSuccessOnlyRestoresPower(t *testing.T) {
	p, _, g := withRewindPlugin(t, "running")
	g.mu.Lock()
	g.refuseStart = 1
	g.mu.Unlock()
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	id := str(obj(r["operation"])["id"])
	if failure(r)["code"] != "conflict" {
		t.Fatalf("first: %s", encoded(r))
	}
	p.Operations.Retry(p.Store.TenantN(1), id, person("alice", false))
	awaitState(t, p, id, "succeeded")
	calls := g.seen()
	if pluginStarts(calls) != 1 || calls[len(calls)-1] != "start" {
		t.Fatalf("calls %v", calls)
	}
}

// A guest that ignored the shutdown is still running: the retry stops it
// again before the plugin starts, and the result says what it is.
func TestARetryAfterAnIgnoredShutdownStopsAgain(t *testing.T) {
	p, _, g := withRewindPlugin(t, "running")
	g.mu.Lock()
	g.ignoreShutdown = 1
	g.mu.Unlock()
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	id := str(obj(r["operation"])["id"])
	if failure(r)["code"] != "conflict" || pluginStarts(g.seen()) != 0 {
		t.Fatalf("ignored shutdown: %s, calls %v", encoded(r), g.seen())
	}
	p.Operations.Retry(p.Store.TenantN(1), id, person("alice", false))
	op := awaitState(t, p, id, "succeeded")
	g.mu.Lock()
	power := g.power
	g.mu.Unlock()
	calls := g.seen()
	if power != "running" || obj(op["result"])["power_state"] != "running" || calls[len(calls)-4] != "shutdown" || calls[len(calls)-3] != "plugin:stopped" || calls[len(calls)-2] != "firewall" {
		t.Fatalf("power %s, calls %v, result %s", power, calls, encoded(op["result"]))
	}
}

// A rewind that does not stop the guest is not a tool.
func TestARewindMustStopTheGuest(t *testing.T) {
	p, b := fixture(t)
	withPlugin(t, p, b)
	bad := rewindPlugin()
	bad[0].Operations[0].Stopped = false
	reportPlugins(p, bad)
	if _, left := p.pluginRegistry(); left["disks_rewind"] != "an operation that rewinds the disk must also declare stopped" {
		t.Fatalf("left out: %v", left)
	}
}

// A node agent that does not know the firewall action still gets the guest
// back: the next reconcile writes the file (#572).
func TestAnOldNodeAgentStillStartsTheGuest(t *testing.T) {
	p, _, g := withRewindPlugin(t, "running")
	g.mu.Lock()
	g.oldAgent = true
	g.mu.Unlock()
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if obj(r["operation"])["state"] != "succeeded" || obj(obj(r["operation"])["result"])["power_state"] != "running" {
		t.Fatalf("old agent: %s, calls %v", encoded(r), g.seen())
	}
}

// A plugin that honours dry_run is asked before the shutdown: a refusal
// leaves the guest running and reaches the caller with its reason (#1789).
func TestARefusedOperationDoesNotStopTheGuest(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	asked := rewindPlugin()
	asked[0].Operations[0].DryRun = true
	reportPlugins(p, asked)
	m := p.Store.Get("machines", "10100")
	m["ca_sync"], m["ca_applied"] = "push", []any{"alice"}
	p.Store.Put("machines", 10100, 1, m)
	set := func(code, reason string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.fail, f.reason = code, reason
	}
	set("conflict", "the machine has 1 snapshots; delete them first")
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	e := failure(r)
	if e["code"] != "conflict" || e["recovery"] != "revise_request" ||
		e["message"] != "Plugin disks refused the operation in its current state: the machine has 1 snapshots; delete them first" {
		t.Fatalf("refused: %s", encoded(r))
	}
	if want := []string{"status", "plugin:running", "firewall"}; !equal(g.seen(), want) {
		t.Fatalf("calls %v, want %v", g.seen(), want)
	}
	if m := p.Store.Get("machines", "10100"); m["state"] != "ready" || m["plugin_fence"] != nil || !equal(m["ca_applied"], []any{"alice"}) {
		t.Fatalf("the machine changed: %s", encoded(m))
	}

	// A plugin that does not answer keeps the guest running too.
	set("plugin_unavailable", "")
	r = member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if e := failure(r); e["code"] != "backend_unavailable" || e["machine_left_stopped"] != nil || contains(g.seen(), "shutdown") {
		t.Fatalf("unreachable: %s, calls %v", encoded(r), g.seen())
	}

	// A retry of it runs once the plugin accepts.
	set("", "")
	id := str(obj(r["operation"])["id"])
	p.Operations.Retry(p.Store.TenantN(1), id, person("alice", false))
	awaitState(t, p, id, "succeeded")
	calls := g.seen()
	if want := []string{"plugin:running", "shutdown", "plugin:stopped", "firewall", "start", "principals"}; !equal(calls[len(calls)-len(want):], want) {
		t.Fatalf("calls %v, want the last to be %v", calls, want)
	}
}

// A plugin operation that leaves the guest running does not wait for the
// guest first: a machine that never reports, such as one whose OS was
// replaced, still gets its snapshot (#2036).
func TestAPluginRunDoesNotWaitForAGuestThatNeverReports(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	reportPlugins(p, append(rewindPlugin(), PluginInfo{Name: "disks2", Version: "1.0.0", Contract: 1, Supported: true, Operations: []PluginOperation{
		{Name: "copy", Member: true, Params: json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`)},
	}}))
	m := p.Store.Get("machines", "10100")
	m["state"], m["reason"] = "needs_owner_fix", "Timed out waiting for guest initialization and health checks"
	p.Store.Put("machines", 10100, 1, m)
	p.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": "old", "reported_at": now() - 86400})
	r := member(p, "disks2_copy", D{"machine": "web", "wait_seconds": 10})
	if op := obj(r["operation"]); op["state"] != "succeeded" || len(f.starts) != 1 {
		t.Fatalf("copy: %s, calls %v", encoded(r), g.seen())
	}
	if p.Store.Get("machines", "10100")["state"] != "needs_owner_fix" {
		t.Fatal("the machine's state changed")
	}
}

// A stopping operation on a guest that was not reporting before the stop,
// such as one whose OS was replaced, starts it again and ends without
// waiting for a report it will not get (#2050). A guest that was reporting
// is still waited for.
func TestAStoppingRunDoesNotWaitForAGuestThatWasNotReporting(t *testing.T) {
	p, f, g := withRewindPlugin(t, "running")
	g.silent = true
	// A wait would outlast the operation's 10 seconds.
	p.Config.GuestReadyTimeout = 60
	m := p.Store.Get("machines", "10100")
	m["state"] = "readiness_unknown"
	p.Store.Put("machines", 10100, 1, m)
	p.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": "old", "reported_at": now() - 86400})
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	op := obj(r["operation"])
	result := obj(op["result"])
	if op["state"] != "succeeded" || result["power_state"] != "running" || result["guest_wait"] != "skipped_not_reporting" || len(f.starts) != 1 {
		t.Fatalf("rewind: %s", encoded(r))
	}
	if want := []string{"status", "shutdown", "plugin:stopped", "firewall", "start"}; !equal(g.seen(), want) {
		t.Fatalf("calls %v, want %v", g.seen(), want)
	}
	if m := p.Store.Get("machines", "10100"); m["state"] != "readiness_unknown" || m["power_state"] != "running" {
		t.Fatalf("machine %s", encoded(m))
	}

	// A reporting guest that goes silent after the rollback is still
	// waited for, and the wait fails.
	p2, _, g2 := withRewindPlugin(t, "running")
	g2.silent = true
	p2.Config.GuestReadyTimeout = 1
	r = member(p2, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if failure(r)["code"] != "guest_not_ready" {
		t.Fatalf("reporting guest: %s", encoded(r))
	}
}

// A machine that needs its owner to fix it can be rolled back, since that is
// one way to fix it. The run succeeds whether or not the rollback repaired
// it, and the machine's state says which. Any other stopping operation is
// refused with what the owner must do (#2056).
func TestARollbackRunsOnAMachineThatNeedsItsOwnerToFixIt(t *testing.T) {
	broken := func(p *Platform) {
		m := p.Store.Get("machines", "10100")
		m["state"], m["reason"] = "needs_owner_fix", "Guest initialization or an application check failed"
		p.Store.Put("machines", 10100, 1, m)
		p.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": "old", "reported_at": now(), "initialization_status": "failed", "application_status": "not_checked"})
	}

	// A rollback to a good snapshot leaves the machine ready.
	p, _, g := withRewindPlugin(t, "running")
	broken(p)
	r := member(p, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	op := obj(r["operation"])
	result := obj(op["result"])
	if op["state"] != "succeeded" || result["guest_wait"] != nil || obj(result["machine"])["state"] != "ready" {
		t.Fatalf("repaired: %s", encoded(r))
	}
	if want := []string{"status", "shutdown", "plugin:stopped", "firewall", "start"}; !equal(g.seen(), want) {
		t.Fatalf("calls %v, want %v", g.seen(), want)
	}

	// A rollback that did not repair it still succeeds, and says so.
	p2, _, g2 := withRewindPlugin(t, "running")
	broken(p2)
	g2.failing = true
	r = member(p2, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	op = obj(r["operation"])
	result = obj(op["result"])
	if op["state"] != "succeeded" || result["guest_wait"] != "not_ready" || result["power_state"] != "running" {
		t.Fatalf("not repaired: %s", encoded(r))
	}
	if m := p2.Store.Get("machines", "10100"); m["state"] != "needs_owner_fix" || m["plugin_fence"] != nil {
		t.Fatalf("machine %s", encoded(m))
	}

	// A guest whose OS was replaced does not report: it is started again
	// without a wait and keeps its state.
	p4, _, g4 := withRewindPlugin(t, "running")
	broken(p4)
	g4.silent = true
	p4.Store.Put("guest_reports", 10100, 1, D{"vmid": 10100, "boot_id": "old", "reported_at": now() - 86400})
	r = member(p4, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	op = obj(r["operation"])
	if op["state"] != "succeeded" || obj(op["result"])["guest_wait"] != "skipped_not_reporting" || p4.Store.Get("machines", "10100")["state"] != "needs_owner_fix" {
		t.Fatalf("silent: %s", encoded(r))
	}

	// A machine without a guest agent, whose import verification failed,
	// is not waited for and stays as it was until SSH answers (#920).
	p5, _, g5 := withRewindPlugin(t, "running")
	broken(p5)
	g5.silent = true
	m := p5.Store.Get("machines", "10100")
	m["guest_management"] = 0
	p5.Store.Put("machines", 10100, 1, m)
	p5.sshProbe = func(context.Context, D) bool { return false }
	r = member(p5, "disks_rewind", D{"machine": "web", "wait_seconds": 10})
	if op := obj(r["operation"]); op["state"] != "succeeded" || p5.Store.Get("machines", "10100")["state"] != "needs_owner_fix" {
		t.Fatalf("unmanaged: %s, machine %s", encoded(r), encoded(p5.Store.Get("machines", "10100")))
	}

	// A stopping operation that does not rewind is refused before anything
	// changes, with what to do instead.
	p3, _, g3 := withRewindPlugin(t, "running")
	reportPlugins(p3, append(rewindPlugin(), PluginInfo{Name: "disks2", Version: "1.0.0", Contract: 1, Supported: true, Operations: []PluginOperation{
		{Name: "copy", Member: true, Stopped: true, Params: json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`)},
	}}))
	broken(p3)
	r = member(p3, "disks2_copy", D{"machine": "web", "wait_seconds": 10})
	if e := failure(r); e["code"] != "conflict" || e["message"] != "The machine needs its owner to fix it; fix it on the console or roll it back to a snapshot, then run this" || len(g3.seen()) != 0 {
		t.Fatalf("copy: %s, calls %v", encoded(r), g3.seen())
	}
}
