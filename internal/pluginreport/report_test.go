package pluginreport

import (
	"encoding/json"
	"testing"
)

// The operation digest leaves out schedule and per_site (#2041): an agent and
// a control plane of which only one knows the fields still agree, so a
// rollback of either does not stop a plugin's operations.
func TestOperationSpecLeavesOutScheduleAndPerSite(t *testing.T) {
	op := Operation{Name: "run", Member: true, Params: json.RawMessage(`{"type":"object"}`), ObjectKind: "schedule", ObjectEffect: "use", ObjectParam: "schedule"}
	older := Info{Name: "backup", Quota: []Quota{{Name: "backups_gb", DefaultLimit: 200, Unit: "GiB"}},
		Objects: []ObjectKind{{Name: "schedule", Charges: []Charge{{Dimension: "backups_gb", Amount: 7, Per: "disk_gb"}}}}, Operations: []Operation{op}}
	newer := older
	newer.Quota = []Quota{{Name: "backups_gb", DefaultLimit: 200, Unit: "GiB", PerSite: true}}
	newer.Objects = []ObjectKind{{Name: "schedule", Charges: older.Objects[0].Charges, Schedule: &Schedule{Operation: "run", IntervalHours: 24}}}
	if a, b := OperationSpec(older, op), OperationSpec(newer, op); a == "" || a != b {
		t.Fatalf("digests differ: %s and %s", a, b)
	}
	if !newer.Quota[0].PerSite || newer.Objects[0].Schedule == nil {
		t.Fatal("the digest changed the report")
	}
	changed := newer
	changed.Quota = []Quota{{Name: "backups_gb", DefaultLimit: 100, Unit: "GiB", PerSite: true}}
	if OperationSpec(changed, op) == OperationSpec(newer, op) {
		t.Fatal("a changed limit must still change the digest")
	}
}
