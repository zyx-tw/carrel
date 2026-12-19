package carrel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// groupSite is a site with Carrel accounts and one node: an admin, the group
// class of n people with their tenants, and a call as the admin.
type groupSite struct {
	t     *testing.T
	p     *Platform
	b     *fakeBackend
	admin D
	// quiet stops the guests answering.
	quiet atomic.Bool
}

func newGroupSite(t *testing.T, people int) *groupSite {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	if err := PrepareStore(s); err != nil {
		t.Fatal(err)
	}
	rememberSnapshotPlugin(s)
	zone := specialZone
	b := &fakeBackend{inventory: baseInventory()}
	p := NewPlatform(s, b, Config{Origin: "https://carrel.test", Domain: "test", NoGateway: true, GuestPollInterval: 1, GuestReadyTimeout: 3,
		PublicAddress: "158.101.60.184", Nodes: []NodeConfig{{Name: "carrel01", Target: "carrel-node"}}}.WithDefaults())
	p.sshProbe = func(context.Context, D) bool { return true }
	restoreAfterClose(t, p, func() { specialZone = zone; s.DB.Close() })
	_, err = InviteAccount(s, p.Config, "alice", true)
	must(err)
	alice := accountByName(s, "alice")
	g := &groupSite{t: t, p: p, b: b, admin: D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}}
	g.ok(g.call("group_create", D{"group": "class"}))
	if people > 0 {
		g.ok(g.call("account_import", D{"accounts": peopleRows(people), "group": "class"}))
	}
	runQueue(p)
	g.answerGuests()
	return g
}

func (g *groupSite) call(tool string, args D) D {
	return NewApp(g.p, nil).Call(context.Background(), tool, args, g.admin)
}

func (g *groupSite) as(username, tool string, args D) D {
	acct := accountByName(g.p.Store, username)
	return NewApp(g.p, nil).Call(context.Background(), tool, args, D{"sub": acct["sub"], "username": username, "admin": false, "projects": []string{}})
}

func (g *groupSite) ok(r D) D {
	g.t.Helper()
	if !boolean(r["ok"]) {
		g.t.Fatalf("unexpected failure: %s", encoded(r))
	}
	return r
}

// saveKey saves a fresh key in a person's tenant and returns it.
func (g *groupSite) saveKey(username string) string {
	g.t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	key, err := ssh.NewPublicKey(pub)
	must(err)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	g.ok(g.as(username, "ssh_key_create", D{"key": line}))
	return line
}

