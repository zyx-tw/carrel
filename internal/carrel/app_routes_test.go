package carrel

import (
	"context"
	"fmt"
	"testing"
)

// routesFixture has an app on the machine web (site) and an app that
// sleeps when idle (hook), with v1 live.
func routesFixture(t *testing.T) (*Platform, *App, func(string, D) D) {
	t.Helper()
	p, a, _ := appFixture(t)
	p.Config.ServiceHosts = []ServiceHostConfig{{Name: "fn01", Router: "10.200.0.20:8090", TokenSHA256: digest(testHostToken)}}
	p.Config.ServiceEnvKey = testEnvKey
	alice := person("alice", false)
	call := func(tool string, args D) D { return a.Call(context.Background(), tool, args, alice) }
	assertOK(t, call("app_create", D{"name": "hook", "image": "ghcr.io/alice/hook:1", "port": 9000}))
	report(t, a, `{"revision":1,"services":[{"id":"t1-hook","current":"v1","versions":[{"version":"v1","state":"ready","bytes":1}]}]}`)
	return p, a, call
}

// One tool vocabulary reaches both kinds of app, and each refuses what is
// only for the other (#2009, item 10).
func TestAppToolsReachBothKindsOfApp(t *testing.T) {
	p, _, call := routesFixture(t)

	// The list holds both, and says where each runs.
	where := map[string]any{}
	for _, row := range dicts(call("app_list", D{})["apps"]) {
		where[str(row["name"])] = row["runs_on"]
	}
	if len(where) != 2 || where["site"] != nil || where["hook"] != "service_host" {
		t.Fatalf("app_list %v", where)
	}
	if got := obj(call("app_get", D{"app": "hook"})["app"]); got["runs_on"] != "service_host" || got["current"] != "v1" {
		t.Fatalf("app_get %v", got)
	}

	// One name space: a name is one kind of app or the other.
	assertCode(t, call("app_create", D{"machine": "web", "name": "hook", "repo": "alice/x", "start": "x", "port": 8001}), "conflict")
	assertCode(t, call("app_create", D{"name": "site", "image": "ghcr.io/alice/site:1"}), "conflict")
	// An app with an image takes no machine settings, and one without
	// takes the machine ones.
	assertCode(t, call("app_create", D{"name": "x", "image": "ghcr.io/alice/x:1", "machine": "web"}), "invalid")
	assertCode(t, call("app_create", D{"name": "x"}), "invalid")
	assertCode(t, call("app_create", D{"machine": "web", "name": "x", "repo": "alice/x", "start": "x", "port": 80}), "invalid")
	// An image may listen on a low port.
	assertOK(t, call("app_create", D{"name": "low", "image": "ghcr.io/alice/low:1", "port": 80}))

	// A new version of the app that sleeps keeps its port and takes the new image.
	r := call("app_deploy", D{"app": "hook", "image": "ghcr.io/alice/hook:2"})
	assertOK(t, r)
	if f := p.Store.Get("services", serviceID(1, "hook")); f["pending"] == nil || f["pending"] == "" {
		t.Fatalf("app_deploy %v", f)
	}
	if got := obj(r["app"]); got["runs_on"] != "service_host" {
		t.Fatalf("app_deploy answer %v", r)
	}
	assertCode(t, call("app_deploy", D{"app": "hook", "release": "0123456789abcdef"}), "invalid")
	// The sleeping settings are not for an app on a machine.
	assertCode(t, call("app_deploy", D{"app": "site", "image": "ghcr.io/alice/site:1"}), "invalid")
	assertCode(t, call("app_update", D{"app": "site", "registry": D{}}), "invalid")
	assertCode(t, call("app_update", D{"app": "nobody", "registry": D{}}), "not_found")
	assertCode(t, call("app_schedule_create", D{"app": "site", "name": "tick", "cron": "* * * * *"}), "not_found")
}

// An app that sleeps when idle takes its variables from one environment
// set; revoking or deleting the set drops only the values the set gave.
func TestSleepingAppsReadOneEnvironmentSet(t *testing.T) {
	p, a, call := routesFixture(t)
	pending := func() string { return str(p.Store.Get("services", serviceID(1, "hook"))["pending"]) }
	live := func(revision int, version string) {
		t.Helper()
		report(t, a, `{"revision":`+fmt.Sprint(revision)+`,"services":[{"id":"t1-hook","current":"`+version+`","versions":[{"version":"`+version+`","state":"ready","bytes":1}]}]}`)
	}

	// Granted but never sent: revoking builds nothing, so variables the
	// app had before sets reached it stay.
	assertOK(t, call("env_upload", D{"env": "idle"}))
	assertOK(t, call("access_update", D{"env": "idle", "grant": []any{D{"app": "hook"}}}))
	assertOK(t, call("access_update", D{"env": "idle", "revoke": []any{D{"app": "hook"}}}))
	if pending() != "" {
		t.Fatalf("a revoke of values never sent built %s", pending())
	}

	// One set at a time.
	link := envUploadLink(t, call, "hook")
	assertCode(t, call("access_update", D{"env": "idle", "grant": []any{D{"app": "hook"}}}), "conflict")

	// An upload while a build runs is refused whole, and the link stays.
	assertOK(t, call("app_deploy", D{"app": "hook", "image": "ghcr.io/alice/hook:2"}))
	if code, out := putEnv(t, a, link, "A=1\n"); code != 409 {
		t.Fatalf("upload during a build: %d %v", code, out)
	}
	live(2, "v2")
	if code, out := putEnv(t, a, link, "A=1\n"); code != 200 || pending() != "v3" {
		t.Fatalf("upload: %d %v, pending %s", code, out, pending())
	}
	sets := dicts(call("env_list", D{})["sets"])
	for _, s := range sets {
		if s["name"] == "hook-env" && obj(arr(s["apps"])[0])["state"] != "current" {
			t.Fatalf("env_list %v", s)
		}
	}

	// Deleting the set while a build runs is refused, then builds a
	// version without its values.
	assertCode(t, call("env_delete", D{"env": "hook-env", "confirm": "hook-env"}), "conflict")
	live(3, "v3")
	assertOK(t, call("env_delete", D{"env": "hook-env", "confirm": "hook-env"}))
	if pending() != "v4" {
		t.Fatalf("env_delete built %q", pending())
	}
	if got := obj(call("app_get", D{"app": "hook", "detail": "full"})["app"]); len(arr(obj(arr(got["versions"])[0])["env_keys"])) != 0 {
		t.Fatalf("v4 keeps values: %v", got["versions"])
	}

	// Deleting the app drops its grants, so a new app of the same name
	// is not granted by accident.
	live(4, "v4")
	assertOK(t, call("access_update", D{"env": "idle", "grant": []any{D{"app": "hook"}}}))
	assertOK(t, call("app_delete", D{"app": "hook", "confirm": "hook"}))
	for _, s := range dicts(call("env_list", D{})["sets"]) {
		if s["name"] == "idle" && len(arr(s["apps"])) != 0 {
			t.Fatalf("a deleted app is still granted: %v", s)
		}
	}
}
