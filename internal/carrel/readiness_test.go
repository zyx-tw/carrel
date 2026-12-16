package carrel

import (
	"context"
	"testing"
)

func TestCurrentObservationDoesNotReusePriorBootOrProbeLists(t *testing.T) {
	p, b := fixture(t)
	m := seedMachine(p, "db", 10100)
	m["power_state"], m["ssh_ready"], m["ssh_checked_at"] = "running", true, now()
	p.Store.Put("machines", 10100, 1, m)
	p.Store.Put("guest_reports", 10100, 1, D{"reported_at": now() - 30, "initialization_status": "complete", "application_status": "healthy"})
	probes := 0
	p.sshProbe = func(context.Context, D) bool { probes++; return true }
	b.call = func(D, string) (any, error) { return D{"status": "running", "uptime": 2}, nil }
	app, ctx, who := NewApp(p, nil), context.Background(), person("alice", false)
	app.Call(ctx, "machine_list", D{}, who)
	if probes != 0 || b.count("status") != 0 {
		t.Fatal("list performed per-machine observations")
	}
	r := app.Call(ctx, "machine_get", D{"machine": "db"}, who)
	assertOK(t, r)
	got := dicts(r["machines"])[0]
	if probes != 1 || got["state"] == "ready" || got["ssh_ready"] != true || obj(got["readiness"])["freshness"] != "previous_boot" {
		t.Fatalf("power or SSH confused with application readiness: %s", encoded(got))
	}
}

func TestLivePowerObservationPreservesApplicationWarmup(t *testing.T) {
	p, b := fixture(t)
	b.call = func(D, string) (any, error) { return D{"status": "running", "uptime": 5}, nil }
	m := seedMachine(p, "warming", 10100)
	m["state"] = "initializing"
	p.Store.Put("machines", 10100, 1, m)
	p.Store.Put("guest_reports", 10100, 1, D{"reported_at": now(), "initialization_status": "complete", "application_status": "failed"})
	p.sshProbe = func(context.Context, D) bool { return true }
	r := NewApp(p, nil).Call(context.Background(), "machine_get", D{"machine": "warming"}, person("alice", false))
	assertOK(t, r)
	got := dicts(r["machines"])[0]
	if got["state"] != "initializing" || got["power_state"] != "running" || got["ssh_ready"] != true {
		t.Fatalf("status ended the operation's warm-up window: %s", encoded(r))
	}
	p.Store.Remove("guest_reports", 10100)
	r = NewApp(p, nil).Call(context.Background(), "machine_get", D{"machine": "warming"}, person("alice", false))
	if obj(dicts(r["machines"])[0]["readiness"])["freshness"] != "unknown" {
		t.Fatal("missing report misclassified as a previous boot")
	}
}

func TestPausedNICDetachRejectsBeforePVECanWritePendingRemoval(t *testing.T) {
	p, b := fixture(t)
	m := seedMachine(p, "paused", 10100)
	m["state"], m["power_state"] = "paused", "paused"
	m["nics"] = []D{{"index": 1, "network": "p00101", "mac": "02:cb:01:00:01:01"}}
	p.Store.Put("machines", 10100, 1, m)
	b.call = func(D, string) (any, error) { return D{"status": "running", "qmpstatus": "paused"}, nil }
	runQueue(p)
	r := p.Execute(context.Background(), "machine_nic_detach", D{"machine": "paused", "nic": 1}, person("alice", false))
	op := obj(r["operation"])
	if op["state"] != "failed" || op["next_action"] != "resolve_prerequisite" || b.count("action") != 0 || !equal(m, p.Store.Get("machines", "10100")) {
		t.Fatalf("paused unplug partially mutated guest: %s", encoded(r))
	}
}

