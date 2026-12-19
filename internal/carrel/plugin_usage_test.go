package carrel

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyx-tw/carrel-plugins/sdk/pluginpb"
	"github.com/zyx-tw/carrel/plugins/backup"
	"github.com/zyx-tw/carrel/plugins/snapshot"
)

const jobSchema = `{"type":"object","properties":{"machine":{"type":"string"},"name":{"type":"string"}},"required":["machine","name"],"additionalProperties":false}`

// jobsPlugin is a contract 2 plugin: a job charges 4 GPU hours a month, a
// scratch area 10 GiB of storage it reports from outside the node.
func jobsPlugin(contract uint32) []PluginInfo {
	return []PluginInfo{{Name: "jobs", Version: "1.0.0", Contract: contract, Supported: true,
		Quota: []PluginQuota{{Name: "gpu_hours", DefaultLimit: 10, Unit: "h", Period: "month", PeriodTimeZone: "Asia/Taipei", Title: "GPU hours"},
			{Name: "scratch_gb", DefaultLimit: 50, Unit: "GiB"}},
		Objects: []PluginObjectKind{
			{Name: "job", Charges: []PluginCharge{{Dimension: "gpu_hours", Amount: 4}}},
			{Name: "scratch", Charges: []PluginCharge{{Dimension: "scratch_gb", Amount: 10}}}},
		Operations: []PluginOperation{
			{Name: "submit", Member: true, ObjectKind: "job", ObjectEffect: "create", ObjectParam: "name", Params: json.RawMessage(jobSchema)},
			{Name: "cancel", Member: true, ObjectKind: "job", ObjectEffect: "delete", ObjectParam: "name", Params: json.RawMessage(jobSchema)},
			{Name: "finish", Member: true, ObjectKind: "job", ObjectEffect: "use", ObjectParam: "name", Params: json.RawMessage(jobSchema)},
			{Name: "scratch-make", Member: true, ObjectKind: "scratch", ObjectEffect: "create", ObjectParam: "name", Params: json.RawMessage(jobSchema)},
		}}}
}

// usagePlugin answers usage calls from what the test set per reservation,
// echoing the key it was asked with unless key overrides it.
type usagePlugin struct {
	mu     sync.Mutex
	answer map[string]D
	key    map[string]string
	asked  [][]UsageQuery
}

func (u *usagePlugin) set(reservation string, amount D, final bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.answer[reservation] = D{"amount": amount, "final": final}
}

func (u *usagePlugin) setOutcome(reservation, outcome string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.answer[reservation]["outcome"] = outcome
}

func (u *usagePlugin) call(r D) any {
	u.mu.Lock()
	defer u.mu.Unlock()
	var qs []UsageQuery
	_ = json.Unmarshal(encoded(r["objects"]), &qs)
	u.asked = append(u.asked, qs)
	out := []any{}
	for _, q := range qs {
		a, ok := u.answer[q.Reservation]
		if !ok {
			continue
		}
		key := q.IdempotencyKey
		if k, ok := u.key[q.Reservation]; ok {
			key = k
		}
		out = append(out, merge(a, D{"reservation": q.Reservation, "idempotency_key": key}))
	}
	return D{"objects": out}
}

func withJobsPlugin(t *testing.T, contract uint32) (*Platform, *fakePlugins, *usagePlugin) {
	t.Helper()
	p, b := fixture(t)
	f := withPlugin(t, p, b)
	u := &usagePlugin{answer: map[string]D{}, key: map[string]string{}}
	b.call = func(r D, target string) (any, error) {
		if r["op"] == "inventory" {
			return baseInventory(), nil
		}
		if r["op"] == "plugin" && r["call"] == "usage" {
			return u.call(r), nil
		}
		return f.call(r, target)
	}
	reportPlugins(p, jobsPlugin(contract))
	runQueue(p)
	seedMachine(p, "web", 10100)
	return p, f, u
}

