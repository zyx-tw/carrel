package carrel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
)

// sharedFixture is alice's machine "app" and bob's database machine "pg",
// named in the config as the shared database host.
func sharedFixture(t *testing.T) (*Platform, *Execution, D) {
	p, e := databaseFixture(t)
	p.Execute(context.Background(), "whoami", D{}, person("bob", false))
	bob := find(p.Store.Tenants(), func(t D) bool { return t["slug"] == "bob" })
	host := seedMachine(p, "pg", 10200)
	host["tenant_n"], host["ip"] = bob["n"], "10.200.2.10"
	host["database"] = D{"engine": "postgresql", "name": "shared", "user": "shared", "port": 5432, "certificates": true}
	// Store.Put keeps a row's tenant: the seed was made as alice's.
	p.Store.Remove("machines", 10200)
	p.Store.Put("machines", 10200, integer(bob["n"]), host)
	p.Config.SharedDatabase = &SharedDatabaseConfig{Tenant: "bob", Machine: "pg"}
	return p, e, host
}

// A database on the shared host: the tenant's role, a peer grant to the
// host's port, a client certificate for the machine let in, the rule on
// the host, and the size limit charged to disk_gb.
func TestASharedDatabaseLetsATenantMachineIn(t *testing.T) {
	p, e, host := sharedFixture(t)
	before := num(obj(obj(member(p, "quota_get", D{"detail": "full"})["quota"])["used"])["disk_gb"])
	r := member(p, "database_create", D{"name": "shop", "gb": 2})
	assertOK(t, r)
	if used := num(obj(obj(member(p, "quota_get", D{"detail": "full"})["quota"])["used"])["disk_gb"]); used != before+2 {
		t.Fatalf("disk_gb %v, before %v", used, before)
	}
	peers := e.peers(integer(host["tenant_n"]))
	if len(peers) != 1 || peers[0].Source != tenantPrefix(1) || peers[0].Target != "10.200.2.10" || peers[0].Port != 5432 {
		t.Fatalf("peers: %+v", peers)
	}
	assertOK(t, member(p, "database_access_update", D{"database": "shop", "grant": []any{D{"machine": "app"}}}))

	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	app := p.Store.Get("machines", "10100")
	out := e.databaseReport(app, D{"database_csrs": D{"clients": D{"pg/t1_shop": testCSR(t, key)}}})
	clients := arr(out["database_clients"])
	if len(clients) != 1 {
		t.Fatalf("clients: %s", encoded(out))
	}
	c := obj(clients[0])
	if c["machine"] != "pg" || c["database"] != "t1_shop" || c["role"] != "t1_shop" || c["host"] != "10.200.2.10" || c["cert"] == nil {
		t.Fatalf("client: %s", encoded(c))
	}
	if cn := parseCert(t, str(c["cert"])).Subject.CommonName; cn != "t1_shop" {
		t.Fatalf("certificate CN %q", cn)
	}

	answer := obj(e.databaseReport(p.Store.Get("machines", "10200"), D{})["database_shared"])
	dbs := arr(answer["databases"])
	if len(dbs) != 1 || obj(dbs[0])["name"] != "t1_shop" || obj(dbs[0])["login"] != true || len(arr(obj(dbs[0])["ips"])) != 1 || arr(obj(dbs[0])["ips"])[0] != "10.200.1.10" {
		t.Fatalf("host: %s", encoded(answer))
	}
	// Another tenant's machine gets nothing of it.
	other := p.Store.Get("machines", "10200")
	if out := e.databaseReport(other, D{}); out["database_clients"] != nil {
		t.Fatalf("host as a client: %s", encoded(out))
	}
	// A member's own database machine never hands out the shared role.
	if f := failure(member(p, "database_access_update", D{"machine": "db", "grant": []any{D{"machine": "app", "role": "t1_shop"}}})); f["code"] != "invalid" {
		t.Fatalf("prefix: %s", encoded(f))
	}
}

