package carrel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// crash makes the backend hit a bug when it is asked for a machine's status.
func crash(b *fakeBackend) {
	b.call = func(D, string) (any, error) {
		var m map[string]int
		m["bug"] = 1
		return nil, nil
	}
}

func TestABugIsFoundByTheErrorIDTheMemberSees(t *testing.T) {
	p, b := fixture(t)
	seedMachine(p, "web", 10100)
	crash(b)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	logs := captureLog(t)
	r := httptest.NewRequest("POST", "/v1/tools/machine_get", strings.NewReader(`{"machine":"web"}`))
	r.Host = strings.TrimPrefix(p.Config.Origin, "https://")
	r.Header.Set("Authorization", "Bearer x")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	e := obj(decode(w.Body.String())["error"])
	id := str(e["error_id"])
	if w.Code != 500 || e["code"] != "internal" || !traceIDPattern.MatchString(id) || w.Header().Get("X-Request-Id") != id {
		t.Fatalf("%d %s %s", w.Code, w.Header(), w.Body)
	}
	if out := logs.String(); !strings.Contains(out, "error_id="+id) {
		t.Fatalf("the log does not name the id: %s", out)
	}
	got := app.Call(context.Background(), "error_get", D{"error_id": id}, person("root", true))
	assertOK(t, got)
	bug := obj(obj(got["record"])["bug"])
	if bug["error"] != "assignment to entry in nil map" || !strings.Contains(str(bug["stack"]), "errors_test.go") {
		t.Fatalf("no stack: %v", got)
	}
	if rows := dicts(got["audit"]); len(rows) != 1 || rows[0]["tool"] != "machine_get" || rows[0]["outcome"] != "internal" {
		t.Fatalf("no audit row: %v", got["audit"])
	}
	if l := dicts(app.Call(context.Background(), "error_list", D{}, person("root", true))["errors"]); len(l) != 1 || l[0]["error_id"] != id {
		t.Fatalf("not listed: %v", l)
	}
	assertCode(t, app.Call(context.Background(), "error_get", D{"error_id": id}, person("alice", false)), "forbidden")
}

func TestEveryRefusalHasAnIDAndOnlyFaultsAreListed(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	admin := person("root", true)
	for _, c := range []struct {
		tool string
		args D
	}{{"machine_get", D{"machine": 3}}, {"machine_get", D{"machine": "none"}}, {"org_list", D{}}, {"no_such_tool", D{}}} {
		r := app.Call(context.Background(), c.tool, c.args, admin)
		if !traceIDPattern.MatchString(str(obj(r["error"])["error_id"])) {
			t.Errorf("%s: no id: %v", c.tool, r)
		}
		if isFault(r) {
			t.Errorf("%s: a refusal counts as a fault: %v", c.tool, r)
		}
	}
	if l := dicts(app.Call(context.Background(), "error_list", D{}, admin)["errors"]); len(l) != 0 {
		t.Errorf("refusals listed as faults: %v", l)
	}
	if l := dicts(app.Call(context.Background(), "error_list", D{"all": true}, admin)["errors"]); len(l) != 4 {
		t.Errorf("want the 4 refusals: %v", l)
	}
}

// The page that called capacity_get closed while the nodes were read (#1741).
func TestACallerWhoLeavesIsNoBug(t *testing.T) {
	p, b, _ := nodeFixture(t)
	started := make(chan struct{})
	var once sync.Once
	b.call = func(D, string) (any, error) {
		once.Do(func() { close(started) })
		time.Sleep(50 * time.Millisecond)
		return baseInventory(), nil
	}
	app := NewApp(p, testVerifier{who: person("alice", false)})
	logs := captureLog(t)
	ctx, leave := context.WithCancel(context.Background())
	go func() { <-started; leave() }()
	r := app.Call(ctx, "capacity_get", D{}, person("alice", false))
	assertCode(t, r, "cancelled")
	if isFault(r) || strings.Contains(logs.String(), "unexpected_panic") {
		t.Fatalf("reported as a bug: %v %s", r, logs)
	}
}

