package carrel

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

// A grant that names an app lets in the machine the app runs on and binds
// the app: its agent is told which DATABASE_URL file to add, and the
// revision of an unbound app does not change (#1999).
func TestAGrantToAnAppBindsItsEnvironment(t *testing.T) {
	p, _ := databaseFixture(t)
	ctx := context.Background()
	r := member(p, "app_create", D{"machine": "app", "name": "web", "repo": "alice/web", "start": "x", "port": 8000})
	assertOK(t, r)
	token := str(r["agent_token"])
	app := p.Store.Get("apps", appID(1, "web"))
	key, _ := envSetKEM.GenerateKey()
	app["env_key"] = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	p.Store.Put("apps", app["id"], 1, app)
	before, _ := p.envFor(app)
	if before != "none" {
		t.Fatalf("unbound revision %q", before)
	}

	r = member(p, "database_access_update", D{"machine": "db", "grant": []any{D{"app": "web"}}})
	assertOK(t, r)
	if access := arr(r["access"]); len(access) != 1 || obj(access[0])["machine"] != "app" || obj(access[0])["role"] != "shop" {
		t.Fatalf("grant: %s", encoded(r))
	}
	app = p.Store.Get("apps", appID(1, "web"))
	env := p.pendingEnv(app)
	if env == nil || env["database"] != "database-db-shop.env" || str(env["revision"]) == before {
		t.Fatalf("env: %s", encoded(env))
	}
	got := obj(member(p, "app_get", D{"app": "web"})["app"])["database"]
	if v := obj(got); v["machine"] != "db" || v["role"] != "shop" || v["state"] != "bound" {
		t.Fatalf("app_get: %s", encoded(got))
	}

	// An agent that does not echo the file predates binding: not applied.
	p.AgentEnvReport(ctx, token, D{"revision": env["revision"]})
	app = p.Store.Get("apps", appID(1, "web"))
	if app["env_applied"] == env["revision"] || !strings.Contains(str(app["env_error"]), "predates database binding") {
		t.Fatalf("old agent: %s", encoded(app))
	}
	if p.pendingEnv(app) != nil {
		t.Fatal("the old agent gets the same revision again")
	}
	// The updated agent registers its key again on start, saying it knows
	// databases: the revision goes out once more.
	p.AgentEnvKey(ctx, token, D{"kem": int(envSetKEM.ID()), "public": str(app["env_key"]), "database": true})
	app = p.Store.Get("apps", appID(1, "web"))
	if p.pendingEnv(app) == nil || app["env_error"] != nil {
		t.Fatalf("updated agent: %s", encoded(app))
	}
	p.AgentEnvReport(ctx, token, D{"revision": env["revision"], "database": "database-db-shop.env"})
	app = p.Store.Get("apps", appID(1, "web"))
	if app["env_applied"] != env["revision"] || p.pendingEnv(app) != nil {
		t.Fatalf("applied: %s", encoded(app))
	}

	// A second database for the same app is refused until the first goes.
	db2 := seedMachine(p, "db2", 10103)
	db2["database"] = D{"engine": "postgresql", "name": "two", "user": "two", "port": 5432, "certificates": true}
	p.Store.Put("machines", 10103, 1, db2)
	if f := failure(member(p, "database_access_update", D{"machine": "db2", "grant": []any{D{"app": "web"}}})); f["code"] != "conflict" {
		t.Fatalf("second database: %v", f)
	}

	// A revoke by app takes the grant and the binding away.
	assertOK(t, member(p, "database_access_update", D{"machine": "db", "revoke": []any{D{"app": "web"}}}))
	app = p.Store.Get("apps", appID(1, "web"))
	if app["database"] != nil || len(databaseGrants(p.Store.Get("machines", "10101"))) != 0 {
		t.Fatalf("revoke: %s", encoded(app))
	}
	if rev, _ := p.envFor(app); rev != "none" {
		t.Fatalf("revision after revoke %q", rev)
	}
}

// A grant revoked by machine leaves the binding, but it no longer adds a
// file; each entry names a machine or an app, never both.
func TestABindingFollowsItsGrant(t *testing.T) {
	p, _ := databaseFixture(t)
	assertOK(t, member(p, "app_create", D{"machine": "app", "name": "web", "repo": "alice/web", "start": "x", "port": 8000}))
	assertOK(t, member(p, "database_access_update", D{"machine": "db", "grant": []any{D{"app": "web", "role": "reader"}}}))
	assertOK(t, member(p, "database_access_update", D{"machine": "db", "revoke": []any{D{"machine": "app", "role": "reader"}}}))
	app := p.Store.Get("apps", appID(1, "web"))
	if p.Store.appDatabaseFile(app) != "" {
		t.Fatal("a revoked grant still adds its file")
	}
	if v := obj(obj(member(p, "app_get", D{"app": "web"})["app"])["database"]); v["state"] != "not_let_in" {
		t.Fatalf("app_get: %s", encoded(v))
	}
	for _, bad := range []D{{"machine": "app", "app": "web"}, {}} {
		if f := failure(member(p, "database_access_update", D{"machine": "db", "grant": []any{bad}})); f["code"] != "invalid" {
			t.Fatalf("%v: %v", bad, f)
		}
	}
	if f := failure(member(p, "database_access_update", D{"machine": "db", "grant": []any{D{"app": "nope"}}})); f["code"] != "not_found" {
		t.Fatalf("unknown app: %v", f)
	}
}

// deployment_apply plans a database machine as machine_create does.
func TestADeploymentPlansADatabase(t *testing.T) {
	p, _ := fixture(t)
	r := member(p, "deployment_plan", D{"machines": []any{D{"name": "db", "database": D{"name": "shop"}, "ssh_keys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIATestAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA test"}}}})
	assertOK(t, r)
	m := obj(arr(r["machines"])[0])
	if obj(m["database"])["name"] != "shop" || num(m["data_disk_gb"]) != 20 {
		t.Fatalf("plan: %s", encoded(m))
	}
	// The contract leaves branch_of out; a call that sends it still fails.
	if f := failure(member(p, "deployment_plan", D{"machines": []any{D{"name": "db", "database": D{"branch_of": "x"}}}})); f["code"] == nil {
		t.Fatal("a branch was planned")
	}
}