// answerGuests reports every new VM as booted, as its guest would.
func (g *groupSite) answerGuests() {
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		answered := map[string]bool{}
		for ctx.Err() == nil {
			if g.quiet.Load() {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			for _, op := range g.p.Store.ActiveOperations() {
				if op["phase"] != "waiting_for_guest" {
					continue
				}
				for _, m := range g.p.Store.Objects("machines", integer(op["tenant_n"])) {
					key := str(op["id"]) + "/" + str(m["vmid"])
					if m["state"] == "initializing" && !answered[key] {
						answered[key] = true
						g.p.Store.Put("guest_reports", m["vmid"], integer(m["tenant_n"]), D{"vmid": m["vmid"], "boot_id": "boot", "reported_at": now(), "initialization_status": "complete", "application_status": "not_checked", "interfaces": []D{}})
						g.p.notifyReport(integer(m["vmid"]))
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	g.t.Cleanup(func() { stop(); <-done })
}

// finish waits for an operation to end and returns it.
func (g *groupSite) finish(id string) D {
	g.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if op := g.p.Store.Get("operations", id); contains(terminal, op["state"]) {
			return op
		}
		time.Sleep(10 * time.Millisecond)
	}
	g.t.Fatalf("job did not end: %s", encoded(g.p.Store.Get("operations", id)))
	return nil
}

func (g *groupSite) tenantOf(username string) D {
	return g.p.Store.Tenant("user:" + str(accountByName(g.p.Store, username)["sub"]))
}

func rowsBy(rows []D) map[string]D {
	out := map[string]D{}
	for _, r := range rows {
		out[str(r["username"])] = r
	}
	return out
}

var labSpec = D{"name": "lab", "size": "tiny"}

// The done test of #1860 in a unit: one call makes the same machine for the
// members of a group, each in their own tenant with their own key, the people
// it cannot serve are named with the reason, and a rerun changes nothing.
func TestGroupMachinesCreateForEveryMember(t *testing.T) {
	g := newGroupSite(t, 10)
	keys := map[string]string{}
	for i := range 9 {
		name := fmt.Sprintf("p%02d", i)
		keys[name] = g.saveKey(name)
	}
	// p08 has a machine of that name of their own; p09 saved no key.
	own := g.as("p08", "machine_create", D{"name": "lab", "size": "tiny"})
	g.ok(own)
	g.finish(str(obj(own["operation"])["id"]))

	plan := g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec, "dry_run": true}))
	rows := rowsBy(dicts(plan["members"]))
	if len(rows) != 10 || rows["p00"]["action"] != "create" || rows["p08"]["code"] != "name_taken" || rows["p09"]["code"] != "no_ssh_key" {
		t.Fatalf("plan: %s", encoded(plan))
	}
	if counts := obj(plan["counts"]); integer(counts["create"]) != 8 || integer(counts["refused"]) != 2 {
		t.Fatalf("counts: %v", counts)
	}
	if obj(plan["total"])["machines"] != 8.0 {
		t.Fatalf("total: %v", plan["total"])
	}
	if n := len(g.p.Store.Objects("machines", integer(g.tenantOf("p00")["n"]))); n != 0 {
		t.Fatal("a dry run made a machine")
	}

	r := g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec}))
	job := g.finish(str(obj(r["operation"])["id"]))
	if job["state"] != "succeeded" {
		t.Fatalf("job: %s", encoded(job))
	}
	done := rowsBy(dicts(obj(job["progress"])["members"]))
	for i := range 8 {
		name := fmt.Sprintf("p%02d", i)
		if done[name]["state"] != "succeeded" {
			t.Fatalf("%s: %v", name, done[name])
		}
		ms := g.p.Store.Objects("machines", integer(g.tenantOf(name)["n"]))
		if len(ms) != 1 {
			t.Fatalf("%s has %d machines", name, len(ms))
		}
		m := ms[0]
		by := obj(m["created_by"])
		if by["username"] != "alice" || by["tool"] != groupMachinesTool || by["group"] != "class" {
			t.Fatalf("creator mark: %v", m["created_by"])
		}
		if got := arr(m["ssh_keys"]); len(got) != 1 || got[0] != keys[name] {
			t.Fatalf("%s's machine has keys %v", name, got)
		}
	}
	if done["p08"]["code"] != "name_taken" || done["p09"]["code"] != "no_ssh_key" {
		t.Fatalf("refusals: %v %v", done["p08"], done["p09"])
	}
	// The member sees their machine, made by the admin, and the audit entry.
	got := g.ok(g.as("p03", "machine_get", D{"machine": "lab"}))
	if obj(dicts(got["machines"])[0]["created_by"])["username"] != "alice" {
		t.Fatalf("machine_get: %s", encoded(got))
	}
	audit := dicts(g.ok(g.as("p03", "audit_list", D{}))["entries"])
	if find(audit, func(e D) bool { return e["tool"] == groupMachinesTool && e["actor"] == g.admin["sub"] }) == nil {
		t.Fatalf("the member does not see the admin's entry: %v", audit)
	}
	if n := integer(g.p.Store.Rows("SELECT count(*) AS n FROM audit WHERE tool=? AND json_extract(args,'$.for') IS NOT NULL", groupMachinesTool)[0]["n"]); n != 8 {
		t.Fatalf("%d audit entries for 8 machines", n)
	}

	// A rerun changes nothing.
	again := g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec, "dry_run": true}))
	if counts := obj(again["counts"]); integer(counts["exists"]) != 8 || integer(counts["create"]) != 0 {
		t.Fatalf("rerun plan: %v", counts)
	}
	before := len(g.p.Store.Objects("operations"))
	rerun := g.finish(str(obj(g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec}))["operation"])["id"]))
	if rerun["state"] != "succeeded" || len(g.p.Store.Objects("operations")) != before+1 {
		t.Fatalf("rerun: %s", encoded(rerun))
	}

	// p09 saves a key; the same call makes theirs only.
	g.saveKey("p09")
	third := g.finish(str(obj(g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec}))["operation"])["id"]))
	if c := obj(obj(third["progress"])["counts"]); integer(c["succeeded"]) != 1 || integer(c["exists"]) != 8 {
		t.Fatalf("third run: %v", c)
	}

	// The machine is the member's: they delete it like any of theirs.
	del := g.as("p01", "machine_delete", D{"machine": "lab", "confirm": "lab"})
	g.ok(del)
}