// The host reports sizes and dumps: over its limit the role may not log
// in; a rollback goes to the host once and is done when it says so; a
// deleted database is dropped, then forgotten, and the peer grant goes
// with the tenant's last one.
func TestASharedDatabaseFollowsItsHost(t *testing.T) {
	p, e, host := sharedFixture(t)
	assertOK(t, member(p, "database_create", D{"name": "shop"}))
	hostNow := func() D { return p.Store.Get("machines", "10200") }
	report := func(shared D) D {
		return obj(e.databaseReport(hostNow(), D{"database_shared": shared})["database_shared"])
	}
	report(D{"sizes": D{"t1_shop": 2 * GiB}, "dumps": D{"t1_shop": []any{D{"name": "20261219T030000Z", "bytes": 1234}, D{"name": "../etc", "bytes": 1}}}})
	l := obj(arr(member(p, "database_list", D{})["databases"])[0])
	if l["state"] != "over_limit" || len(arr(l["dumps"])) != 1 {
		t.Fatalf("list: %s", encoded(l))
	}
	if a := report(D{}); obj(arr(a["databases"])[0])["login"] != false {
		t.Fatalf("over the limit: %s", encoded(a))
	}
	report(D{"sizes": D{"t1_shop": 1024}})
	if a := report(D{}); obj(arr(a["databases"])[0])["login"] != true {
		t.Fatalf("under again: %s", encoded(a))
	}

	if f := failure(member(p, "database_rollback", D{"database": "shop", "dump": "20260101T000000Z", "confirm": "shop"})); f["code"] != "not_found" {
		t.Fatalf("unknown dump: %s", encoded(f))
	}
	assertOK(t, member(p, "database_rollback", D{"database": "shop", "dump": "20261219T030000Z", "confirm": "shop"}))
	restore := obj(report(D{})["restore"])
	if restore["database"] != "t1_shop" || restore["dump"] != "20261219T030000Z" {
		t.Fatalf("restore: %s", encoded(restore))
	}
	if a := report(D{"restored": D{"id": restore["id"]}}); a["restore"] != nil {
		t.Fatalf("restore again: %s", encoded(a))
	}
	if r := obj(obj(arr(member(p, "database_list", D{})["databases"])[0])["restore"]); r["state"] != "done" {
		t.Fatalf("restore state: %s", encoded(r))
	}

	assertOK(t, member(p, "database_delete", D{"database": "shop", "confirm": "shop"}))
	if peers := e.peers(integer(host["tenant_n"])); len(peers) != 0 {
		t.Fatalf("peer kept: %+v", peers)
	}
	if a := report(D{}); len(arr(a["drop"])) != 1 || arr(a["drop"])[0] != "t1_shop" || len(arr(a["databases"])) != 0 {
		t.Fatalf("drop: %s", encoded(a))
	}
	report(D{"dropped": []any{"t1_shop"}})
	if n := len(arr(member(p, "database_list", D{})["databases"])); n != 0 {
		t.Fatalf("%d databases after the drop", n)
	}
}

// Without a host in the config the tools say so.
func TestNoSharedDatabaseHost(t *testing.T) {
	p, _ := databaseFixture(t)
	if f := failure(member(p, "database_create", D{"name": "shop"})); f["code"] != "unsupported" {
		t.Fatalf("%s", encoded(f))
	}
}

// An app bound to a shared database gets its file and shows the database.
func TestAnAppBindsToASharedDatabase(t *testing.T) {
	p, _, _ := sharedFixture(t)
	assertOK(t, member(p, "app_create", D{"machine": "app", "name": "web", "repo": "alice/web", "start": "x", "port": 8000}))
	assertOK(t, member(p, "database_create", D{"name": "shop"}))
	assertOK(t, member(p, "database_access_update", D{"database": "shop", "grant": []any{D{"app": "web"}}}))
	app := p.Store.Get("apps", appID(1, "web"))
	if f := p.Store.appDatabaseFile(app); f != "database-pg-t1_shop.env" {
		t.Fatalf("file %q", f)
	}
	got := obj(obj(member(p, "app_get", D{"app": "web"})["app"])["database"])
	if got["database"] != "shop" || got["role"] != "t1_shop" || got["state"] != "bound" {
		t.Fatalf("app_get: %s", encoded(got))
	}
	assertOK(t, member(p, "database_delete", D{"database": "shop", "confirm": "shop"}))
	if app := p.Store.Get("apps", appID(1, "web")); app["database"] != nil {
		t.Fatalf("still bound: %s", encoded(app))
	}
}