func TestRunningNICRequiresReportedInterface(t *testing.T) {
	p, b := fixture(t)
	seedMachine(p, "db", 10100)
	network := p.execution(context.Background()).NetworkSpec(p.Store.TenantN(1), D{"name": "private"}, nil)
	p.Store.Put("networks", network["id"], 1, network)
	b.call = func(r D, _ string) (any, error) { return D{"status": "running"}, nil }
	p.sshProbe = func(context.Context, D) bool { return true }
	oldNIC := p.execution(context.Background()).NICSpec(p.Store.Get("machines", "10100"), network, 1)
	p.Store.Put("guest_reports", 10100, 1, D{"reported_at": now() - 1, "initialization_status": "complete", "application_status": "not_checked", "interfaces": []D{pick(oldNIC, "ip", "mac", "mtu")}})
	runQueue(p)
	result := p.Execute(context.Background(), "machine_nic_attach", D{"machine": "db", "network": "private", "wait_seconds": 0}, person("alice", false))
	id := str(obj(result["operation"])["id"])
	awaitState(t, p, id, "waiting_for_guest")
	m := p.Store.Get("machines", "10100")
	if m["state"] != "initializing" {
		t.Fatal("NIC complete before guest interface report")
	}
	nic := dicts(m["nics"])[0]
	p.Store.Put("guest_reports", 10100, 1, D{"reported_at": now(), "initialization_status": "complete", "application_status": "not_checked", "interfaces": []D{pick(nic, "ip", "mac", "mtu")}})
	p.notifyReport(10100)
	op := awaitState(t, p, id, "succeeded")
	if obj(obj(op["result"])["machine"])["network_verification"] != "verified" {
		t.Fatal("interface completion missing")
	}
}

func TestResizePreservesAllocationAndExplainsGuestFollowup(t *testing.T) {
	p, _ := fixture(t)
	m := seedMachine(p, "db", 10100)
	runQueue(p)
	r := NewApp(p, nil).Call(context.Background(), "machine_update", D{"machine": "db", "disk_gb": 30}, person("alice", false))
	op := obj(r["operation"])
	got := obj(obj(op["result"])["machine"])
	if op["state"] != "succeeded" || num(got["disk_gb"]) != 30 || obj(got["resize"])["guest_filesystem"] != "unverified" || obj(got["resize"])["owner_action"] == nil || !equal(machineIdentity(m), machineIdentity(p.Store.Get("machines", "10100"))) {
		t.Fatalf("resize claimed unverified guest success: %s", encoded(r))
	}
}

// nested_virt on machine_update switches an existing VM's CPU type, records
// it and says when it takes effect; a CT is refused.
func TestResizeSwitchesNestedVirt(t *testing.T) {
	p, b := fixture(t)
	seedMachine(p, "lab", 10100)
	runQueue(p)
	lastResize := func() D {
		b.mu.Lock()
		defer b.mu.Unlock()
		for i := len(b.calls) - 1; i >= 0; i-- {
			if b.calls[i]["op"] == "action" && b.calls[i]["action"] == "resize" {
				return b.calls[i]
			}
		}
		return nil
	}
	r := NewApp(p, nil).Call(context.Background(), "machine_update", D{"machine": "lab", "nested_virt": true}, person("alice", false))
	op := obj(r["operation"])
	got := obj(obj(op["result"])["machine"])
	sent := lastResize()
	if op["state"] != "succeeded" || sent["nested_virt"] != true || obj(got["resize"])["cpu_type"] != "host" {
		t.Fatalf("nested_virt resize: sent %s, got %s", encoded(sent), encoded(r))
	}
	if !boolean(p.Store.Get("machines", "10100")["nested_virt"]) {
		t.Fatal("the record kept nested_virt false")
	}
	NewApp(p, nil).Call(context.Background(), "machine_update", D{"machine": "lab", "nested_virt": true, "cpu": 3}, person("alice", false))
	if sent = lastResize(); num(sent["cpu"]) != 3 {
		t.Fatalf("the second resize did not run: %s", encoded(sent))
	}
	if _, again := sent["nested_virt"]; again {
		t.Fatalf("an unchanged nested_virt was sent again: %s", encoded(sent))
	}
	ct := seedMachine(p, "box", 10101)
	ct["kind"] = "ct"
	p.Store.Put("machines", 10101, 1, ct)
	refused := NewApp(p, nil).Call(context.Background(), "machine_update", D{"machine": "box", "nested_virt": true}, person("alice", false))
	if failure(refused)["code"] != "invalid" {
		t.Fatalf("a CT took nested_virt: %s", encoded(refused))
	}
}