// The admin's own key goes on only when asked for, and the audit says so.
func TestGroupMachinesAdminKeysAreExplicit(t *testing.T) {
	g := newGroupSite(t, 2)
	member := g.saveKey("p00")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, _ := ssh.NewPublicKey(pub)
	adminKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	r := g.ok(g.call("group_machines_create", D{"accounts": []any{"p00"}, "spec": labSpec, "admin_ssh_keys": []any{adminKey}}))
	g.finish(str(obj(r["operation"])["id"]))
	m := g.p.Store.Objects("machines", integer(g.tenantOf("p00")["n"]))[0]
	if got := arr(m["ssh_keys"]); len(got) != 2 || got[0] != member || got[1] != adminKey {
		t.Fatalf("keys: %v", got)
	}
	entry := g.p.Store.Rows("SELECT args FROM audit WHERE tool=? AND json_extract(args,'$.for') IS NOT NULL", groupMachinesTool)
	if len(entry) != 1 || !strings.Contains(str(entry[0]["args"]), `"admin_ssh_keys":1`) {
		t.Fatalf("audit: %v", entry)
	}
	// The entry carries the whole spec the admin chose, and no keys.
	spec := g.p.Store.Rows("SELECT json_extract(args,'$.spec.size') AS size, json_type(args,'$.spec.ssh_keys') AS keys FROM audit WHERE tool=? AND json_extract(args,'$.for') IS NOT NULL", groupMachinesTool)[0]
	if spec["size"] != labSpec["size"] || spec["keys"] != nil {
		t.Fatalf("audit spec: %v", entry[0]["args"])
	}
}

// The spec check itself refuses what runs in the guest, past the schema.
func TestGroupMachineSpecRefusesGuestCode(t *testing.T) {
	for _, k := range []string{"packages", "runcmd", "health_checks"} {
		problem := attempt(func() { groupMachineSpec(D{"spec": D{"name": "lab", k: []any{}}}) })
		if problem == nil || obj(failureResult(problem)["error"])["code"] != "invalid" {
			t.Fatalf("%s: %v", k, problem)
		}
	}
}

// Every refusal of the whole call: nothing is queued.
func TestGroupMachinesRefusals(t *testing.T) {
	g := newGroupSite(t, 2)
	g.saveKey("p00")
	g.ok(g.call("group_create", D{"group": "team", "project": true}))
	g.ok(g.call("group_create", D{"group": "empty"}))
	member := D{"sub": accountByName(g.p.Store, "p00")["sub"], "username": "p00", "admin": false, "projects": []string{}}
	for _, tc := range []struct {
		name string
		args D
		who  D
		code string
	}{
		{"member", D{"group": "class", "spec": labSpec}, member, "forbidden"},
		{"member dry run", D{"group": "class", "spec": labSpec, "dry_run": true}, member, "forbidden"},
		{"both", D{"group": "class", "accounts": []any{"p00"}, "spec": labSpec}, g.admin, "invalid"},
		{"neither", D{"spec": labSpec}, g.admin, "invalid"},
		{"admins", D{"group": "admins", "spec": labSpec}, g.admin, "invalid"},
		{"project group", D{"group": "team", "spec": labSpec}, g.admin, "invalid"},
		{"no such group", D{"group": "nobody", "spec": labSpec}, g.admin, "not_found"},
		{"empty group", D{"group": "empty", "spec": labSpec}, g.admin, "invalid"},
		{"no name", D{"group": "class", "spec": D{"size": "tiny"}}, g.admin, "invalid"},
		{"tenant in spec", D{"group": "class", "spec": D{"name": "lab", "tenant": "p00"}}, g.admin, "invalid"},
		{"tenant", D{"group": "class", "tenant": "p00", "spec": labSpec}, g.admin, "invalid"},
		{"bad admin key", D{"group": "class", "spec": labSpec, "admin_ssh_keys": []any{"not a key"}}, g.admin, "invalid"},
		// Nothing runs inside a member's machine on the admin's behalf.
		{"runcmd", D{"group": "class", "spec": D{"name": "lab", "runcmd": []any{[]any{"touch", "/x"}}}}, g.admin, "invalid"},
		{"packages", D{"group": "class", "spec": D{"name": "lab", "packages": []any{"jq"}}}, g.admin, "invalid"},
		{"health checks", D{"group": "class", "spec": D{"name": "lab", "health_checks": []any{D{"type": "tcp", "port": 22}}}}, g.admin, "invalid"},
		{"batch", D{"group": "class", "spec": labSpec, "batch": 11}, g.admin, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(g.p.Store.Objects("operations"))
			r := NewApp(g.p, nil).Call(context.Background(), "group_machines_create", tc.args, tc.who)
			if obj(r["error"])["code"] != tc.code {
				t.Fatalf("want %s: %s", tc.code, encoded(r))
			}
			if len(g.p.Store.Objects("operations")) != before {
				t.Fatal("a refused call queued a job")
			}
		})
	}
}

