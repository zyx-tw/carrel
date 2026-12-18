package carrel

import "testing"

// A request that names a site other than the home site is refused naming
// that site, not the home site: a member reads the site field to tell which
// site is full (#1957).
func TestARefusalNamesTheSiteTheRequestNamed(t *testing.T) {
	p, _, _ := nodeFixture(t)
	twoSites(p)
	keys := []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIATestAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA test"}

	// Refused before a site is placed: the ISO is unknown.
	f := failure(member(p, "machine_create", D{"name": "x1", "site": "gpu", "iso": "x", "dry_run": true}))
	if f["code"] != "not_found" || f["site"] != "gpu" {
		t.Fatalf("unknown ISO on gpu: %s", encoded(f))
	}

	// Refused by placement: gpu has no disk left, under a quota that allows it.
	q := merge(obj(p.Store.TenantN(1)["quota"]), D{"disk_gb": 1000000})
	p.Store.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(q)), 1)
	f = failure(member(p, "machine_create", D{"name": "x2", "site": "gpu", "disk_gb": 100000, "ssh_keys": keys, "dry_run": true}))
	if f["code"] != "capacity_exhausted" || f["site"] != "gpu" {
		t.Fatalf("full gpu: %s", encoded(f))
	}

	// The same refusal from a queued operation names gpu too.
	runQueue(p)
	r := member(p, "machine_create", D{"name": "x4", "site": "gpu", "disk_gb": 100000, "ssh_keys": keys, "wait_seconds": 0})
	op := awaitStateWithinMs(t, p, str(obj(r["operation"])["id"]), "failed")
	if f := obj(op["error"]); f["code"] != "capacity_exhausted" || f["site"] != "gpu" {
		t.Fatalf("full gpu, queued: %s", encoded(op))
	}

	// A request that names no site still names the home site.
	f = failure(member(p, "machine_create", D{"name": "x3", "iso": "x", "dry_run": true}))
	if f["code"] != "not_found" || f["site"] != "b09" {
		t.Fatalf("unknown ISO on the home site: %s", encoded(f))
	}
}
