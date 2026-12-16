package carrel

import (
	"context"
	"strings"
	"testing"
)

const (
	wholeTestBody = "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	// 56 characters are still valid base64, but the key inside ends early.
	cutTestBody = "AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9ok"
)

func TestWholeKey(t *testing.T) {
	for line, want := range map[string]bool{
		"ssh-ed25519 " + wholeTestBody:                     true,
		"ssh-ed25519 " + wholeTestBody + " alice@laptop x": true,
		userCATestKey:                           true,
		"ssh-ed25519 " + cutTestBody + " c1754": false,
		"ssh-ed25519 " + wholeTestBody[:67]:     false,
		"ssh-ed25519 " + wholeTestBody + "AAAA": false,
		"ssh-rsa " + wholeTestBody:              false,
		"ssh-ed25519 AAAA":                      false,
		"ssh-ed25519":                           false,
		"":                                      false,
	} {
		if wholeKey(line) != want {
			t.Errorf("wholeKey(%q) is not %v", line, want)
		}
	}
}

// A key that was cut short is refused where it comes in, by name, not by pct
// when a container is created (#1770).
func TestACutKeyIsRefusedByName(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	ctx, alice := context.Background(), person("alice", false)
	cut := "ssh-ed25519 " + cutTestBody + " c1754"
	good := "ssh-ed25519 " + wholeTestBody + " laptop"
	seedMachine(p, "web", 10100)
	refused := func(tool string, a D, names string) {
		t.Helper()
		f := failure(app.Call(ctx, tool, a, alice))
		if f["code"] != "invalid" || !strings.Contains(str(f["message"]), names) || !strings.Contains(str(f["message"]), "not a whole public key") {
			t.Fatalf("%s: %v", tool, f)
		}
	}
	both := []any{good, cut}
	refused("ssh_key_create", D{"key": cut}, "c1754")
	refused("ssh_key_create", D{"key": "ssh-ed25519 " + cutTestBody}, "ending in "+cutTestBody[len(cutTestBody)-8:])
	refused("machine_create", D{"name": "box", "kind": "ct", "ssh_keys": both, "dry_run": true}, "c1754")
	refused("deployment_plan", D{"machines": []any{D{"name": "box", "ssh_keys": both}}}, "c1754")
	refused("machine_access_reset", D{"machine": "web", "confirm": "web", "ssh_keys": both, "dry_run": true}, "c1754")

	// One saved before the check: the message says which to replace.
	p.Store.Put("keys", "1-old", 1, D{"id": "old", "key": cut})
	refused("machine_create", D{"name": "box", "kind": "ct", "dry_run": true}, "saved SSH key old")
	refused("machine_access_reset", D{"machine": "web", "confirm": "web", "dry_run": true}, "saved SSH key old")
	assertOK(t, app.Call(ctx, "ssh_key_delete", D{"ssh_key_id": "old"}, alice))
	assertOK(t, app.Call(ctx, "ssh_key_create", D{"key": good}, alice))
	assertOK(t, app.Call(ctx, "machine_create", D{"name": "box", "kind": "ct", "dry_run": true}, alice))
}
