package carrel

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// operationIDs are the ids of a tool result's operations, in order.
func operationIDs(r D) []string {
	out := []string{}
	for _, o := range dicts(r["operations"]) {
		out = append(out, str(o["id"]))
	}
	return out
}

// An operation that still needs attention stays in the list however many
// newer ones finished after it: a waiting one, and a failed cleanup, which is
// done but holds resources until a retry (#1520).
func TestOperationListKeepsEveryUnfinishedOperation(t *testing.T) {
	p, _ := fixture(t)
	p.Store.Put("operations", "waiting", 1, D{"id": "waiting", "tenant_n": 1, "tool": "domain_create", "state": "waiting", "created_at": 1.0, "updated_at": 1.0})
	p.Store.Put("operations", "unreleased", 1, D{"id": "unreleased", "tenant_n": 1, "tool": "machine_create", "state": "cleanup_failed", "created_at": 2.0, "updated_at": 2.0})
	for i := range 60 {
		id := fmt.Sprintf("done-%02d", i)
		p.Store.Put("operations", id, 1, D{"id": id, "tenant_n": 1, "tool": "machine_power", "state": "succeeded", "created_at": 100.0 + float64(i), "updated_at": 100.0 + float64(i)})
	}
	p.Store.Put("operations", "elsewhere", 2, D{"id": "elsewhere", "tenant_n": 2, "tool": "machine_create", "state": "running", "created_at": 500.0, "updated_at": 500.0})
	app, alice := NewApp(p, nil), person("alice", false)

	all := app.Call(context.Background(), "operation_list", D{"detail": "full"}, alice)
	assertOK(t, all)
	ids := operationIDs(all)
	// The 2 that need attention lead, newest first; then the latest 50 finished.
	if len(ids) != 2+closedOperationsListed || ids[0] != "unreleased" || ids[1] != "waiting" || ids[2] != "done-59" || ids[len(ids)-1] != "done-10" {
		t.Fatalf("list: %v", ids)
	}
	if integer(all["unfinished"]) != 2 {
		t.Fatalf("unfinished: %v", all["unfinished"])
	}
	if contains(ids, "elsewhere") {
		t.Fatal("another tenant's operation is listed")
	}

	only := app.Call(context.Background(), "operation_list", D{"state": "unfinished"}, alice)
	assertOK(t, only)
	if got := operationIDs(only); !equalStrings(got, []string{"unreleased", "waiting"}) || integer(only["unfinished"]) != 2 {
		t.Fatalf("unfinished only: %v", got)
	}
	// What a caller polls with: the failed cleanup is done, and still listed.
	first := dicts(only["operations"])[0]
	if first["done"] != true || first["next_action"] != "operation_retry" {
		t.Fatalf("failed cleanup: %s", encoded(first))
	}
}

// A member sees no operation that only an admin may see, in either group,
// and the admin-only ones do not use up the member's 50 (#758).
func TestOperationListHidesAdminOperationsFromMembers(t *testing.T) {
	p, _ := fixture(t)
	p.Store.Put("operations", "move", 1, D{"id": "move", "tenant_n": 1, "tool": "machine_migrate", "state": "running", "created_at": 900.0, "updated_at": 900.0})
	p.Store.Put("operations", "mine", 1, D{"id": "mine", "tenant_n": 1, "tool": "machine_power", "state": "succeeded", "created_at": 1.0, "updated_at": 1.0})
	for i := range 60 {
		id := fmt.Sprintf("suspend-%02d", i)
		p.Store.Put("operations", id, 1, D{"id": id, "tenant_n": 1, "tool": "tenant_suspend", "state": "succeeded", "created_at": 100.0 + float64(i), "updated_at": 100.0 + float64(i)})
	}
	app := NewApp(p, nil)

	member := app.Call(context.Background(), "operation_list", D{}, person("alice", false))
	assertOK(t, member)
	if got := operationIDs(member); !equalStrings(got, []string{"mine"}) || integer(member["unfinished"]) != 0 {
		t.Fatalf("member: %v unfinished %v", got, member["unfinished"])
	}
	// An admin who is in the tenant sees them; one who is not cannot list it.
	admin := app.Call(context.Background(), "operation_list", D{"state": "unfinished"}, person("alice", true))
	assertOK(t, admin)
	if got := operationIDs(admin); !equalStrings(got, []string{"move"}) {
		t.Fatalf("admin: %v", got)
	}
	assertCode(t, app.Call(context.Background(), "operation_list", D{"tenant": "alice"}, person("admin", true)), "forbidden")
}

// operation_get reads one operation. Called the old way, with no id, it is
// refused with the name of the tool that lists, over MCP's schema check too.
func TestOperationGetWithoutAnIDNamesOperationList(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, nil)
	for _, args := range []D{{}, {"wait_seconds": 0}, {"tenant": "alice", "detail": "full"}} {
		r := app.Call(context.Background(), "operation_get", args, person("alice", false))
		failure := obj(r["error"])
		if boolean(r["ok"]) || failure["code"] != "invalid" || failure["use"] != "operation_list" || !strings.Contains(str(failure["message"]), "operation_list") {
			t.Fatalf("%v: %s", args, encoded(r))
		}
	}
	// The path under the schema check answers the same.
	assertCode(t, p.Execute(context.Background(), "operation_get", D{}, person("alice", false)), "invalid")
	// The contract says so too: a client that reads the schema sends the id.
	for _, tool := range dicts(Contract["tools"]) {
		if tool["name"] == "operation_get" && !contains(obj(tool["inputSchema"])["required"], "operation_id") {
			t.Fatal("operation_get does not require operation_id in its schema")
		}
	}
}
