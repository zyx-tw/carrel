package carrel

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// #1979: the public status, and the report a box sends the main site, sum
// every lab site, not the home site alone; a node that does not answer
// leaves the sums out of the report rather than sending smaller ones.
func TestThePublicStatusSumsEveryLabSite(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	// Every node answers one inventory, so each site has the same room.
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			b.mu.Lock()
			defer b.mu.Unlock()
			inv := clone(b.inventory)
			delete(inv, "node")
			return inv, nil
		}
		return D{"status": "running"}, nil
	}
	e := p.execution(context.Background())
	home := obj(e.Capacity(nil, true, p.home())["allocatable"])
	away := obj(e.Capacity(nil, true, zone)["allocatable"])
	status := e.PublicStatus()
	got := obj(status["allocated"])
	report := obj(e.orgReport()["capacity"])
	for _, k := range []string{"vcpu", "memory_gib", "disk_gib"} {
		for _, f := range []string{"limit", "committed"} {
			want := num(obj(home[k])[f]) + num(obj(away[k])[f])
			if num(obj(home[k])[f]) <= 0 && f == "limit" {
				t.Fatal("the home site has no room", k, encoded(home))
			}
			if num(obj(got[k])[f]) != want {
				t.Fatalf("%s %s = %v, want %v (home %v + zone %v)", k, f, obj(got[k])[f], want, obj(home[k])[f], obj(away[k])[f])
			}
			if num(obj(report[k])[f]) != want {
				t.Fatalf("report %s %s = %v, want %v", k, f, obj(report[k])[f], want)
			}
		}
	}
	if status["unavailable_nodes"] != nil {
		t.Fatal("every node answered", status["unavailable_nodes"])
	}
}

// #1979: a lab site that does not answer leaves the home's numbers on the
// status page and keeps the sums out of the report.
func TestALabSiteThatIsDownKeepsTheHomeStatus(t *testing.T) {
	p, b, zone, _, _ := labZoneFixture(t, siteActive)
	down := pairedNodeName(zone.ID, "pve1")
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			if strings.Contains(target, down) || r["node"] == down {
				return nil, errors.New("node down")
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			inv := clone(b.inventory)
			delete(inv, "node")
			return inv, nil
		}
		return D{"status": "running"}, nil
	}
	e := p.execution(context.Background())
	home := obj(e.Capacity(nil, true, p.home())["allocatable"])
	status := e.PublicStatus()
	if integer(status["unavailable_nodes"]) != 1 {
		t.Fatal("unavailable", encoded(status))
	}
	if num(obj(obj(status["allocated"])["vcpu"])["limit"]) != num(obj(home["vcpu"])["limit"]) {
		t.Fatal("home numbers", encoded(status["allocated"]), encoded(home))
	}
	if r := e.orgReport(); r["capacity"] != nil {
		t.Fatal("sent sums missing a node", encoded(r))
	}
}
