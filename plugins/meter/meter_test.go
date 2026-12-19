package meter

import (
	"context"
	"testing"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
	"github.com/zyx-tw/carrel/internal/carrel"
)

// The declaration passes the agent's checks, and a job reports what it used
// under the key of the create that made it, once it says so.
func TestAJobReportsWhatItUsed(t *testing.T) {
	t.Setenv("STATE_DIRECTORY", t.TempDir())
	s := NewServer("Asia/Taipei")
	ctx := context.Background()
	d, _ := s.Describe(ctx, nil)
	info := carrel.PluginInfo{Name: d.Name, Contract: d.Contract}
	for _, q := range d.Quota {
		info.Quota = append(info.Quota, carrel.PluginQuota{Name: q.Name, DefaultLimit: q.DefaultLimit, Unit: q.Unit, Period: q.Period, PeriodTimeZone: q.PeriodTimeZone})
	}
	if msg := carrel.CheckPlugins([]carrel.PluginInfo{info}); msg != "" {
		t.Fatal(msg)
	}
	start := func(key, op, params string) {
		t.Helper()
		if o, err := s.StartOperation(ctx, &pluginpb.StartRequest{IdempotencyKey: key, Operation: op, Params: params, Reservation: "meter/job/10100/a"}); err != nil || o.State != "succeeded" {
			t.Fatalf("%s: %v %v", op, o, err)
		}
	}
	ask := &pluginpb.UsageRequest{Objects: []*pluginpb.UsageQuery{{Reservation: "meter/job/10100/a", IdempotencyKey: "op1-1"}}}
	start("op1-1", "job-start", `{"machine":"10100","name":"a"}`)
	if r, _ := s.ReportUsage(ctx, ask); len(r.Objects) != 0 {
		t.Fatalf("a running job reported: %v", r)
	}
	start("op2-1", "job-finish", `{"machine":"10100","name":"a","used_hours":1.5}`)
	r, _ := s.ReportUsage(ctx, ask)
	if len(r.Objects) != 1 || r.Objects[0].Amount["gpu_hours"] != 1.5 || !r.Objects[0].Final {
		t.Fatalf("finished: %v", r)
	}
	ask.Objects[0].IdempotencyKey = "op9-1"
	if r, _ := s.ReportUsage(ctx, ask); len(r.Objects) != 0 {
		t.Fatalf("another create's key got an answer: %v", r)
	}
}
