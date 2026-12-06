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
