package carrel

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// The host answers plugin_state; carrel shows it and passes on only a
// plugin's name, its settings and who asked (#1995).
func TestPluginsFromTheRegistry(t *testing.T) {
	p, b := fixture(t)
	state := goldenPluginState()
	sent := []D{}
	b.call = func(r D, target string) (any, error) {
		switch r["op"] {
		case "plugin_state":
			return state, nil
		case "plugin_want":
			sent = append(sent, clone(r))
			return D{"wanted": D{}}, nil
		case "inventory":
			return D{}, nil
		}
		return D{"status": "running"}, nil
	}
	app := NewApp(p, nil)
	ctx := context.Background()
	admin := person("root", true)

	rows := map[string]D{}
	for _, row := range dicts(app.Call(ctx, "plugin_list", D{}, admin)["plugins"]) {
		rows[str(row["name"])] = row
	}
	if rows["snapshot"]["state"] != "update_available" || rows["snapshot"]["installed"] != "0.3.0" || rows["backup"]["state"] != "available" {
		t.Fatalf("states: %v", rows)
	}

	backup := D{"backup_storage": "pbs", "guest_storage": "local-lvm"}
	plan := obj(app.Call(ctx, "plugin_create", D{"plugin": "backup", "settings": backup, "dry_run": true}, admin)["plugin"])
	if got := dicts(plan["pve"]); len(got) != 1 || got[0]["path"] != "/storage/pbs" {
		t.Fatalf("the dry run fills the settings into the paths: %v", plan)
	}
	if len(sent) != 0 {
		t.Fatalf("a dry run asked the host: %v", sent)
	}
	for _, bad := range []D{
		{"plugin": "nope", "confirm": "nope"},
		{"plugin": "backup", "settings": D{"backup_storage": "pbs"}, "confirm": "backup"},
		{"plugin": "backup", "settings": merge(backup, D{"node": "x"}), "confirm": "backup"},
		{"plugin": "backup", "settings": D{"backup_storage": "../etc", "guest_storage": "x"}, "confirm": "backup"},
		{"plugin": "backup", "settings": backup},
		{"plugin": "backup", "settings": backup, "confirm": "snapshot"},
	} {
		if r := app.Call(ctx, "plugin_create", bad, admin); boolean(r["ok"]) {
			t.Fatalf("accepted %v", bad)
		}
	}
	if len(sent) != 0 {
		t.Fatalf("a refused request reached the host: %v", sent)
	}
	r := app.Call(ctx, "plugin_create", D{"plugin": "backup", "settings": backup, "confirm": "backup"}, admin)
	if !boolean(r["ok"]) || obj(r["plugin"])["state"] != "installing" {
		t.Fatalf("install: %v", r)
	}
	want := D{"op": "plugin_want", "install": D{"name": "backup", "settings": backup}, "by": "root"}
	if len(sent) != 1 || !reflect.DeepEqual(sent[0], want) {
		t.Fatalf("the host got %v, want only %v", sent, want)
	}

	assertCode(t, app.Call(ctx, "plugin_delete", D{"plugin": "backup", "confirm": "backup"}, admin), "not_found")
	r = app.Call(ctx, "plugin_delete", D{"plugin": "snapshot", "confirm": "snapshot"}, admin)
	if !boolean(r["ok"]) || !reflect.DeepEqual(sent[1], D{"op": "plugin_want", "remove": "snapshot", "by": "root"}) {
		t.Fatalf("remove: %v %v", r, sent)
	}

	state["wanted"] = D{"backup": D{"action": "install"}}
	state["last"] = D{"snapshot": D{"action": "install", "result": "failed", "detail": "does not match the registry's sha256", "at": 1, "sha256": strings.Repeat("a", 64)}}
	rows = map[string]D{}
	for _, row := range dicts(app.Call(ctx, "plugin_list", D{}, admin)["plugins"]) {
		rows[str(row["name"])] = row
	}
	if rows["backup"]["state"] != "installing" || rows["snapshot"]["state"] != "failed" || obj(rows["snapshot"]["last"])["detail"] == nil {
		t.Fatalf("after: %v", rows)
	}

	// The registry lists another archive since: the failure is past.
	obj(state["last"])["snapshot"].(D)["sha256"] = strings.Repeat("c", 64)
	for _, row := range dicts(app.Call(ctx, "plugin_list", D{}, admin)["plugins"]) {
		if row["name"] == "snapshot" && row["state"] != "update_available" {
			t.Fatalf("a failure of an archive the registry no longer lists: %v", row)
		}
	}

	assertCode(t, app.Call(ctx, "plugin_list", D{}, person("alice", false)), "forbidden")
	p.Config.NoMachines = true
	if r := app.Call(ctx, "plugin_list", D{}, admin); boolean(r["ok"]) {
		t.Fatalf("a site with no nodes listed plugins: %v", r)
	}
}