// A person the call cannot serve is named with the reason; the others go on.
func TestGroupMachinesPerPersonRefusals(t *testing.T) {
	g := newGroupSite(t, 4)
	for _, name := range []string{"p00", "p01", "p02"} {
		g.saveKey(name)
	}
	g.ok(g.call("quota_update", D{"tenant": str(g.tenantOf("p01")["slug"]), "dimension": "machines", "amount": 0}))
	g.ok(g.call("tenant_suspend", D{"tenant": str(g.tenantOf("p02")["slug"])}))
	deadline := time.Now().Add(5 * time.Second)
	for g.tenantOf("p02")["status"] != "suspended" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	// late is an invited account with no tenant: made by account_create.
	g.ok(g.call("account_create", D{"username": "late"}))
	plan := g.ok(g.call("group_machines_create", D{"accounts": []any{"p00", "p01", "p02", "p03", "late", "ghost"}, "spec": labSpec, "dry_run": true}))
	rows := rowsBy(dicts(plan["members"]))
	want := map[string]string{"p01": "quota_exceeded", "p02": "tenant_suspended", "p03": "no_ssh_key", "late": "no_tenant", "ghost": "no_account"}
	for name, code := range want {
		if rows[name]["code"] != code {
			t.Fatalf("%s: want %s, got %v", name, code, rows[name])
		}
	}
	if rows["p00"]["action"] != "create" {
		t.Fatalf("p00: %v", rows["p00"])
	}
	job := g.finish(str(obj(g.ok(g.call("group_machines_create", D{"accounts": []any{"p00", "p01", "p02", "p03", "late", "ghost"}, "spec": labSpec}))["operation"])["id"]))
	if c := obj(obj(job["progress"])["counts"]); integer(c["succeeded"]) != 1 || integer(c["refused"]) != 5 {
		t.Fatalf("counts: %v", c)
	}
}

// batch bounds the machines being made at once, and a cancelled job submits
// no more.
func TestGroupMachinesBatchAndCancel(t *testing.T) {
	g := newGroupSite(t, 5)
	for i := range 5 {
		g.saveKey(fmt.Sprintf("p%02d", i))
	}
	// No guest answers: the first machines stay waiting for their boot.
	g.quiet.Store(true)
	r := g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec, "batch": 2}))
	id := str(obj(r["operation"])["id"])
	counts := func() D { return obj(obj(g.p.Store.Get("operations", id)["progress"])["counts"]) }
	deadline := time.Now().Add(5 * time.Second)
	for integer(counts()["running"]) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if c := counts(); integer(c["running"]) != 2 || integer(c["waiting"]) != 3 {
		t.Fatalf("batch 2: %v", c)
	}
	g.ok(g.call("operation_cancel", D{"operation_id": id}))
	op := g.p.Store.Get("operations", id)
	if op["phase"] != "cancelled" || integer(counts()["cancelled"]) != 3 {
		t.Fatalf("cancel: %s", encoded(op))
	}
	g.quiet.Store(false)
	time.Sleep(300 * time.Millisecond)
	if n := len(filter(g.p.Store.Objects("operations"), func(o D) bool { return o["tool"] == "machine_create" })); n != 2 {
		t.Fatalf("%d machines submitted after a cancel at 2", n)
	}
	if again := g.call("operation_cancel", D{"operation_id": id}); obj(again["error"])["code"] != "conflict" {
		t.Fatalf("a second cancel: %s", encoded(again))
	}
}