func setPeriodClock(t *testing.T, at string) {
	t.Helper()
	at0, err := time.Parse(time.RFC3339, at)
	if err != nil {
		t.Fatal(err)
	}
	periodClock = func() time.Time { return at0 }
	t.Cleanup(func() { periodClock = time.Now })
}

func refreshUsage(p *Platform) { p.execution(context.Background()).RefreshPluginUsage() }

func jobRow(p *Platform, kind, name string) (pluginObject, bool) {
	return rowOf[pluginObject](p.Store, pluginObjectRows, "jobs/"+kind+"/10100/"+name)
}

func succeeded(t *testing.T, r D) {
	t.Helper()
	if obj(r["operation"])["state"] != "succeeded" {
		t.Fatalf("not succeeded: %s", encoded(r))
	}
}

// A job is charged what it asked for, then what it reports: less gives the
// rest back, more charges it. A final report is the last one asked for.
func TestReportedUsageRefundsAndTopsUp(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	if used := num(quotaUsed(p, "gpu_hours")); used != 4 {
		t.Fatalf("admitted charge: %v", used)
	}
	u.set("jobs/job/10100/a", D{"gpu_hours": 1.5}, true)
	refreshUsage(p)
	if used := num(quotaUsed(p, "gpu_hours")); used != 1.5 {
		t.Fatalf("refund: %v", used)
	}
	row, _ := jobRow(p, "job", "a")
	if !row.Final || row.Charge["gpu_hours"] != 1.5 {
		t.Fatalf("record: %+v", row)
	}
	// Final: never asked again, and a later answer changes nothing.
	u.set("jobs/job/10100/a", D{"gpu_hours": 9}, true)
	asked := len(u.asked)
	refreshUsage(p)
	if len(u.asked) != asked || num(quotaUsed(p, "gpu_hours")) != 1.5 {
		t.Fatalf("a final job was asked again: %v", u.asked)
	}

	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "b", "wait_seconds": 5}))
	u.set("jobs/job/10100/b", D{"gpu_hours": 7, "scratch_gb": 99}, false)
	refreshUsage(p)
	if g, s := num(quotaUsed(p, "gpu_hours")), num(quotaUsed(p, "scratch_gb")); g != 8.5 || s != 0 {
		t.Fatalf("top-up: gpu %v, a dimension the kind does not charge %v", g, s)
	}
	// Over the limit now: the next job is refused.
	if r := member(p, "jobs_submit", D{"machine": "web", "name": "c", "wait_seconds": 5}); failure(r)["code"] != "quota_exceeded" {
		t.Fatalf("over the limit: %s", encoded(r))
	}
}

// A periodic charge stays after its job is deleted, and a new month starts
// from zero in the dimension's zone. A deleted job's late report still lands.
func TestPeriodicChargeOutlivesDeleteAndResets(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	succeeded(t, member(p, "jobs_cancel", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	if _, ok := jobRow(p, "job", "a"); ok {
		t.Fatal("the record outlived the delete")
	}
	if used := num(quotaUsed(p, "gpu_hours")); used != 4 {
		t.Fatalf("a delete gave the period charge back: %v", used)
	}
	q := member(p, "quota_get", D{})
	period := obj(obj(q["periods"])["gpu_hours"])
	if period["resets_at"] != "2026-12-31T16:00:00Z" || period["time_zone"] != "Asia/Taipei" {
		t.Fatalf("periods: %s", encoded(q["periods"]))
	}
	// The cancelled job ran 0.5 hours: its report reaches the period row.
	u.set("jobs/job/10100/a", D{"gpu_hours": 0.5}, true)
	refreshUsage(p)
	if used := num(quotaUsed(p, "gpu_hours")); used != 0.5 {
		t.Fatalf("late report: %v", used)
	}
	// 00:30 on 1 January in Taipei is still December in UTC.
	setPeriodClock(t, "2026-12-31T16:30:00Z")
	if used := num(quotaUsed(p, "gpu_hours")); used != 0 {
		t.Fatalf("a new month kept the old charge: %v", used)
	}
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "b", "wait_seconds": 5}))
	if used := num(quotaUsed(p, "gpu_hours")); used != 4 {
		t.Fatalf("new month: %v", used)
	}
}

