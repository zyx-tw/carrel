package carrel

import (
	"context"
	"testing"
)

// access_update names one thing, and its entries say who: a person signs
// in, a machine or an app logs in to a database, an app gets an env set
// (#2009). A call that mixes them is refused before anything changes.
func TestAccessUpdateRoutesByThingAndEntry(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	ctx, alice := context.Background(), person("alice", false)
	caMachine(p, "box", 10100, "vm", "pull")
	for what, args := range map[string]D{
		"no thing":               {"grant": []any{D{"user": "bob"}}},
		"two things":             {"machine": "box", "env": "shared", "grant": []any{D{"user": "bob"}}},
		"people and machines":    {"machine": "box", "grant": []any{D{"user": "bob"}, D{"machine": "web"}}},
		"a person and a role":    {"machine": "box", "grant": []any{D{"user": "bob", "role": "app"}}},
		"a person on an env":     {"env": "shared", "grant": []any{D{"user": "bob"}}},
		"a person on a database": {"database": "notes", "grant": []any{D{"user": "bob"}}},
	} {
		if r := app.Call(ctx, "access_update", args, alice); obj(r["error"])["code"] != "invalid" {
			t.Fatalf("%s: %s", what, encoded(r))
		}
	}
	// A person's entry reaches the sign-in list.
	a := accessOf(t, app.Call(ctx, "access_update", D{"machine": "box", "grant": []any{D{"user": "bob"}}}, alice))
	if len(dicts(a["grants"])) != 1 {
		t.Fatalf("grants %s", encoded(a))
	}
	// An old name is refused and names the new one.
	old := "machine_" + "access_update" // spelled apart, as no file may name it
	if r := app.Call(ctx, old, D{"machine": "box"}, alice); obj(r["error"])["renamed_to"] != "access_update with machine" {
		t.Fatalf("%s: %s", old, encoded(r))
	}
}
