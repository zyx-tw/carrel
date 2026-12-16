package carrel

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// carrel03 stayed drained for a week and nobody saw it (#1775).
func TestADrainLeftForADayShowsAndWarnsOnce(t *testing.T) {
	p, _, _ := nodeFixture(t)
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(before)
	ctx, admin := context.Background(), person("root", true)
	assertOK(t, p.Execute(ctx, "node_drain", D{"node": "carrel03"}, admin))
	first := p.Store.SiteGet("node", "carrel03")["drained_at"]
	assertOK(t, p.Execute(ctx, "node_drain", D{"node": "carrel03"}, admin))
	if again := p.Store.SiteGet("node", "carrel03")["drained_at"]; first == nil || again != first {
		t.Fatal("a second drain moved the start", first, again)
	}
	check := func(at time.Time) partHealth {
		for range 2 {
			at = at.Add(time.Minute)
			p.CheckHealth(ctx, fakeProbe(), at, at)
		}
		return partOf(t, p, at, "nodes")
	}
	if h := check(time.Now().Add(23 * time.Hour)); h.State != healthOK {
		t.Fatalf("before a day: %+v", h)
	}
	if h := check(time.Now().Add(25 * time.Hour)); h.State != healthDegraded || !strings.Contains(h.Detail, "carrel03") {
		t.Fatalf("after a day: %+v", h)
	}
	check(time.Now().Add(26 * time.Hour))
	if n := strings.Count(log.String(), `"event":"node_left_drained"`); n != 1 {
		t.Fatalf("%d alerts: %s", n, log.String())
	}
	assertOK(t, p.Execute(ctx, "node_undrain", D{"node": "carrel03"}, admin))
	if h := check(time.Now().Add(27 * time.Hour)); h.State != healthOK {
		t.Fatalf("after undrain: %+v", h)
	}
	assertOK(t, p.Execute(ctx, "node_drain", D{"node": "carrel03"}, admin))
	check(time.Now().Add(30 * time.Hour))
	if n := strings.Count(log.String(), `"event":"node_left_drained"`); n != 2 {
		t.Fatalf("%d alerts after a second drain", n)
	}
}

// A node drained before carrel kept the time gets a day from its first check.
func TestAnOldDrainStartsItsClockAtTheFirstCheck(t *testing.T) {
	p, _, _ := nodeFixture(t)
	p.Store.SitePut("node", "carrel03", D{"drained": true})
	at := time.Now()
	p.CheckHealth(context.Background(), fakeProbe(), at, at)
	r := p.Store.SiteGet("node", "carrel03")
	if num(r["drained_at"]) != float64(at.Unix()) || !boolean(r["drained"]) || boolean(r["drain_warned"]) {
		t.Fatal(r)
	}
}

// fullFirstNode makes carrel01 too full for a larger machine.
func fullFirstNode(p *Platform, b *fakeBackend) {
	inner := b.call
	b.call = func(r D, target string) (any, error) {
		out, err := inner(r, target)
		if r["op"] == "inventory" && target == "node-01" {
			dicts(obj(out)["resources"])[0]["maxmem"] = 170 * GiB
		}
		return out, err
	}
}

func TestAResizeThatDoesNotFitNamesANodeWithRoom(t *testing.T) {
	p, b, _ := nodeFixture(t)
	fullFirstNode(p, b)
	ctx := context.Background()
	p.Execute(ctx, "whoami", D{}, person("alice", false))
	seedMachine(p, "web", 10100)
	resize := func(who D) D {
		return p.Execute(ctx, "machine_update", D{"machine": "web", "memory_mb": 4096, "dry_run": true, "tenant": "alice"}, who)
	}
	r := resize(person("alice", false))
	problem := obj(r["error"])
	move := obj(obj(problem["details"])["move"])
	// carrel02 has the most memory left.
	if problem["code"] != "capacity_exhausted" || move["node"] != "carrel02" || move["tenant"] != "alice" || !strings.Contains(str(problem["message"]), "ask an admin") {
		t.Fatal(r)
	}
	if r := resize(person("alice", true)); !strings.Contains(str(obj(r["error"])["message"]), "with machine_migrate") {
		t.Fatal(r)
	}
	p.Store.SitePut("node", "carrel02", D{"drained": true})
	if r := resize(person("alice", false)); obj(obj(obj(r["error"])["details"])["move"])["node"] != "carrel03" {
		t.Fatalf("a drained node was offered: %v", r)
	}
	p.Store.SitePut("node", "carrel03", D{"drained": true})
	if r := resize(person("alice", false)); obj(r["error"])["code"] != "capacity_exhausted" || obj(obj(r["error"])["details"])["move"] != nil {
		t.Fatalf("no node has room: %v", r)
	}
}

func TestAnAdminReadsAnotherTenantsOperationWithOrWithoutItsName(t *testing.T) {
	p, _, _ := nodeFixture(t)
	ctx := context.Background()
	p.Execute(ctx, "whoami", D{}, person("alice", false))
	p.Execute(ctx, "whoami", D{}, person("bob", false))
	p.Store.Put("operations", "op-1", 1, D{"id": "op-1", "tenant_n": 1, "tool": "machine_migrate", "state": "succeeded", "args": D{}, "created_at": now(), "updated_at": now()})
	read := func(who D, a D) D {
		return p.Execute(ctx, "operation_get", merge(D{"operation_id": "op-1", "wait_seconds": 0}, a), who)
	}
	root := person("root", true)
	assertOK(t, read(root, D{}))
	assertOK(t, read(root, D{"tenant": "alice"}))
	if r := read(root, D{"tenant": "bob"}); boolean(r["ok"]) {
		t.Fatal("the wrong tenant's name read it", r)
	}
	if r := read(person("bob", false), D{"tenant": "alice"}); obj(r["error"])["code"] != "forbidden" {
		t.Fatal("a member read another tenant's operation", r)
	}
}
