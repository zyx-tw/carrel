package carrel

// TestAutoApprove pins which requests carrel approves by itself (PLAN 5.3,
// 6.10): a name the tenant owns, by a zone of its own or an owner TXT record,
// with nothing to adopt, and a port above 1023 off the sensitive list. Every
// name of the site's own zone, a sub-zone of it included, waits for an
// admin, whatever records it holds
// (a zone under it cannot be added).

import (
	"context"
	"strings"
	"testing"
)

func TestAutoApprove(t *testing.T) {
	p, b, _ := originFixture(t)
	dns := &statefulDNS{records: map[string][]D{}, list: true, zones: []D{
		{"id": "0123456789abcdef0123456789abcdef", "name": "lab.example", "token": "zone-token-0123456789abcdef"},
		{"id": "1123456789abcdef0123456789abcdef", "name": "shared.example", "token": "zone-token-1123456789abcdef"},
	}}
	p.Config.CloudflareAPI = dns.serve(t).URL
	p.Config.CloudflareToken, p.Config.CloudflareZone = "test", "test"
	p.Config.ZoneDir = t.TempDir()
	p.sshProbe = func(context.Context, D) bool { return true }
	rec := &recorder{fakeBackend: b, p: p}
	p.Backend = rec
	runQueue(p)
	g := &goldenRun{t: t, p: p, app: NewApp(p, nil), rec: rec, tools: map[string]bool{}}
	alice, bob, admin := person("alice", false), person("bob", false), person("root", true)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGoldenGoldenGoldenGoldenGoldenGoldenGold golden"
	g.call("s", "ssh_key_create", D{"key": key}, alice)
	g.call("s", "ssh_key_create", D{"key": key}, bob)
	for _, z := range []D{
		{"name": "lab.example", "token": "zone-token-0123456789abcdef", "tenants": []any{"alice"}},
		{"name": "shared.example", "token": "zone-token-1123456789abcdef"},
	} {
		if r := g.call("z", "zone_create", z, admin); r["ok"] != true {
			t.Fatalf("zone_create %s: %v", z["name"], r)
		}
	}
	txt := func(name, value, comment string) {
		dns.mu.Lock()
		defer dns.mu.Unlock()
		dns.records[name] = append(dns.records[name], D{"id": "txt-" + name + value, "type": "TXT", "name": name, "content": `"` + value + `"`, "comment": comment})
	}
	dns.records["taken.lab.example"] = []D{{"id": "taken", "type": "A", "name": "taken.lab.example", "content": "192.0.2.9"}}
	txt("_carrel-owner.mine.shared.example", "carrel-tenant=alice", "")
	txt("_carrel-owner.theirs.shared.example", "carrel-tenant=bob", "")
	txt("_carrel-owner.forged.shared.example", "carrel-tenant=alice", "carrel:acme")
	txt("_carrel-owner.app.sub.winlab.tw", "carrel-tenant=alice", "")
	txt("_carrel-owner.wild.shared.example", "carrel-tenant=alice", "")

	for _, c := range []struct {
		name, kind, want, review string
	}{
		{"www.lab.example", "exact", "approved", ""},
		{"*.apps.lab.example", "wildcard", "approved", ""},
		{"taken.lab.example", "exact", "pending", "adopt"},
		{"mine.shared.example", "exact", "approved", ""},
		{"*.wild.shared.example", "wildcard", "approved", ""},
		{"theirs.shared.example", "exact", "pending", "_carrel-owner.theirs.shared.example"},
		{"forged.shared.example", "exact", "pending", "carrel-tenant=alice"},
		{"open.shared.example", "exact", "pending", "carrel-tenant=alice"},
		{"app.sub.winlab.tw", "exact", "pending", "shared by the lab"},
		{"lab.winlab.tw", "exact", "pending", "shared by the lab"},
		{"www.winlab.tw", "exact", "pending", "shared by the lab"},
		{"winlab.tw", "exact", "pending", "shared by the lab"},
	} {
		dry := g.call("d", "domain_request", D{"name": c.name, "kind": c.kind, "reason": "a name", "dry_run": true}, alice)
		if (dry["approval"] == "automatic") != (c.want == "approved") {
			t.Errorf("%s dry run: %v", c.name, dry)
		}
		r := g.call("d", "domain_request", D{"name": c.name, "kind": c.kind, "reason": "a name"}, alice)
		req := obj(r["request"])
		if req["status"] != c.want || !strings.Contains(str(req["review"]), c.review) {
			t.Errorf("%s: status %v review %q, want %s %q", c.name, req["status"], req["review"], c.want, c.review)
		}
		if c.want == "approved" && (req["decided_by"] != autoApprover || req["grant"] == nil) {
			t.Errorf("%s: approved without a grant: %v", c.name, req)
		}
		// Keep the pending cap out of the way.
		if c.want == "pending" {
			g.call("d", "request_reject", D{"request_id": req["id"]}, admin)
		}
	}
	// No name of the site's own zone is ever approved by carrel, whatever a
	// record says; the platform's names are refused before that.
	for _, name := range []string{"auth.winlab.tw", "carrel.winlab.tw", "api.winlab.tw"} {
		r := g.call("d", "domain_request", D{"name": name, "reason": "a name"}, alice)
		if obj(r["request"])["status"] == "approved" {
			t.Errorf("%s was approved: %v", name, r)
		}
	}
	for _, grant := range p.Store.Objects("domain_grants") {
		if under(str(grant["name"]), specialZone) {
			t.Errorf("a grant in %s: %v", specialZone, grant)
		}
	}

	for _, c := range []struct {
		port   int
		want   string
		review string
	}{
		{25565, "approved", ""},
		{3306, "pending", "well-known"},
		{1000, "pending", "well-known"},
		{6443, "pending", "well-known"},
		{25566, "approved", ""},
		{25567, "approved", ""},
		{25568, "approved", ""},
		{25569, "approved", ""},
		// Public ports are shared by the site: the sixth waits for an admin.
		{25570, "pending", "already holds 5"},
	} {
		r := g.call("p", "port_request", D{"public_port": c.port, "reason": "a port"}, bob)
		req := obj(r["request"])
		if req["status"] != c.want || !strings.Contains(str(req["review"]), c.review) {
			t.Errorf("port %d: status %v review %q, want %s %q", c.port, req["status"], req["review"], c.want, c.review)
		}
		if c.want == "pending" {
			g.call("p", "request_reject", D{"request_id": req["id"]}, admin)
		}
	}
}
