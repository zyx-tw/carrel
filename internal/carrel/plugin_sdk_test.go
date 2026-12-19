package carrel

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/zyx-tw/carrel-plugins/sdk/contract"
	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
	"google.golang.org/protobuf/proto"

	"github.com/zyx-tw/carrel/plugins/backup"
	"github.com/zyx-tw/carrel/plugins/hpc"
	"github.com/zyx-tw/carrel/plugins/meter"
	"github.com/zyx-tw/carrel/plugins/snapshot"
	"github.com/zyx-tw/carrel/plugins/tag"
)

// pluginInfoOf is a Describe as an agent reports it.
func pluginInfoOf(d *pluginpb.DescribeResponse) PluginInfo {
	pl := PluginInfo{Name: d.Name, Version: d.Version, Contract: d.Contract, Supported: true}
	for _, op := range d.Operations {
		pl.Operations = append(pl.Operations, PluginOperation{Name: op.Name, Description: op.Description, Params: json.RawMessage(op.ParamsSchema),
			Member: op.Member, ReadOnly: op.ReadOnly, Destructive: op.Destructive, Idempotent: op.Idempotent, Toolset: op.Toolset, DryRun: op.DryRun,
			ObjectKind: op.ObjectKind, ObjectEffect: op.ObjectEffect, ObjectParam: op.ObjectParam, Stopped: op.Stopped, Rewinds: op.Rewinds, Confirm: op.Confirm,
			Output: &ActionOutput{List: op.OutputList, Columns: op.OutputColumns}})
	}
	for _, q := range d.Quota {
		pl.Quota = append(pl.Quota, PluginQuota{Name: q.Name, DefaultLimit: q.DefaultLimit, Unit: q.Unit, Measured: q.Measured,
			Period: q.Period, PeriodTimeZone: q.PeriodTimeZone, Title: CheckQuotaTitle(q.Title), PerSite: q.PerSite})
	}
	for _, k := range d.Objects {
		kind := PluginObjectKind{Name: k.Name, Disk: k.Disk, Holds: k.Holds, Gone: k.Gone}
		if sc := k.Schedule; sc != nil {
			kind.Schedule = &PluginSchedule{Operation: sc.Operation, IntervalHours: sc.IntervalHours}
		}
		for _, c := range k.Charges {
			kind.Charges = append(kind.Charges, PluginCharge{Dimension: c.Dimension, Amount: c.Amount, Per: c.Per})
		}
		pl.Objects = append(pl.Objects, kind)
	}
	return pl
}

// carrelAccepts says whether the control plane takes every operation of d as
// a tool.
func carrelAccepts(t *testing.T, d *pluginpb.DescribeResponse) (bool, string) {
	pl := pluginInfoOf(d)
	if msg := CheckPlugins([]PluginInfo{pl}); msg != "" {
		return false, msg
	}
	p, b := fixture(t)
	withPlugin(t, p, b)
	reportPlugins(p, []PluginInfo{pl})
	tools, left := p.pluginRegistry()
	for _, op := range pl.Operations {
		name := pluginToolName(pl.Name, op.Name)
		if tools[name] == nil {
			return false, left[name]
		}
	}
	return true, ""
}