// A create proved to have made nothing drops its period charge.
func TestRefusedCreateDropsPeriodCharge(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, f, _ := withJobsPlugin(t, 2)
	f.mu.Lock()
	f.fail = "plugin_refused"
	f.mu.Unlock()
	if r := member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}); obj(r["operation"])["state"] != "failed" {
		t.Fatalf("refused: %s", encoded(r))
	}
	if n := len(p.Store.Objects(pluginPeriodRows)); n != 0 || num(quotaUsed(p, "gpu_hours")) != 0 {
		t.Fatalf("a refused create kept %d period rows", n)
	}
}

// An external report over the limit refuses the next create of that
// dimension, and only of that one.
func TestExternalUsageOverLimitBlocksCreate(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_scratch-make", D{"machine": "web", "name": "s1", "wait_seconds": 5}))
	u.set("jobs/scratch/10100/s1", D{"scratch_gb": 60}, false)
	refreshUsage(p)
	if used := num(quotaUsed(p, "scratch_gb")); used != 60 {
		t.Fatalf("report: %v", used)
	}
	if r := member(p, "jobs_scratch-make", D{"machine": "web", "name": "s2", "wait_seconds": 5}); failure(r)["code"] != "quota_exceeded" {
		t.Fatalf("over the limit: %s", encoded(r))
	}
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	// A plugin that stops answering leaves the last report.
	u.mu.Lock()
	u.answer = map[string]D{}
	u.mu.Unlock()
	refreshUsage(p)
	if used := num(quotaUsed(p, "scratch_gb")); used != 60 {
		t.Fatalf("a silent plugin dropped the report: %v", used)
	}
}

// A report counts only under the key of the create that made the object,
// and only from the node of its machine.
func TestUsageReportsAreBoundToKeyAndNode(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	u.set("jobs/job/10100/a", D{"gpu_hours": 0}, true)
	u.key["jobs/job/10100/a"] = "another-run"
	refreshUsage(p)
	if used := num(quotaUsed(p, "gpu_hours")); used != 4 {
		t.Fatalf("a report under another key landed: %v", used)
	}
	row, _ := jobRow(p, "job", "a")
	e := p.execution(context.Background())
	e.applyUsage("jobs", "carrel02", []ObjectUsage{{UsageQuery: UsageQuery{Reservation: row.ID, IdempotencyKey: row.Run}, Amount: map[string]float64{"gpu_hours": 0}, Final: true}})
	if used := num(quotaUsed(p, "gpu_hours")); used != 4 {
		t.Fatalf("a report from another node landed: %v", used)
	}
	e.applyUsage("jobs", "carrel01", []ObjectUsage{{UsageQuery: UsageQuery{Reservation: row.ID, IdempotencyKey: row.Run}, Amount: map[string]float64{"gpu_hours": 2}, Final: true}})
	if used := num(quotaUsed(p, "gpu_hours")); used != 2 {
		t.Fatalf("the machine's node: %v", used)
	}
}

// A contract 1 plugin is never asked for usage, and its charges stay as
// declared.
func TestContractOnePluginIsNotAskedForUsage(t *testing.T) {
	p, _, u := withJobsPlugin(t, 1)
	succeeded(t, member(p, "jobs_scratch-make", D{"machine": "web", "name": "s1", "wait_seconds": 5}))
	refreshUsage(p)
	if len(u.asked) != 0 {
		t.Fatalf("asked a contract 1 plugin: %v", u.asked)
	}
}