// endSite is a group of 3 whose lab machines group_machines_create made, a
// node that confirms shutdowns, p01's lab with a snapshot and p02's own
// machine mine.
func endSite(t *testing.T) *groupSite {
	g := newGroupSite(t, 3)
	g.b.mu.Lock()
	g.b.call = func(r D, _ string) (any, error) {
		switch r["op"] {
		case "inventory":
			return baseInventory(), nil
		case "storage_usage":
			return []D{}, nil
		case "action":
			if r["action"] == "shutdown" || r["action"] == "stop" {
				return D{"status": "stopped"}, nil
			}
		}
		return D{"status": "running"}, nil
	}
	g.b.mu.Unlock()
	for _, name := range []string{"p00", "p01", "p02"} {
		g.saveKey(name)
	}
	job := g.finish(str(obj(g.ok(g.call("group_machines_create", D{"group": "class", "spec": labSpec}))["operation"])["id"]))
	if c := obj(obj(job["progress"])["counts"]); integer(c["succeeded"]) != 3 {
		t.Fatalf("create: %v", c)
	}
	mine := g.ok(g.as("p02", "machine_create", D{"name": "mine", "size": "tiny"}))
	g.finish(str(obj(mine["operation"])["id"]))
	lab := g.machine("p01", "lab")
	putSnapshotRecord(g.p, integer(lab["tenant_n"]), integer(lab["vmid"]), "before-exam", 10, "", nil)
	return g
}

func (g *groupSite) machine(username, name string) D {
	return find(g.p.Store.Objects("machines", integer(g.tenantOf(username)["n"])), func(m D) bool { return m["name"] == name })
}

func (g *groupSite) audits(tool string) []D {
	return g.p.Store.Rows("SELECT * FROM audit WHERE tool=? AND json_extract(args,'$.for') IS NOT NULL ORDER BY id", tool)
}

// Stop reaches only the machines made for the group, skips one with a
// snapshot, keeps every disk and tells the member; by name it reaches a
// member's own machine.
func TestGroupMachinesStop(t *testing.T) {
	g := endSite(t)
	plan := g.ok(g.call("group_machines_power", D{"action": "shutdown", "group": "class", "machine": "lab", "dry_run": true}))
	rows := rowsBy(dicts(plan["members"]))
	if rows["p00"]["action"] != "shutdown" || rows["p01"]["code"] != "has_snapshots" || rows["p02"]["action"] != "shutdown" || rows["p00"]["made_by"] != "alice" {
		t.Fatalf("plan: %s", encoded(plan))
	}
	if kept := arr(rows["p01"]["kept"]); len(kept) != 1 || kept[0] != "snapshot before-exam" || rows["p01"]["disk_gb"] == nil {
		t.Fatalf("p01 lists its disk and snapshot: %v", rows["p01"])
	}
	job := g.finish(str(obj(g.ok(g.call("group_machines_power", D{"action": "shutdown", "group": "class", "machine": "lab"}))["operation"])["id"]))
	if c := obj(obj(job["progress"])["counts"]); job["state"] != "succeeded" || integer(c["succeeded"]) != 2 || integer(c["skipped"]) != 1 {
		t.Fatalf("stop: %s", encoded(job))
	}
	if act := adminAction(g.machine("p00", "lab")); act["action"] != "stopped" || act["username"] != "alice" {
		t.Fatalf("p00's mark: %v", act)
	}
	if adminAction(g.machine("p01", "lab"))["action"] != nil || len(g.audits(groupPowerTool)) != 2 {
		t.Fatal("the snapshot's machine was reached")
	}
	seen := dicts(g.ok(g.as("p00", "machine_get", D{"machine": "lab"}))["machines"])[0]
	if obj(seen["admin_action"])["action"] != "stopped" {
		t.Fatalf("the member does not see who stopped it: %v", seen["admin_action"])
	}
	// A group never reaches a member's own machine; their account does.
	if r := rowsBy(dicts(g.ok(g.call("group_machines_power", D{"action": "shutdown", "group": "class", "machine": "mine", "dry_run": true}))["members"])); r["p02"]["code"] != "not_made_for_group" {
		t.Fatalf("group reached mine: %v", r["p02"])
	}
	own := g.ok(g.call("group_machines_power", D{"action": "shutdown", "accounts": []any{"p02"}, "machine": "mine", "dry_run": true}))
	if r := dicts(own["members"])[0]; r["action"] != "shutdown" || r["made_by"] != "member" {
		t.Fatalf("by name: %v", r)
	}
	// Nothing was deleted.
	for _, name := range []string{"p00", "p01", "p02"} {
		if g.machine(name, "lab") == nil {
			t.Fatalf("%s lost a machine", name)
		}
	}
}

