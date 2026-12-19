package carrel

import (
	"encoding/json"
	"testing"
)

// The plugin report is a wire format: agents and the control plane of
// different versions exchange it, and the control plane compares the
// operation digest the agent computes with its own. These values were taken
// before the report moved out of this package (#2039) and must not change.

func goldenPlugin() PluginInfo {
	return PluginInfo{
		Name: "snapshot", Version: "0.4.0", Contract: 2, Supported: true,
		Operations: []PluginOperation{
			{Name: "snapshot-create", Description: "Take a snapshot", Params: json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string"}},"required":["machine","name"]}`),
				Member: true, Idempotent: true, Toolset: "machines", DryRun: true,
				ObjectKind: "snapshot", ObjectEffect: "create", ObjectParam: "name", MaxSeconds: 600},
			{Name: "snapshot-rollback", Params: json.RawMessage(`{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`),
				Destructive: true, Confirm: true, ObjectKind: "snapshot", ObjectEffect: "use", ObjectParam: "name", Stopped: true, Rewinds: true},
			{Name: "snapshot-list", Params: json.RawMessage(`{"type":"object"}`), ReadOnly: true,
				Output: &ActionOutput{List: "snapshots", Columns: []string{"name", "created"}}},
		},
		Quota: []PluginQuota{{Name: "snapshots", DefaultLimit: 10, Unit: "count", Title: "Snapshots"},
			{Name: "snap_gb", DefaultLimit: 100.5, Unit: "GB", Measured: true},
			{Name: "runs", DefaultLimit: 5, Period: "month", PeriodTimeZone: "Asia/Taipei"}},
		Objects: []PluginObjectKind{{Name: "snapshot", Disk: true, Holds: []string{"freeze", "delete"},
			Charges: []PluginCharge{{Dimension: "snapshots", Amount: 1}, {Dimension: "snap_gb", Amount: 1, Per: "disk_gb"}}}},
	}
}

func goldenBad() []PluginInfo {
	return []PluginInfo{
		{Name: "Bad"},
		{Name: "p", Quota: []PluginQuota{{Name: "x", DefaultLimit: -1}}},
		{Name: "p", Quota: []PluginQuota{{Name: "x", Period: "week"}}},
		{Name: "p", Quota: []PluginQuota{{Name: "x", Period: "month", PeriodTimeZone: "Local"}}},
		{Name: "p", Objects: []PluginObjectKind{{Name: "k", Holds: []string{"a", "b", "c", "d", "e", "f"}}}},
		{Name: "p", Operations: []PluginOperation{{Name: "o", Toolset: "Bad"}}},
		{Name: "p", Operations: []PluginOperation{{Name: "o", Params: json.RawMessage(`[1]`)}}},
	}
}

func TestPluginReportGolden(t *testing.T) {
	pl := goldenPlugin()
	b, _ := json.Marshal(pl)
	if string(b) != goldenJSON {
		t.Errorf("report JSON changed:\n%s", b)
	}
	want := []string{"0eb9943ebcfba8749fb362e721446212b1a3d1b891bdc360039f264f9cbc35fc",
		"3645a11de941b21f06462999e7c8792a12da4aca97c287c14d553be8230076a2", ""}
	for i, op := range pl.Operations {
		if got := PluginOperationSpec(pl, op); got != want[i] {
			t.Errorf("spec of %s = %q, want %q", op.Name, got, want[i])
		}
	}
	if msg := CheckPlugins([]PluginInfo{pl}); msg != "" {
		t.Errorf("CheckPlugins(golden) = %q", msg)
	}
	bad := []string{
		`Plugin name "Bad" is not a unique name of a-z, 0-9 and -`,
		`Plugin p quota dimension "x" needs a name of a-z, 0-9 and _, a finite limit of 0 or more and a short unit`,
		`Plugin p quota dimension x: period must be empty or month, not "week"`,
		`Plugin p quota dimension x: period_time_zone "Local" is not an IANA zone such as UTC or Asia/Taipei`,
		`Plugin p object kind "k" needs a name of a-z, 0-9 and - and at most 8 charges`,
		`Plugin p operation o names toolset "Bad", not of a-z, 0-9 and -`,
		`Plugin p operation "o" needs a name of a-z, 0-9 and - and a JSON object schema`,
	}
	for i, c := range goldenBad() {
		if got := CheckPlugins([]PluginInfo{c}); got != bad[i] {
			t.Errorf("CheckPlugins(bad %d) = %q, want %q", i, got, bad[i])
		}
	}
	u, ok := CheckObjectUsage(UsageQuery{Reservation: "r1", IdempotencyKey: "k1"}, map[string]float64{"snap_gb": 1.234}, true, "succeeded")
	ub, _ := json.Marshal(u)
	if !ok || string(ub) != `{"reservation":"r1","idempotency_key":"k1","amount":{"snap_gb":1.23},"final":true,"outcome":"succeeded"}` {
		t.Errorf("CheckObjectUsage = %s %v", ub, ok)
	}
}

const goldenJSON = `{"name":"snapshot","version":"0.4.0","contract":2,"operations":[{"name":"snapshot-create","description":"Take a snapshot","params_schema":{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string"}},"required":["machine","name"]},"member":true,"idempotent":true,"toolset":"machines","dry_run":true,"object_kind":"snapshot","object_effect":"create","object_param":"name","max_seconds":600},{"name":"snapshot-rollback","params_schema":{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]},"destructive":true,"object_kind":"snapshot","object_effect":"use","object_param":"name","stopped":true,"rewinds":true,"confirm":true},{"name":"snapshot-list","params_schema":{"type":"object"},"read_only":true,"output":{"list":"snapshots","columns":["name","created"]}}],"quota":[{"name":"snapshots","default_limit":10,"unit":"count","title":"Snapshots"},{"name":"snap_gb","default_limit":100.5,"unit":"GB","measured":true},{"name":"runs","default_limit":5,"period":"month","period_time_zone":"Asia/Taipei"}],"objects":[{"name":"snapshot","charges":[{"dimension":"snapshots","amount":1},{"dimension":"snap_gb","amount":1,"per":"disk_gb"}],"holds":["freeze","delete"],"disk":true}],"supported":true}`
