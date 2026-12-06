package carrel

import (
	"context"
	"testing"
	"time"
)

func TestOperationQueriesReadOnlyWhatTheyNeed(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	old := now() - operationRetention - 60
	for id, op := range map[string]D{
		"running":    {"state": "running", "created_at": now(), "updated_at": now(), "idempotency_key": "k1"},
		"done":       {"state": "succeeded", "created_at": now() - 10, "updated_at": now() - 10},
		"stale":      {"state": "failed", "created_at": old, "updated_at": old, "idempotency_key": "k2"},
		"stuck":      {"state": "queued", "created_at": old, "updated_at": old},
		"elsewhere":  {"state": "running", "created_at": now(), "updated_at": now()},
		"unreleased": {"state": "cleanup_failed", "created_at": old, "updated_at": old},
	} {
		tenant := 1
		if id == "elsewhere" {
			tenant = 2
		}
		s.Put("operations", id, tenant, merge(op, D{"id": id, "tenant_n": tenant}))
	}
	ids := func(ops []D) []string {
		out := []string{}
		for _, o := range ops {
			out = append(out, str(o["id"]))
		}
		return out
	}
	if got := ids(s.ActiveOperations(1)); !equalStrings(got, []string{"running", "stuck"}) {
		t.Fatalf("active %v", got)
	}
	if len(s.ActiveOperations()) != 3 {
		t.Fatal("active across tenants")
	}
	if s.OperationByKey(1, "k1")["id"] != "running" || s.OperationByKey(2, "k1") != nil {
		t.Fatal("idempotency keys are per tenant")
	}
	// Open: unfinished work and the failed cleanup, newest first, no limit.
	// Closed: the rest, newest first, cut at the limit.
	if got := ids(s.OpenOperations(1)); !equalStrings(got[:1], []string{"running"}) || len(got) != 3 || !contains(got, "stuck") || !contains(got, "unreleased") {
		t.Fatalf("open %v", got)
	}
	if got := ids(s.ClosedOperations(1, 1)); !equalStrings(got, []string{"done"}) {
		t.Fatalf("closed %v", got)
	}
	if got := ids(s.ClosedOperations(1, 5)); !equalStrings(got, []string{"done", "stale"}) {
		t.Fatalf("closed %v", got)
	}
	s.PruneOperations()
	// Only a finished operation past the retention goes; unfinished work and
	// a failed cleanup that still holds resources stay.
	if s.Get("operations", "stale") != nil || s.Get("operations", "stuck") == nil || s.Get("operations", "done") == nil || s.Get("operations", "unreleased") == nil {
		t.Fatal("pruned the wrong operations")
	}
}

// A read bound to a context gives up when it ends, even while another
// holder has the store's only connection (#1338).
func TestRowsContextEndsWhileTheConnectionIsBusy(t *testing.T) {
	p, _ := fixture(t)
	conn, err := p.Store.DB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan any, 1)
	go func() { done <- attempt(func() { p.Store.ObjectsContext(ctx, "requests", 1) }) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the read answered without the connection")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the read outlived its context")
	}
}

// A transaction asked for inside another joins it: there is one connection,
// so a second one would wait forever. What the inner one wrote is kept or
// undone with the outer one (#1498).
func TestTransactionInsideAnotherJoinsIt(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	put := func(tx *Store, id string) { tx.Put("requests", id, 1, D{"id": id}) }
	done := make(chan any, 1)
	go func() {
		done <- attempt(func() {
			s.Transaction(func(outer *Store) {
				put(outer, "outer")
				outer.Transaction(func(inner *Store) {
					put(inner, "inner")
					if inner.Get("requests", "outer") == nil {
						panic("the inner transaction does not see the outer one's write")
					}
				})
			})
		})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the inner transaction waits for the connection the outer one holds")
	}
	if s.Get("requests", "outer") == nil || s.Get("requests", "inner") == nil {
		t.Fatal("a committed write is missing")
	}

	// A failure inside the inner one undoes the outer one's writes too.
	if err := attempt(func() {
		s.Transaction(func(outer *Store) {
			put(outer, "outer-2")
			outer.Transaction(func(inner *Store) {
				put(inner, "inner-2")
				fail("conflict", "refused")
			})
		})
	}); err == nil {
		t.Fatal("the inner failure did not reach the caller")
	}
	// A failure in the outer one, after the inner one ended, undoes the inner one's.
	if err := attempt(func() {
		s.Transaction(func(outer *Store) {
			outer.Transaction(func(inner *Store) { put(inner, "inner-3") })
			fail("conflict", "refused")
		})
	}); err == nil {
		t.Fatal("the outer failure did not reach the caller")
	}
	for _, id := range []string{"outer-2", "inner-2", "inner-3"} {
		if s.Get("requests", id) != nil {
			t.Fatalf("%s outlived the transaction that failed", id)
		}
	}
	// The connection is free again.
	s.Transaction(func(tx *Store) { put(tx, "after") })
	if s.Get("requests", "after") == nil {
		t.Fatal("no transaction after a failed one")
	}
}