// Delete shuts down and marks, the member keeps the machine through the
// grace, undo takes it back, and the end of the grace deletes it.
func TestGroupMachinesDelete(t *testing.T) {
	g := endSite(t)
	before := len(g.p.Store.Objects("operations"))
	if r := g.call("group_machines_delete", D{"group": "class", "machine": "lab", "confirm": "class 3"}); obj(r["error"])["code"] != "invalid" || obj(r["error"])["confirm"] != "class 2" {
		t.Fatalf("a wrong count: %s", encoded(r))
	}
	if r := g.call("group_machines_delete", D{"group": "clas", "machine": "lab", "confirm": "class 2"}); obj(r["error"])["code"] != "not_found" {
		t.Fatalf("a mistyped group: %s", encoded(r))
	}
	if len(g.p.Store.Objects("operations")) != before {
		t.Fatal("a refused delete queued a job")
	}
	plan := g.ok(g.call("group_machines_delete", D{"group": "class", "machine": "lab", "dry_run": true}))
	if plan["confirm"] != "class 2" || integer(plan["grace_days"]) != 7 {
		t.Fatalf("plan: %s", encoded(plan))
	}
	job := g.finish(str(obj(g.ok(g.call("group_machines_delete", D{"group": "class", "machine": "lab", "confirm": "class 2", "grace_days": 3}))["operation"])["id"]))
	if job["state"] != "succeeded" {
		t.Fatalf("delete: %s", encoded(job))
	}
	for _, name := range []string{"p00", "p02"} {
		m := g.machine(name, "lab")
		act := adminAction(m)
		if m == nil || act["action"] != "removal" || num(act["delete_after"]) < float64(time.Now().Unix()+3*24*3600-60) {
			t.Fatalf("%s: %v", name, m)
		}
	}
	if inRemoval(g.machine("p01", "lab")) {
		t.Fatal("the machine with a snapshot was marked")
	}
	// During the grace the member starts their machine to copy data off.
	start := g.ok(g.as("p00", "machine_power", D{"machine": "lab", "action": "start"}))
	if op := g.finish(str(obj(start["operation"])["id"])); op["state"] != "succeeded" {
		t.Fatalf("start in grace: %s", encoded(op))
	}
	// A rerun changes nothing.
	again := g.ok(g.call("group_machines_delete", D{"group": "class", "machine": "lab", "dry_run": true}))
	if again["confirm"] != "class 0" || integer(obj(again["counts"])["exists"]) != 2 {
		t.Fatalf("rerun: %s", encoded(again))
	}
	// undo takes p00's back.
	g.finish(str(obj(g.ok(g.call("group_machines_delete", D{"accounts": []any{"p00"}, "machine": "lab", "undo": true}))["operation"])["id"]))
	if inRemoval(g.machine("p00", "lab")) {
		t.Fatal("undo left the mark")
	}
	// Not yet: the grace lasts.
	e := g.p.execution(context.Background())
	g.p.writer.Lock()
	e.FinishRemovals()
	g.p.writer.Unlock()
	if g.machine("p02", "lab") == nil {
		t.Fatal("deleted before the grace ended")
	}
	// The grace ends for p02's.
	g.p.writer.Lock()
	m := g.machine("p02", "lab")
	adminAction(m)["delete_after"] = time.Now().Unix() - 1
	g.p.Store.Put("machines", m["vmid"], integer(m["tenant_n"]), m)
	e.FinishRemovals()
	g.p.writer.Unlock()
	id := str(adminAction(g.machine("p02", "lab"))["delete_operation_id"])
	if id == "" {
		t.Fatal("no delete after the grace")
	}
	if op := g.finish(id); op["state"] != "succeeded" || g.machine("p02", "lab") != nil {
		t.Fatalf("final delete: %s", encoded(op))
	}
	if g.machine("p02", "mine") == nil || g.machine("p00", "lab") == nil || g.machine("p01", "lab") == nil {
		t.Fatal("the final delete reached another machine")
	}
	finals := 0
	for _, a := range g.audits(groupDeleteTool) {
		if strings.Contains(str(a["args"]), `"final":true`) {
			finals++
			if a["actor"] != g.admin["sub"] {
				t.Fatalf("the final delete is not the admin's: %v", a)
			}
		}
	}
	if finals != 1 {
		t.Fatalf("%d final entries", finals)
	}
}