func TestCheckPluginsPeriods(t *testing.T) {
	for _, c := range []struct {
		q  PluginQuota
		ok bool
	}{
		{PluginQuota{Name: "h", Period: "month"}, true},
		{PluginQuota{Name: "h", Period: "month", PeriodTimeZone: "Asia/Taipei"}, true},
		{PluginQuota{Name: "h", Period: "week"}, false},
		{PluginQuota{Name: "h", Period: "month", PeriodTimeZone: "Mars/Base"}, false},
		{PluginQuota{Name: "h", Period: "month", PeriodTimeZone: "Local"}, false},
		{PluginQuota{Name: "h", PeriodTimeZone: "UTC"}, false},
		{PluginQuota{Name: "h", Period: "month", Measured: true}, false},
	} {
		msg := CheckPlugins([]PluginInfo{{Name: "p", Contract: 2, Quota: []PluginQuota{c.q}}})
		if (msg == "") != c.ok {
			t.Errorf("%+v: %q", c.q, msg)
		}
	}
}

// A dimension without a period keeps the operation spec a contract 1 agent
// computes: the new fields are left out of the digest's JSON.
func TestPeriodFieldsKeepTheContractOneSpec(t *testing.T) {
	pl := copyPlugin()[0]
	if b := string(encoded(pl.Quota)); b != `[{"default_limit":2,"name":"copies"},{"default_limit":100,"name":"copy_gb","unit":"GiB"}]` {
		t.Fatalf("contract 1 quota encodes as %s", b)
	}
}

// An object operation of a contract 2 plugin asks its node for usage when it
// ends, so a finished job is charged what it used at once.
func TestAnObjectOperationRefreshesUsage(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	u.set("jobs/job/10100/a", D{"gpu_hours": 2}, true)
	succeeded(t, member(p, "jobs_finish", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	if used := num(quotaUsed(p, "gpu_hours")); used != 2 {
		t.Fatalf("after finish: %v", used)
	}
}

// finalEvents are the plugin.object.final events written so far.
func finalEvents(p *Platform) []D {
	out := []D{}
	for _, r := range p.Store.Rows("SELECT data FROM events WHERE type='plugin.object.final' ORDER BY id") {
		var d D
		_ = json.Unmarshal([]byte(str(r["data"])), &d)
		out = append(out, d)
	}
	return out
}

// An object's first final report tells its tenant once (#1700); a report
// that is not final, a repeat and a deleted object tell nothing.
func TestFinalReportEmitsOneEvent(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	u.set("jobs/job/10100/a", D{"gpu_hours": 1}, false)
	refreshUsage(p)
	if ev := finalEvents(p); len(ev) != 0 {
		t.Fatalf("a running job told the tenant: %v", ev)
	}
	u.set("jobs/job/10100/a", D{"gpu_hours": 1.5}, true)
	u.setOutcome("jobs/job/10100/a", "failed")
	refreshUsage(p)
	refreshUsage(p)
	ev := finalEvents(p)
	if len(ev) != 1 {
		t.Fatalf("want 1 event, got %v", ev)
	}
	want := D{"plugin": "jobs", "kind": "job", "name": "a", "machine": "web", "outcome": "failed", "usage": D{"gpu_hours": 1.5}}
	if string(encoded(ev[0])) != string(encoded(want)) {
		t.Fatalf("event %s, want %s", encoded(ev[0]), encoded(want))
	}

	// A job deleted before it ended tells nothing when it ends.
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "b", "wait_seconds": 5}))
	succeeded(t, member(p, "jobs_cancel", D{"machine": "web", "name": "b", "wait_seconds": 5}))
	u.set("jobs/job/10100/b", D{"gpu_hours": 2}, true)
	refreshUsage(p)
	if ev := finalEvents(p); len(ev) != 1 {
		t.Fatalf("a deleted job told the tenant: %v", ev)
	}
}

// An outcome outside the list fails the report; one without final is dropped.
func TestCheckObjectUsageOutcome(t *testing.T) {
	q := UsageQuery{Reservation: "r", IdempotencyKey: "k"}
	if _, ok := CheckObjectUsage(q, nil, true, "exploded"); ok {
		t.Fatal("an unknown outcome was kept")
	}
	if u, ok := CheckObjectUsage(q, nil, false, "succeeded"); !ok || u.Outcome != "" {
		t.Fatalf("an outcome without final: %+v %v", u, ok)
	}
	if u, ok := CheckObjectUsage(q, nil, true, "cancelled"); !ok || u.Outcome != "cancelled" {
		t.Fatalf("final outcome: %+v %v", u, ok)
	}
}

