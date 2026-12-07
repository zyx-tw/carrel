package carrel

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Root on the box calls tools through the control socket (`carrel tool`,
// #1568) and turns automatic upgrades on there, as the ISO's first boot
// does (#1567). Off is the default.
func TestToolsOnTheControlSocket(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	dir, err := os.MkdirTemp("", "cs")
	must(err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "control.sock")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	must(ServeControl(ctx, path, app.ControlHandler(dir)))
	call := func(name string, args string) D {
		t.Helper()
		status, out, err := CallTool(ctx, path, name, []byte(args))
		must(err)
		var answer D
		must(json.Unmarshal(out, &answer))
		if name != "" && boolean(answer["ok"]) != (status == 200) {
			t.Fatalf("%s: status %d for %s", name, status, out)
		}
		return answer
	}
	listed := map[string]bool{}
	for _, tool := range dicts(call("", "")["tools"]) {
		listed[str(tool["name"])] = true
	}
	if !listed["upgrade_update"] || !listed["machine_list"] {
		t.Fatalf("the socket does not list admin and member tools: %v", listed)
	}
	r := call("upgrade_get", "{}")
	if !boolean(r["ok"]) || boolean(r["auto"]) || r["window"] != upgradeWindow || obj(r["running"])["version"] != Version {
		t.Fatalf("default: %v", r)
	}
	r = call("upgrade_update", `{"auto": true}`)
	if !boolean(r["auto"]) || r["changed_by"] != "root" {
		t.Fatalf("on: %v", r)
	}
	r = call("upgrade_update", `{"window": "01:00-02:30", "report": {"result": "upgraded", "from": "v0.50.1", "to": "v0.51.0"}}`)
	if r["window"] != "01:00-02:30" || !boolean(r["auto"]) || obj(r["last"])["to"] != "v0.51.0" {
		t.Fatalf("window and report: %v", r)
	}
	for _, bad := range []string{`{"window": "25:00-02:00"}`, `{"report": {"result": "maybe"}}`, `{"auto": "yes"}`} {
		if r := call("upgrade_update", bad); boolean(r["ok"]) {
			t.Fatalf("accepted %s", bad)
		}
	}
	// A member never reaches them.
	assertCode(t, app.Call(ctx, "upgrade_update", D{"auto": false}, person("alice", false)), "forbidden")
}