// Every refusal of a stop or a delete: nothing is queued.
func TestGroupMachinesEndRefusals(t *testing.T) {
	g := newGroupSite(t, 1)
	member := D{"sub": accountByName(g.p.Store, "p00")["sub"], "username": "p00", "admin": false, "projects": []string{}}
	for _, tc := range []struct {
		name, tool string
		args       D
		who        D
		code       string
	}{
		{"member stop", groupPowerTool, D{"action": "shutdown", "group": "class", "machine": "lab"}, member, "forbidden"},
		{"member delete dry run", groupDeleteTool, D{"group": "class", "machine": "lab", "dry_run": true}, member, "forbidden"},
		{"no name", groupPowerTool, D{"action": "shutdown", "group": "class"}, g.admin, "invalid"},
		{"admins", groupPowerTool, D{"action": "shutdown", "group": "admins", "machine": "lab"}, g.admin, "invalid"},
		{"both", groupDeleteTool, D{"group": "class", "accounts": []any{"p00"}, "machine": "lab", "confirm": "class 0"}, g.admin, "invalid"},
		{"no confirm", groupDeleteTool, D{"group": "class", "machine": "lab"}, g.admin, "invalid"},
		{"grace", groupDeleteTool, D{"group": "class", "machine": "lab", "confirm": "class 0", "grace_days": 31}, g.admin, "invalid"},
		{"confirm on stop", groupPowerTool, D{"action": "shutdown", "group": "class", "machine": "lab", "confirm": "class 0"}, g.admin, "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(g.p.Store.Objects("operations"))
			r := NewApp(g.p, nil).Call(context.Background(), tc.tool, tc.args, tc.who)
			if obj(r["error"])["code"] != tc.code {
				t.Fatalf("want %s: %s", tc.code, encoded(r))
			}
			if len(g.p.Store.Objects("operations")) != before {
				t.Fatal("a refused call queued a job")
			}
		})
	}
}

// Each machine fits the site alone; together they do not. The dry run counts
// the call's own machines and refuses the ones past the site's room, as the
// node would (found on the anvil test site, where 2 of 10 fitted).
func TestGroupMachinesCapacityCountsTheWholeCall(t *testing.T) {
	g := newGroupSite(t, 10)
	for i := range 10 {
		g.saveKey(fmt.Sprintf("p%02d", i))
	}
	big := D{"name": "lab", "size": "tiny", "cpu": 16}
	one := g.ok(g.as("p00", "machine_create", merge(big, D{"dry_run": true})))
	if one["ready_to_apply"] != true {
		t.Fatalf("one machine alone: %s", encoded(one))
	}
	plan := g.ok(g.call("group_machines_create", D{"group": "class", "spec": big, "dry_run": true}))
	c := obj(plan["counts"])
	limit := integer(obj(obj(obj(plan["capacity"])["allocatable"])["vcpu"])["remaining"]) / 16
	if integer(c["create"]) != limit || integer(c["refused"]) != 10-limit || limit < 1 || limit >= 10 {
		t.Fatalf("room for %d: %v", limit, c)
	}
	rows := rowsBy(dicts(plan["members"]))
	if last := rows["p09"]; last["code"] != "capacity_exhausted" {
		t.Fatalf("the last person: %v", last)
	}
}
