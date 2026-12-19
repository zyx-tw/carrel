package carrel

import "testing"

// TestGoldenVIPs covers virtual addresses (issue #96): no new one (#2009),
// previews, holders, replacement, machine deletion and removal.
func TestGoldenVIPs(t *testing.T) { runGolden(t, "vips.txt", vipScenario, false) }

func vipScenario(g *goldenRun) {
	alice, bob := person("alice", false), person("bob", false)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGoldenGoldenGoldenGoldenGoldenGoldenGoldAAA golden"
	call := g.call
	call("s", "ssh_key_create", D{"key": key}, alice)
	call("s", "machine_create", D{"name": "cp1"}, alice)
	call("s", "machine_create", D{"name": "cp2"}, alice)
	call("s", "machine_create", D{"name": "cp3"}, alice)
	call("s", "ssh_key_create", D{"key": key}, bob)
	call("s", "machine_create", D{"name": "other"}, bob)

	// No new address is made (#2009): alice holds api and b to e from
	// before. Set holders: preview, set, list, replace, bad requests.
	call("a", "vip_create", D{"name": "new", "machines": []any{"cp1"}}, alice)
	for _, name := range []string{"api", "b", "c", "d"} {
		heldVIP(g.p, tenantOfSlug(g.p, "alice"), name)
	}
	call("a", "vip_create", D{"name": "api", "machines": []any{"cp1", "cp2"}, "dry_run": true}, alice)
	call("a", "vip_create", D{"name": "api", "machines": []any{"cp2", "cp1"}, "detail": "full"}, alice)
	call("a", "vip_list", D{}, alice)
	call("a", "vip_create", D{"name": "api", "machines": []any{"cp1", "cp2", "cp3"}}, alice)
	call("a", "vip_create", D{"name": "dup", "machines": []any{"cp1", "cp1"}}, alice)
	call("a", "vip_create", D{"name": "theirs", "machines": []any{"other"}}, alice)
	call("a", "vip_list", D{}, bob)

	for _, name := range []string{"b", "c", "d"} {
		call("l", "vip_create", D{"name": name, "machines": []any{"cp3"}}, alice)
	}

	// Deleting a holder keeps the address for the others.
	call("x", "machine_delete", D{"machine": "cp3", "confirm": "cp3"}, alice)
	call("x", "vip_list", D{}, alice)

	// Remove: preview, remove, missing, and a removed address does not
	// come back.
	call("r", "vip_delete", D{"vip": "api", "dry_run": true}, alice)
	call("r", "vip_delete", D{"vip": "api", "detail": "full"}, alice)
	call("r", "vip_delete", D{"vip": "api"}, alice)
	call("r", "vip_create", D{"name": "api", "machines": []any{"cp1"}}, alice)
	for _, name := range []string{"b", "c", "d"} {
		call("r", "vip_delete", D{"vip": name}, alice)
	}
	call("r", "vip_list", D{}, alice)
}