func TestABugIsStillABugAfterTheCallerLeft(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	leave()
	bug := attempt(func() { var m map[string]int; m["x"] = 1 })
	if callerLeft(ctx, "capacity_get", D{}, bug) {
		t.Error("a nil map was taken for a caller who left")
	}
	if callerLeft(ctx, "machine_rename", D{}, context.Canceled) {
		t.Error("a change cut off halfway was taken for a read")
	}
	if callerLeft(context.Background(), "capacity_get", D{}, context.Canceled) {
		t.Error("a caller who is still there was taken for one who left")
	}
}

func TestACallerWhoLeavesDoesNotFailTheOthers(t *testing.T) {
	var cache ObservationCache
	started, release := make(chan struct{}), make(chan struct{})
	fetch := func(ctx context.Context) (any, error) {
		close(started)
		select {
		case <-release:
			return D{"value": 1}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	first, leave := context.WithCancel(context.Background())
	left, stayed := make(chan error, 1), make(chan error, 1)
	go func() { _, _, err := cache.Get(first, time.Second, fetch); left <- err }()
	<-started
	go func() { _, _, err := cache.Get(context.Background(), time.Second, fetch); stayed <- err }()
	time.Sleep(20 * time.Millisecond)
	leave()
	if err := <-left; err != context.Canceled {
		t.Fatalf("the caller who left: %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	if err := <-stayed; err != nil {
		t.Fatalf("the caller who stayed failed: %v", err)
	}
}

func TestAPanicInAHandlerAnswers500WithAnID(t *testing.T) {
	p, _ := fixture(t)
	app := NewApp(p, testVerifier{who: person("alice", false)})
	h := app.traced(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	captureLog(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
	id := w.Header().Get("X-Request-Id")
	if w.Code != 500 || obj(decode(w.Body.String())["error"])["error_id"] != id {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if r := p.Store.SiteGet(errorKind, id); r["route"] != "GET /x" || obj(r["bug"])["error"] != "boom" {
		t.Fatalf("not kept: %v", r)
	}
	page := httptest.NewRequest("GET", "/x", nil)
	page.Header.Set("Accept", "text/html")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, page)
	if !strings.Contains(w.Body.String(), "Error ID "+w.Header().Get("X-Request-Id")) {
		t.Fatalf("the page names no id: %s", w.Body)
	}
}

func TestAFailedOperationIsQuotedByItsID(t *testing.T) {
	p, b := fixture(t)
	b.call = func(r D, _ string) (any, error) {
		switch r["op"] {
		case "create":
			panic("boom")
		case "inventory":
			return baseInventory(), nil
		case "storage_usage":
			return []D{}, nil
		}
		return D{"status": "running"}, nil
	}
	captureLog(t)
	runQueue(p)
	r := p.Execute(context.Background(), "machine_create", D{"name": "bang", "ssh_keys": []any{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAliceAliceAliceAliceAliceAliceAliceAlicAAAA laptop"}, "wait_seconds": 0}, person("alice", false))
	id := str(obj(r["operation"])["id"])
	op := awaitState(t, p, id, "failed")
	if obj(op["error"])["error_id"] != id {
		t.Fatalf("no id: %v", op["error"])
	}
	got := p.Execute(context.Background(), "error_get", D{"error_id": id}, person("root", true))
	assertOK(t, got)
	if obj(obj(got["record"])["bug"])["error"] != "boom" || obj(got["operation"])["state"] != "failed" || len(dicts(got["audit"])) == 0 {
		t.Fatalf("incomplete: %v", got)
	}
}

func TestPruneErrorsKeepsTheNewest(t *testing.T) {
	p, _ := fixture(t)
	p.Store.SitePut(errorKind, "old", D{"id": "old", "at": now() - 31*86400})
	p.Store.SitePut(errorKind, "new", D{"id": "new", "at": now()})
	p.Store.PruneErrors()
	if p.Store.SiteGet(errorKind, "old") != nil || p.Store.SiteGet(errorKind, "new") == nil {
		t.Fatal("wrong records kept")
	}
}
