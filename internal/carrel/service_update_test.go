package carrel

import (
	"context"
	"strings"
	"testing"
)

// service_update takes the environment, the registry credentials and the
// GitHub link in one call. Every part is checked before one is applied.
func TestServiceUpdateChecksEveryPartBeforeItAppliesOne(t *testing.T) {
	p, a := serviceFixture(t)
	p.Config.ServiceEnvKey = testEnvKey
	alice := person("alice", false)
	call := func(args D) D {
		return a.Call(context.Background(), "service_update", merge(D{"service": "hook"}, args), alice)
	}
	service := func() D {
		return obj(a.Call(context.Background(), "service_get", D{"service": "hook"}, alice)["service"])
	}
	assertOK(t, a.Call(context.Background(), "service_deploy", D{"service": "hook", "image": "ghcr.io/alice/hook:1"}, alice))

	// Nothing to change, and a part both given and cleared.
	assertCode(t, call(D{}), "invalid")
	assertCode(t, call(D{"env": D{}, "clear": []any{"env"}}), "invalid")
	assertCode(t, call(D{"clear": []any{"env", "env"}}), "invalid")
	assertCode(t, call(D{"link": D{}}), "invalid")

	// The first build is still going, so clearing the environment is
	// refused. The link, which is applied first, is not written either.
	assertCode(t, call(D{"link": D{"repo": "alice/hook"}, "clear": []any{"env"}}), "conflict")
	if got := service(); got["repo"] != nil {
		t.Fatalf("a refused call linked the service: %v", got)
	}
	report(t, a, `{"revision":1,"services":[{"id":"t1-hook","versions":[{"version":"v1","state":"ready","bytes":1}]}]}`)

	// A dry run checks the parts and writes nothing.
	r := call(D{"link": D{"repo": "alice/hook"}, "registry": D{}, "env": D{}, "dry_run": true})
	assertOK(t, r)
	if r["dry_run"] != true || obj(r["link"])["repo"] != "alice/hook" || obj(r["registry"])["registry"] != "ghcr.io" || obj(r["env"])["url"] != nil || service()["repo"] != nil {
		t.Fatalf("dry run: %s", encoded(r))
	}
	if n := len(p.Store.Objects("service_env_links", 1)); n != 0 {
		t.Fatalf("a dry run made %d upload links", n)
	}

	// All three at once: one entry per part, each as its part answers.
	r = call(D{"link": D{"repo": "alice/hook"}, "registry": D{}, "env": D{}})
	assertOK(t, r)
	link, registry, env := obj(r["link"]), obj(r["registry"]), obj(r["env"])
	if r["service"] != "hook" || r["dry_run"] != false ||
		!strings.Contains(str(link["workflow"]), "service: hook") ||
		!strings.Contains(str(registry["url"]), "/services/v1/registry/cfr_") ||
		!strings.Contains(str(env["url"]), "/services/v1/env/cfe_") {
		t.Fatalf("update: %s", encoded(r))
	}
	if got := service(); got["repo"] != "alice/hook" {
		t.Fatalf("not linked: %v", got)
	}

	// Clearing some parts while setting another.
	r = call(D{"clear": []any{"link", "registry"}, "env": D{}})
	assertOK(t, r)
	if obj(r["link"])["unlinked"] != "alice/hook" || obj(r["registry"])["cleared"] != nil || obj(r["env"])["url"] == nil || service()["repo"] != nil {
		t.Fatalf("clear: %s", encoded(r))
	}
	// Clearing the environment builds a version, and its accounting is the call's.
	r = call(D{"clear": []any{"env"}})
	assertOK(t, r)
	if obj(r["env"])["state"] != "building" || r["quota_after"] == nil || service()["state"] != "building" {
		t.Fatalf("clear env: %s", encoded(r))
	}
	// Another tenant's member cannot name the service.
	assertCode(t, a.Call(context.Background(), "service_update", D{"service": "hook", "env": D{}}, person("bob", false)), "not_found")
}