// readyMachine is a running VM whose SSH carrel last recorded an hour ago and
// whose guest reports are current: what every idle machine looks like (#1733).
func readyMachine(p *Platform, name string, vmid int) {
	p.Store.Put("machines", vmid, 1, merge(seedMachine(p, name, vmid), D{"power_state": "running", "ssh_ready": true, "ssh_checked_at": now() - 3600, "network_verification": "verified"}))
	p.Store.Put("guest_reports", vmid, 1, D{"reported_at": now() - 30, "initialization_status": "complete", "application_status": "not_checked"})
}

func oneMachine(p *Platform, tool string, a D) D {
	return dicts(NewApp(p, nil).Call(context.Background(), tool, a, person("alice", false))["machines"])[0]
}

// A ready machine nobody looked at for an hour is ready in the list, and the
// list and machine_get agree, whether its SSH answers or not.
func TestListAgreesWithGetWithoutAVisit(t *testing.T) {
	for _, tc := range []struct {
		up            bool
		state, status string
	}{{true, "ready", "verified"}, {false, "readiness_unknown", "unavailable"}} {
		p, b := fixture(t)
		readyMachine(p, "db", 10100)
		b.call = func(D, string) (any, error) { return D{"status": "running", "uptime": 900000}, nil }
		probes := 0
		p.sshProbe = func(context.Context, D) bool { probes++; return tc.up }
		p.execution(context.Background()).probeGuests()
		list := oneMachine(p, "machine_list", D{"detail": "full"})
		if probes != 1 {
			t.Fatalf("%d probes after a pass and a list", probes)
		}
		get := oneMachine(p, "machine_get", D{"machine": "db", "detail": "full"})
		for who, m := range map[string]D{"list": list, "get": get} {
			r := obj(m["readiness"])
			if m["state"] != tc.state || m["ssh_ready"] != tc.up || r["ssh_ready"] != tc.up || r["ssh_status"] != tc.status || !fresh(r["ssh_checked_at"]) {
				t.Errorf("up=%v %s: %s", tc.up, who, encoded(m))
			}
		}
	}
}

// An answer holds for the row it was asked about: after a power change, or
// once it is old, the list does not use it.
func TestListDropsAnOutdatedProbe(t *testing.T) {
	p, _ := fixture(t)
	readyMachine(p, "db", 10100)
	p.sshProbe = func(context.Context, D) bool { return true }
	p.execution(context.Background()).probeGuests()
	before := p.Store.Get("machines", "10100")
	// As PowerMachine and WaitReady leave a machine that rebooted badly.
	p.Store.Put("machines", 10100, 1, merge(before, D{"ssh_ready": false, "ssh_checked_at": now() - 1}))
	if m := oneMachine(p, "machine_list", D{"detail": "full"}); m["state"] == "ready" || m["ssh_ready"] != false {
		t.Fatalf("an answer from before the reboot: %s", encoded(m))
	}
	p.Store.Put("machines", 10100, 1, before)
	p.guestProbes.record(before, true, now()-121)
	if m := oneMachine(p, "machine_list", D{"detail": "full"}); m["state"] != "readiness_unknown" {
		t.Fatalf("an answer older than 120 seconds: %s", encoded(m))
	}
	p.Store.Remove("machines", "10100")
	p.execution(context.Background()).probeGuests()
	if len(p.guestProbes.last) != 0 {
		t.Fatal("kept the answer of a deleted machine")
	}
}

// Only running machines are asked, and a pass that is cut short records
// nothing: no answer is not a bad answer.
func TestProbeGuestsSkipsAndStops(t *testing.T) {
	p, _ := fixture(t)
	readyMachine(p, "up", 10100)
	readyMachine(p, "off", 10101)
	p.Store.Put("machines", 10101, 1, merge(p.Store.Get("machines", "10101"), D{"state": "stopped", "power_state": "stopped"}))
	ctx, cancel := context.WithCancel(context.Background())
	p.sshProbe = func(_ context.Context, m D) bool {
		if m["name"] != "up" {
			t.Errorf("probed %v", m["name"])
		}
		cancel()
		return false
	}
	p.execution(ctx).probeGuests()
	if len(p.guestProbes.last) != 0 {
		t.Fatal("recorded a probe the pass cut short")
	}
}

// The loop has to renew an answer before it is too old to use.
func TestGuestProbesRenewInTime(t *testing.T) {
	if worst := 2*guestProbePass + guestProbeEvery + guestProbeJitter; worst.Seconds() >= 120 {
		t.Fatalf("an answer can be %s old", worst)
	}
}