// plugin_object_list shows a member each object with the fields its plugin
// last reported and, once final, its outcome. Bad fields drop, the usage stays.
func TestPluginObjectListShowsReportedFields(t *testing.T) {
	setPeriodClock(t, "2026-12-15T04:00:00Z")
	p, _, u := withJobsPlugin(t, 2)
	succeeded(t, member(p, "jobs_submit", D{"machine": "web", "name": "a", "wait_seconds": 5}))
	u.set("jobs/job/10100/a", D{"gpu_hours": 1}, false)
	u.mu.Lock()
	u.answer["jobs/job/10100/a"]["fields"] = D{"status": "queued", "estimated_start": "2030-01-02T03:04:05"}
	u.mu.Unlock()
	refreshUsage(p)
	list := func() D {
		objs := dicts(member(p, "plugin_object_list", D{})["objects"])
		if len(objs) != 1 {
			t.Fatalf("objects: %v", objs)
		}
		return objs[0]
	}
	o := list()
	if f := obj(o["fields"]); f["status"] != "queued" || f["estimated_start"] != "2030-01-02T03:04:05" || o["machine"] != "web" || o["created_at"] == nil {
		t.Fatalf("object %v", o)
	}
	u.set("jobs/job/10100/a", D{"gpu_hours": 0.5}, true)
	u.setOutcome("jobs/job/10100/a", "succeeded")
	u.mu.Lock()
	u.answer["jobs/job/10100/a"]["fields"] = D{"status": "done", "Bad Key": "x"}
	u.mu.Unlock()
	refreshUsage(p)
	o = list()
	if o["outcome"] != "succeeded" || num(obj(o["usage"])["gpu_hours"]) != 0.5 || obj(o["fields"])["status"] != "queued" {
		t.Fatalf("final object %v", o)
	}
}

func TestCheckObjectFields(t *testing.T) {
	long := strings.Repeat("x", 201)
	for _, bad := range []map[string]string{{"Status": "a"}, {"a": long}, {"a": "line\nbreak"}, {"a": "\xff"},
		{"a": "", "b": "", "c": "", "d": "", "e": "", "f": "", "g": "", "h": "", "i": ""}} {
		if CheckObjectFields(bad) != nil {
			t.Errorf("kept %v", bad)
		}
	}
	if f := CheckObjectFields(map[string]string{"status": "queued", "results": "results/a/"}); len(f) != 2 {
		t.Errorf("dropped good fields: %v", f)
	}
}

// quota_get gives the titles plugins declare for their dimensions.
func TestQuotaTitles(t *testing.T) {
	p, _, _ := withJobsPlugin(t, 2)
	q := member(p, "quota_get", D{})
	if titles := obj(q["titles"]); titles["gpu_hours"] != "GPU hours" || titles["scratch_gb"] != nil {
		t.Fatalf("titles %v", q["titles"])
	}
	if CheckQuotaTitle(" 暫存空間 ") != "暫存空間" || CheckQuotaTitle(strings.Repeat("x", 41)) != "" || CheckQuotaTitle("a\nb") != "" {
		t.Fatal("CheckQuotaTitle")
	}
	// carrel's own plugins declare theirs, as any plugin does (#2040).
	for _, d := range []*pluginpb.DescribeResponse{snapshot.Describe(), backup.Describe()} {
		for _, q := range d.Quota {
			if !goodQuotaTitle.MatchString(q.Title) || unitAtEnd.MatchString(q.Title) {
				t.Errorf("%s %s: %q", d.Name, q.Name, q.Title)
			}
		}
	}
}

// A title is English text, and the value beside it shows the unit (#1733).
// TestQuotaTitles in plugins/hpc holds its titles to the same.
var (
	goodQuotaTitle = regexp.MustCompile(`^[A-Z][ -~]*$`)
	unitAtEnd      = regexp.MustCompile(`(?i)[ _(](gb|gib|mb|mib|h|vcpu)\)?$`)
)