// The SDK's contract.Check, which plugin authors run in their own tests,
// accepts what the control plane accepts and refuses what it refuses: the
// official plugins, and each of them with one rule broken.
func TestTheSDKContractCheckAgreesWithCarrel(t *testing.T) {
	ctx := context.Background()
	official := []*pluginpb.DescribeResponse{tag.Describe(), snapshot.Describe(), backup.Describe()}
	for _, s := range []pluginpb.PluginServer{hpc.NewServer(t.TempDir(), hpc.Config{}), meter.NewServer("")} {
		d, err := s.Describe(ctx, &pluginpb.DescribeRequest{})
		if err != nil {
			t.Fatal(err)
		}
		official = append(official, d)
	}
	broken := map[string]func(*pluginpb.DescribeResponse){
		"envelope parameter": func(d *pluginpb.DescribeResponse) {
			d.Operations[0].ParamsSchema = `{"type":"object","properties":{"machine":{"type":"string"},"tenant":{"type":"string"}},"required":["machine"]}`
		},
		"no object schema": func(d *pluginpb.DescribeResponse) { d.Operations[0].ParamsSchema = `{"type":"string"}` },
		"outside ref": func(d *pluginpb.DescribeResponse) {
			d.Operations[0].ParamsSchema = `{"type":"object","properties":{"machine":{"$ref":"https://example.org/s.json"}},"required":["machine"]}`
		},
		"member without machine": func(d *pluginpb.DescribeResponse) {
			d.Operations[0].Member = true
			d.Operations[0].ParamsSchema = `{"type":"object","properties":{"x":{"type":"string"}}}`
		},
		"rewinds without stopped": func(d *pluginpb.DescribeResponse) {
			d.Operations[0].Rewinds, d.Operations[0].Stopped = true, false
		},
		"carrel's dimension": func(d *pluginpb.DescribeResponse) {
			d.Quota = append(d.Quota, &pluginpb.QuotaDimension{Name: "vcpu", DefaultLimit: 1})
			d.Objects = append(d.Objects, &pluginpb.ObjectKind{Name: "thing", Charges: []*pluginpb.Charge{{Dimension: "vcpu", Amount: 1}}})
			d.Operations[0].ObjectKind, d.Operations[0].ObjectEffect, d.Operations[0].ObjectParam = "thing", "list", ""
			d.Operations[0].ReadOnly, d.Operations[0].Stopped, d.Operations[0].Rewinds = true, false, false
			d.Operations[0].ParamsSchema = `{"type":"object","properties":{"machine":{"type":"string"}},"required":["machine"]}`
		},
		"unknown kind": func(d *pluginpb.DescribeResponse) {
			d.Operations[0].ObjectKind, d.Operations[0].ObjectEffect, d.Operations[0].ObjectParam = "nothing", "use", "x"
		},
		"bad name": func(d *pluginpb.DescribeResponse) { d.Operations[0].Name = "Add" },
	}
	for _, d := range official {
		if errs := contract.Check(d); len(errs) > 0 {
			t.Errorf("%s: the SDK refuses an official plugin: %v", d.Name, errs)
		}
		if ok, why := carrelAccepts(t, d); !ok {
			t.Errorf("%s: carrel refuses an official plugin: %s", d.Name, why)
		}
		for name, breakIt := range broken {
			b := proto.Clone(d).(*pluginpb.DescribeResponse)
			breakIt(b)
			sdk := len(contract.Check(b)) == 0
			core, why := carrelAccepts(t, b)
			if core {
				t.Errorf("%s with %s: carrel accepts it, so the case tests nothing", d.Name, name)
			}
			if sdk != core {
				t.Errorf("%s with %s: the SDK accepts %v (%v), carrel accepts %v (%s)", d.Name, name, sdk, contract.Check(b), core, why)
			}
		}
	}
}

// The schedule rules (#2041) agree too: the backup plugin with its schedule
// broken in each way is refused by both.
func TestTheSDKAndCarrelAgreeOnSchedules(t *testing.T) {
	broken := map[string]func(*pluginpb.DescribeResponse){
		"no interval":       func(d *pluginpb.DescribeResponse) { d.Objects[0].Schedule.IntervalHours = 0 },
		"too long":          func(d *pluginpb.DescribeResponse) { d.Objects[0].Schedule.IntervalHours = 721 },
		"unknown operation": func(d *pluginpb.DescribeResponse) { d.Objects[0].Schedule.Operation = "poke" },
		"a delete":          func(d *pluginpb.DescribeResponse) { d.Objects[0].Schedule.Operation = "disable" },
		"two kinds": func(d *pluginpb.DescribeResponse) {
			d.Objects = append(d.Objects, &pluginpb.ObjectKind{Name: "copy", Schedule: &pluginpb.Schedule{Operation: "run", IntervalHours: 1}})
		},
	}
	for name, breakIt := range broken {
		b := backup.Describe()
		breakIt(b)
		sdk := len(contract.Check(b)) == 0
		core, why := carrelAccepts(t, b)
		if sdk || core {
			t.Errorf("%s: the SDK accepts %v, carrel accepts %v (%s)", name, sdk, core, why)
		}
	}
}