// storedServices is everything service_update may write, as one string: the
// tenant's records and the two counters the hosts and the versions read.
func storedServices(t *testing.T, p *Platform) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		"SELECT kind||' '||id||' '||tenant||' '||data FROM objects ORDER BY kind,id",
		"SELECT kind||' '||id||' '||data FROM site WHERE kind='services' ORDER BY id",
	} {
		rows, err := p.Store.DB.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			out.WriteString(row + "\n")
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

// The parts of one service_update are written together: a write that fails
// in a later part leaves nothing of the earlier ones, and the maintenance
// loop is woken only for what was committed (#1498).
func TestServiceUpdateWritesItsPartsTogether(t *testing.T) {
	// The write that fails: the last part's, after the parts before it.
	const newVersion = "NEW.kind='service_versions' AND json_extract(NEW.data,'$.state')='building'"
	const envLink = "NEW.kind='service_env_links' AND json_extract(NEW.data,'$.purpose') IS NULL"
	for _, tc := range []struct {
		name  string
		args  D
		fails string
		check func(t *testing.T, r, service D)
	}{
		{"every part cleared", D{"clear": []any{"link", "registry", "env"}}, newVersion, func(t *testing.T, r, service D) {
			if obj(r["link"])["unlinked"] != "alice/hook" || obj(r["registry"])["cleared"] != "ghcr.io" || obj(r["env"])["state"] != "building" || service["repo"] != nil || service["registry"] != nil {
				t.Fatalf("update %s, service %s", encoded(r), encoded(service))
			}
		}},
		{"another repository, new credentials and a new environment", D{"link": D{"repo": "alice/other", "previews": true}, "registry": D{}, "env": D{}}, envLink, func(t *testing.T, r, service D) {
			if obj(r["link"])["repo"] != "alice/other" || obj(r["registry"])["url"] == nil || obj(r["env"])["url"] == nil || service["repo"] != "alice/other" || service["previews"] != true {
				t.Fatalf("update %s, service %s", encoded(r), encoded(service))
			}
		}},
		{"previews off, credentials cleared and a new environment", D{"link": D{"repo": "alice/hook"}, "clear": []any{"registry"}, "env": D{}}, envLink, func(t *testing.T, r, service D) {
			if obj(r["link"])["previews"] != false || obj(r["env"])["url"] == nil || service["repo"] != "alice/hook" || service["previews"] != nil || service["registry"] != nil {
				t.Fatalf("update %s, service %s", encoded(r), encoded(service))
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, a := serviceFixture(t)
			p.Config.ServiceEnvKey = testEnvKey
			a.forges = fakeForge{"good": push("alice/hook", "42", "main"), "pr7": pullToken("alice/hook", "42", 7, "feature")}
			alice := person("alice", false)
			ctx := context.Background()
			call := func(tool string, args D) D { return a.Call(ctx, tool, merge(D{"service": "hook"}, args), alice) }
			deploy := func(token, c string) {
				t.Helper()
				body := `{"image":"ghcr.io/alice/hook@sha256:` + strings.Repeat(c, 64) + `"}`
				if code, out := do(t, a, "POST", "/services/v1/deploy/alice/hook", token, strings.NewReader(body)); code != 200 {
					t.Fatalf("deploy by %s: %d %s", token, code, encoded(out))
				}
			}
			// A linked service with credentials, an upload link not used yet
			// and a preview with its domain.
			assertOK(t, call("service_deploy", D{"image": "ghcr.io/alice/hook:1"}))
			report(t, a, `{"revision":1,"services":[{"id":"t1-hook","current":"v1","versions":[{"version":"v1","state":"ready","bytes":1}]}]}`)
			assertOK(t, call("service_update", D{"link": D{"repo": "alice/hook", "previews": true}, "registry": D{}}))
			deploy("good", "b")
			report(t, a, `{"revision":2,"services":[{"id":"t1-hook","current":"v2","versions":[{"version":"v2","state":"ready","bytes":1}]}]}`)
			deploy("pr7", "a")
			f := p.Store.Get("services", serviceID(1, "hook"))
			f["registry"], f["registry_auth"] = "ghcr.io", "sealed"
			p.Store.Put("services", f["id"], 1, f)
			preview := serviceID(1, "pr-7-hook")
			if _, found := domainNamed(p.execution(ctx).domains(1), "pr-7-hook.alice.winlab.tw"); !found || p.Store.Get("services", preview) == nil {
				t.Fatal("the fixture has no preview with a domain")
			}
			select {
			case <-p.maintainKick:
			default:
			}

			p.Store.Exec("CREATE TRIGGER full BEFORE INSERT ON objects WHEN " + tc.fails + " BEGIN SELECT RAISE(ABORT,'database or disk is full'); END")
			before := storedServices(t, p)
			if r := call("service_update", tc.args); boolean(r["ok"]) {
				t.Fatalf("the failed write was not reported: %s", encoded(r))
			}
			if after := storedServices(t, p); after != before {
				t.Fatalf("a failed update left some of its parts.\nbefore:\n%s\nafter:\n%s", before, after)
			}
			select {
			case <-p.maintainKick:
				t.Fatal("the maintenance loop was woken for previews that are still there")
			default:
			}

			// The same call once the store takes the write: every part is there.
			p.Store.Exec("DROP TRIGGER full")
			r := call("service_update", tc.args)
			assertOK(t, r)
			tc.check(t, r, p.Store.Get("services", serviceID(1, "hook")))
			if _, found := domainNamed(p.execution(ctx).domains(1), "pr-7-hook.alice.winlab.tw"); found || p.Store.Get("services", preview) != nil {
				t.Fatal("the preview or its domain outlived the link it came from")
			}
			select {
			case <-p.maintainKick:
			default:
				t.Fatal("the maintenance loop was not woken to drop the preview's route")
			}
		})
	}
}
