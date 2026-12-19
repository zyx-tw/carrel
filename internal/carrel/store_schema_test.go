package carrel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func schemaVersionOf(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v int
	must(db.QueryRow("PRAGMA user_version").Scan(&v))
	return v
}

// atVersion makes a database file at schema version v, with one tenant.
func atVersion(t *testing.T, v int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "carrel.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < v; i++ {
		tx, _ := db.Begin()
		must(schemaMigrations[i](tx))
		must(tx.Commit())
	}
	if v == 0 {
		// A release before #565: its tables, no version.
		tx, _ := db.Begin()
		must(schemaMigrations[0](tx))
		must(tx.Commit())
	}
	_, err = db.Exec("INSERT INTO tenants(subject,slug,quota) VALUES('sub','alice','{}')")
	must(err)
	_, err = db.Exec("PRAGMA user_version=" + itoaSchema(v))
	must(err)
	return path
}

func itoaSchema(v int) string { return strconv.Itoa(v) }

// Every earlier schema opens as the current one, keeps its rows, and leaves
// a copy of itself taken before the first migration.
func TestEveryEarlierSchemaMigrates(t *testing.T) {
	for v := 0; v < SchemaVersion; v++ {
		path := atVersion(t, v)
		s, err := OpenStore(path)
		if err != nil {
			t.Fatalf("from %d: %v", v, err)
		}
		if s.Schema["version"] != SchemaVersion || s.Schema["from"] != v || len(s.Tenants()) != 1 {
			t.Fatalf("from %d: %v", v, s.Schema)
		}
		s.DB.Close()
		backup := str(s.Schema["backup"])
		info, err := os.Stat(backup)
		if err != nil || info.Mode().Perm() != 0o600 || schemaVersionOf(t, backup) != v {
			t.Fatalf("from %d: copy %s %v", v, backup, err)
		}
		if schemaVersionOf(t, path) != SchemaVersion {
			t.Fatalf("from %d: version not recorded", v)
		}
		// A second open has nothing to do.
		s, err = OpenStore(path)
		if err != nil || s.Schema["from"] != nil || s.Schema["backup"] != nil {
			t.Fatal(s.Schema, err)
		}
		s.DB.Close()
	}
}

// A new database starts at the current version and needs no copy.
func TestANewDatabaseStartsCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "carrel.db")
	s, err := OpenStore(path)
	if err != nil || s.Schema["version"] != SchemaVersion || s.Schema["backup"] != nil {
		t.Fatal(s.Schema, err)
	}
	s.DB.Close()
	if matches, _ := filepath.Glob(path + ".schema-*"); len(matches) != 0 {
		t.Fatal("a new database was copied", matches)
	}
}

// A database from a newer release is refused, and left as it is.
func TestANewerSchemaIsRefused(t *testing.T) {
	path := atVersion(t, SchemaVersion)
	db, _ := sql.Open("sqlite", path)
	_, err := db.Exec("PRAGMA user_version=" + itoaSchema(SchemaVersion+1))
	must(err)
	db.Close()
	// The message names the copy to restore (#767).
	if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), "schema version") || !strings.Contains(err.Error(), path+".schema-"+itoaSchema(SchemaVersion)+"-") {
		t.Fatal(err)
	}
	if schemaVersionOf(t, path) != SchemaVersion+1 {
		t.Fatal("the newer database was changed")
	}
}

// A migration that fails keeps the version it started from.
func TestAFailedMigrationKeepsTheVersion(t *testing.T) {
	saved, savedVersion := schemaMigrations, SchemaVersion
	defer func() { schemaMigrations, SchemaVersion = saved, savedVersion }()
	schemaMigrations = append(append([]func(*sql.Tx) error{}, saved...), func(tx *sql.Tx) error {
		if _, err := tx.Exec("CREATE TABLE half(x)"); err != nil {
			return err
		}
		return errors.New("broken")
	})
	SchemaVersion = len(schemaMigrations)
	path := atVersion(t, savedVersion)
	if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatal(err)
	}
	if schemaVersionOf(t, path) != savedVersion {
		t.Fatal("the version moved")
	}
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	var n int
	must(db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='half'").Scan(&n))
	if n != 0 {
		t.Fatal("a failed migration left a table")
	}
}

// 2 openers at once apply a migration once: the second waits on the lock
// and finds the version already moved (#741 review).
func TestConcurrentOpenersMigrateOnce(t *testing.T) {
	saved, savedVersion := schemaMigrations, SchemaVersion
	defer func() { schemaMigrations, SchemaVersion = saved, savedVersion }()
	schemaMigrations = append(append([]func(*sql.Tx) error{}, saved...), func(tx *sql.Tx) error {
		time.Sleep(300 * time.Millisecond)
		_, err := tx.Exec("UPDATE tenants SET slug=slug||'+'")
		return err
	})
	SchemaVersion = len(schemaMigrations)
	path := atVersion(t, savedVersion)
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			s, err := OpenStore(path)
			if err == nil {
				s.DB.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if slug := s.Tenants()[0]["slug"]; slug != "alice+" {
		t.Fatalf("slug %v: the migration ran %d times", slug, strings.Count(str(slug), "+"))
	}
	if copies, _ := filepath.Glob(path + ".schema-*"); len(copies) != 1 {
		t.Fatal("copies", copies)
	}
}

// A migration that keeps failing keeps 2 copies, not one per attempt: the
// oldest stays and the newest is replaced on every attempt.
func TestAFailingMigrationKeepsOneCopy(t *testing.T) {
	saved, savedVersion := schemaMigrations, SchemaVersion
	defer func() { schemaMigrations, SchemaVersion = saved, savedVersion }()
	schemaMigrations = append(append([]func(*sql.Tx) error{}, saved...), func(tx *sql.Tx) error { return errors.New("broken") })
	SchemaVersion = len(schemaMigrations)
	path := atVersion(t, savedVersion)
	pattern := fmt.Sprintf("%s.schema-%d-*", path, savedVersion)
	var first, second []string
	for i := 0; i < 3; i++ {
		if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), "broken") {
			t.Fatal("a broken migration passed", err)
		}
		switch i {
		case 0:
			first, _ = filepath.Glob(pattern)
		case 1:
			second, _ = filepath.Glob(pattern)
		}
	}
	copies, _ := filepath.Glob(pattern)
	if len(first) != 1 || len(second) != 2 || len(copies) != 2 {
		t.Fatal("copies", first, second, copies)
	}
	if copies[0] != first[0] || copies[1] == second[1] {
		t.Fatal("the oldest copy must stay and the newest be replaced", first, second, copies)
	}
}

// An earlier copy from the same version is kept, copies between it and the
// new one go, and a new copy holds the data being migrated (#743).
func TestTheOldestCopyIsKept(t *testing.T) {
	saved, savedVersion := schemaMigrations, SchemaVersion
	defer func() { schemaMigrations, SchemaVersion = saved, savedVersion }()
	schemaMigrations = append(append([]func(*sql.Tx) error{}, saved...), func(tx *sql.Tx) error { return errors.New("broken") })
	SchemaVersion = len(schemaMigrations)
	path := atVersion(t, savedVersion)
	first := fmt.Sprintf("%s.schema-%d-20000101-000000.000000000", path, savedVersion)
	middle := fmt.Sprintf("%s.schema-%d-20010101-000000.000000000", path, savedVersion)
	for _, f := range []string{first, middle} {
		if err := os.WriteFile(f, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := OpenStore(path); err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatal("the broken migration", err)
	}
	copies, _ := filepath.Glob(fmt.Sprintf("%s.schema-%d-*", path, savedVersion))
	if len(copies) != 2 || copies[0] != first {
		t.Fatal("copies", copies)
	}
	if data, err := os.ReadFile(first); err != nil || string(data) != "old" {
		t.Fatal("the oldest copy changed", err)
	}
	db, err := sql.Open("sqlite", copies[1])
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var slug string
	if err := db.QueryRow("SELECT slug FROM tenants").Scan(&slug); err != nil || slug != "alice" {
		t.Fatal("the new copy", slug, err)
	}
}

// The result names the new copy as backup and the kept one as first_backup.
func TestMigrateReportsBothCopies(t *testing.T) {
	path := atVersion(t, SchemaVersion-1)
	first := fmt.Sprintf("%s.schema-%d-20000101-000000.000000000", path, SchemaVersion-1)
	if err := os.WriteFile(first, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.DB.Close()
	if s.Schema["first_backup"] != first || s.Schema["backup"] == nil || s.Schema["backup"] == first {
		t.Fatal("schema", s.Schema)
	}
}

func TestSchemaLockWaitIsBounded(t *testing.T) {
	old := schemaLockWait
	schemaLockWait = 200 * time.Millisecond
	defer func() { schemaLockWait = old }()
	path := filepath.Join(t.TempDir(), "carrel.db")
	held, err := os.OpenFile(path+"-schema.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := lockSchema(held, path+"-schema.lock"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = migrateSchema(db, path)
	if err == nil || !strings.Contains(err.Error(), "carrel.db-schema.lock") {
		t.Fatalf("want a timeout naming the lock file, got %v", err)
	}
}

// Schema 4 moves stored functions to services (#908): kinds, the field that
// names a service, quota keys, request dimensions, event types and webhook
// subscriptions. Rows of other kinds keep their data.
func TestSchemaFourRenamesFunctionsToServices(t *testing.T) {
	path := atVersion(t, 3)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE tenants SET quota='{"functions":3,"function_gb":7,"vcpu":16}' WHERE n=1`,
		`INSERT INTO objects VALUES('functions','1-demo',1,'{"id":"1-demo","name":"demo","tenant_n":1}')`,
		`INSERT INTO objects VALUES('function_versions','1-demo-v5',1,'{"id":"1-demo-v5","function":"1-demo","version":"v5"}')`,
		`INSERT INTO objects VALUES('function_env_links','abc',1,'{"id":"abc","function":"1-demo"}')`,
		`INSERT INTO objects VALUES('domains','d1',1,'{"id":"d1","function":"1-demo","name":"fn-demo"}')`,
		`INSERT INTO objects VALUES('domains','d2',1,'{"id":"d2","vmid":10100,"name":"web"}')`,
		`INSERT INTO objects VALUES('requests','r1',1,'{"id":"r1","dimension":"function_gb"}')`,
		`INSERT INTO objects VALUES('requests','r2',1,'{"id":"r2","dimension":"vcpu"}')`,
		`INSERT INTO objects VALUES('webhooks','w1',1,'{"id":"w1","url":"https://h.test/\"function.version.x","types":["function.version.ready","app.release.live"]}')`,
		`INSERT INTO objects VALUES('operations','o1',1,'{"id":"o1","tool":"domain_add","state":"failed","args":{"sub":"api","function":"demo"}}')`,
		`INSERT INTO site VALUES('quota_warnings','1','{"functions":true,"vcpu":true}')`,
		`INSERT INTO events(tenant,at,type,data) VALUES(1,2,'quota.warning','{"dimension":"function_gb","used":19,"limit":20}')`,
		`INSERT INTO site VALUES('functions','version','{"version":9}')`,
		`INSERT INTO site VALUES('function_hosts','fn-lab','{"name":"fn-lab"}')`,
		`INSERT INTO site VALUES('function_host_keys','fn-lab','{"fingerprint":"x"}')`,
		`INSERT INTO events(tenant,at,type,data) VALUES(1,1,'function.version.failed','{"function":"demo","version":"v5"}')`,
		`INSERT INTO audit(at,actor,tenant,tool,args,outcome) VALUES(1,'sub',1,'function_deploy','{}','ok')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	quota := obj(s.Tenants()[0]["quota"])
	if num(quota["services"]) != 3 || num(quota["service_gb"]) != 7 || quota["functions"] != nil || quota["function_gb"] != nil {
		t.Fatalf("quota = %v", quota)
	}
	if s.Get("services", "1-demo") == nil || s.Get("functions", "1-demo") != nil {
		t.Fatal("the function did not become a service")
	}
	if v := s.Get("service_versions", "1-demo-v5"); v["service"] != "1-demo" || v["function"] != nil {
		t.Fatalf("version = %v", v)
	}
	if l := s.Get("service_env_links", "abc"); l["service"] != "1-demo" || l["function"] != nil {
		t.Fatalf("link = %v", l)
	}
	if d := s.Get("domains", "d1"); d["service"] != "1-demo" || d["function"] != nil {
		t.Fatalf("domain = %v", d)
	}
	if d := s.Get("domains", "d2"); d["service"] != nil || integer(d["vmid"]) != 10100 {
		t.Fatalf("a machine domain changed: %v", d)
	}
	if r := s.Get("requests", "r1"); r["dimension"] != "service_gb" {
		t.Fatalf("request = %v", r)
	}
	if r := s.Get("requests", "r2"); r["dimension"] != "vcpu" {
		t.Fatalf("another request changed: %v", r)
	}
	if w := s.Get("webhooks", "w1"); fmt.Sprint(w["types"]) != "[service.version.ready app.release.live]" || w["url"] != `https://h.test/"function.version.x` {
		t.Fatalf("webhook = %v", w)
	}
	if a := obj(s.Get("operations", "o1")["args"]); a["service"] != "demo" || a["function"] != nil || a["sub"] != "api" {
		t.Fatalf("operation args = %v", a)
	}
	if w := s.SiteGet("quota_warnings", "1"); w["services"] != true || w["vcpu"] != true || w["functions"] != nil {
		t.Fatalf("quota warnings = %v", w)
	}
	if integer(obj(s.SiteGet("services", "version"))["version"]) != 9 || s.SiteGet("functions", "version") != nil {
		t.Fatal("the version counter did not move")
	}
	if s.SiteGet("service_hosts", "fn-lab") == nil || s.SiteGet("service_host_keys", "fn-lab") == nil {
		t.Fatal("the host rows did not move")
	}
	ev := s.Rows("SELECT type, data FROM events ORDER BY at")
	if len(ev) != 2 || ev[0]["type"] != "service.version.failed" || !strings.Contains(str(ev[0]["data"]), `"service":"demo"`) || !strings.Contains(str(ev[1]["data"]), `"dimension":"service_gb"`) {
		t.Fatalf("events = %v", ev)
	}
	if a := s.Rows("SELECT tool FROM audit"); len(a) != 1 || a[0]["tool"] != "function_deploy" {
		t.Fatalf("the audit log changed: %v", a)
	}
}

// Migration 4 renamed the fields a stored idempotency fingerprint hashes. Schema 5
// hashes them again, so a retry with the same key and the new names is a reuse,
// not a conflict (#922).
func TestSchemaFiveRecomputesRenamedFingerprints(t *testing.T) {
	path := atVersion(t, 3)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	oldQuota := digest(string(encoded(D{"dimension": "function_gb", "amount": 9, "reason": "demo"})))
	oldOp := digest(string(encoded([]any{"domain_add", D{"sub": "api", "function": "demo"}})))
	otherOp := digest(string(encoded([]any{"domain_add", D{"sub": "web"}})))
	for _, q := range []string{
		`INSERT INTO objects VALUES('requests','r1',1,'{"id":"r1","kind":"quota","dimension":"function_gb","amount":9,"reason":"demo","until":null,"idempotency_key":"k1","fingerprint":"` + oldQuota + `"}')`,
		`INSERT INTO objects VALUES('operations','o1',1,'{"id":"o1","tool":"domain_add","args":{"sub":"api","function":"demo"},"idempotency_key":"k2","fingerprint":"` + oldOp + `"}')`,
		`INSERT INTO objects VALUES('operations','o2',1,'{"id":"o2","tool":"domain_add","args":{"sub":"web"},"idempotency_key":"k3","fingerprint":"` + otherOp + `"}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := digest(string(encoded(D{"dimension": "service_gb", "amount": 9, "reason": "demo"}))); s.Get("requests", "r1")["fingerprint"] != want {
		t.Fatalf("quota request = %v", s.Get("requests", "r1"))
	}
	// Schema 7 renames the tool after this, and hashes the new name.
	if want := digest(string(encoded([]any{"domain_create", D{"sub": "api", "service": "demo"}}))); s.Get("operations", "o1")["fingerprint"] != want {
		t.Fatalf("operation = %v", s.Get("operations", "o1"))
	}
	if want := digest(string(encoded([]any{"domain_create", D{"sub": "web"}}))); s.Get("operations", "o2")["fingerprint"] != want {
		t.Fatal("an operation without a service took another fingerprint than its own names give")
	}
}

// Schema 7 gives stored operations the names of the one tool vocabulary
// (#1490): the tool, the arguments that were renamed, and the fingerprint
// that hashes both. A plugin's operation, an operation whose names did not
// change and the audit log stay as they were.
func TestSchemaSevenRenamesStoredOperations(t *testing.T) {
	path := atVersion(t, 6)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	print := func(tool string, args D) string { return digest(string(encoded([]any{tool, args}))) }
	create := `{"id":"o6","tool":"machine_create","state":"failed","args":{"name":"web","image":"ubuntu-24.04"},"idempotency_key":"k6","fingerprint":"` + print("machine_create", D{"name": "web", "image": "ubuntu-24.04"}) + `"}`
	plugin := `{"id":"o7","tool":"port_open","state":"failed","plugin":{"name":"ports"},"args":{"id":"x"}}`
	for _, q := range []string{
		`INSERT INTO objects VALUES('operations','o1',1,'{"id":"o1","tool":"domain_remove","state":"failed","args":{"name":"a.alice.example"},"idempotency_key":"k1","fingerprint":"` + print("domain_remove", D{"name": "a.alice.example"}) + `"}')`,
		`INSERT INTO objects VALUES('operations','o2',1,'{"id":"o2","tool":"machine_media","state":"succeeded","args":{"machine":"win","action":"eject","iso":"netinst"}}')`,
		`INSERT INTO objects VALUES('operations','o3',1,'{"id":"o3","tool":"machine_media","state":"failed","args":{"machine":"win","action":"insert","iso":"netinst"}}')`,
		`INSERT INTO objects VALUES('operations','o4',1,'{"id":"o4","tool":"port_close","state":"failed","args":{"id":"1-20011-tcp"}}')`,
		`INSERT INTO objects VALUES('operations','o5',1,'{"id":"o5","tool":"machine_resize","state":"succeeded","args":{"machine":"web","memory_mb":4096}}')`,
		// Run once since it was submitted: the bound machine replaced its name,
		// so the stored arguments no longer give the fingerprint.
		`INSERT INTO objects VALUES('operations','o8',1,'{"id":"o8","tool":"machine_resize","state":"failed","args":{"machine":"10100","memory_mb":4096},"idempotency_key":"k8","fingerprint":"` + print("machine_resize", D{"machine": "web", "memory_mb": 4096}) + `"}')`,
		`INSERT INTO objects VALUES('operations','o6',1,'` + create + `')`,
		`INSERT INTO objects VALUES('operations','o7',1,'` + plugin + `')`,
		`INSERT INTO audit(at,actor,tenant,tool,args,outcome) VALUES(1,'sub',1,'port_close','{"id":"1-20011-tcp"}','queued')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	db.Close()
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]D{
		"o1": {"tool": "domain_delete", "args": D{"domain": "a.alice.example"}, "fingerprint": print("domain_delete", D{"domain": "a.alice.example"})},
		"o2": {"tool": "machine_iso_detach", "args": D{"machine": "win"}},
		"o3": {"tool": "machine_iso_attach", "args": D{"machine": "win", "iso": "netinst"}},
		"o4": {"tool": "port_delete", "args": D{"port_id": "1-20011-tcp"}},
		"o5": {"tool": "machine_update", "args": D{"machine": "web", "memory_mb": 4096}},
		"o8": {"tool": "machine_update", "args": D{"machine": "10100", "memory_mb": 4096}, "fingerprint": print("machine_resize", D{"machine": "web", "memory_mb": 4096})},
	} {
		got := s.Get("operations", id)
		if got["tool"] != want["tool"] || !equal(got["args"], want["args"]) || got["fingerprint"] != want["fingerprint"] {
			t.Errorf("%s = %s", id, encoded(got))
		}
	}
	var data string
	for id, want := range map[string]string{"o6": create, "o7": plugin} {
		must(s.DB.QueryRow(`SELECT data FROM objects WHERE kind='operations' AND id=?`, id).Scan(&data))
		if data != want {
			t.Errorf("%s changed: %s", id, data)
		}
	}
	if rows := s.Rows("SELECT tool,args FROM audit"); len(rows) != 1 || rows[0]["tool"] != "port_close" || rows[0]["args"] != `{"id":"1-20011-tcp"}` {
		t.Errorf("the audit log changed: %v", rows)
	}
	// Every name the tables rename is one this release has, and every name
	// that was renamed is in the tables.
	// A tool a later release removed keeps its schema 7 name: usage_get
	// folded into tenant_list (#2009).
	removedLater := map[string]string{"usage_get": "tenant_list",
		"machine_access_update": "access_update", "database_access_update": "access_update", "env_access_update": "access_update",
		// The service tools became app tools (#2009, item 10).
		"service_logs_get": "app_logs_get", "service_delete": "app_delete"}
	for old, now := range schema7Tools {
		if later, ok := removedLater[now]; ok {
			if coreTools[now] || renamedTools[old] != later {
				t.Errorf("schema7Tools: %s to %s, which %s replaced", old, now, later)
			}
			continue
		}
		if !coreTools[now] || coreTools[old] {
			t.Errorf("schema7Tools: %s to %s", old, now)
		}
		if renamedTools[old] != now {
			t.Errorf("schema7Tools and renamedTools disagree on %s", old)
		}
	}
	for tool, keys := range schema7Args {
		if later, ok := removedLater[tool]; ok {
			tool = later
		}
		if tool == "service_deploy" {
			// Now app_create with image, which names the app in name.
			continue
		}
		properties := obj(obj(find(dicts(Contract["tools"]), func(d D) bool { return d["name"] == tool })["inputSchema"])["properties"])
		for old, now := range keys {
			if properties[now] == nil || properties[old] != nil {
				t.Errorf("schema7Args: %s has %s to %s, and the contract disagrees", tool, old, now)
			}
		}
	}
}

// An operation that failed under an old name runs again under the new one:
// a retry after the upgrade is not refused as a tool carrel no longer runs.
func TestAnOperationRenamedBySchemaSevenRetries(t *testing.T) {
	p, _ := fixture(t)
	seedMachine(p, "dev", 10100)
	p.Store.Put("ports", "1-20011-tcp", 1, D{"id": "1-20011-tcp", "vmid": 10100, "public_port": 20011, "port": 8080, "proto": "tcp"})
	p.Store.Put("operations", "old", 1, D{"id": "old", "tenant_n": 1, "tool": "port_close", "args": D{"id": "1-20011-tcp"}, "who": person("alice", false), "state": "failed", "error": D{"code": "unavailable", "message": "the node did not answer"}})
	alice := person("alice", false)
	assertCode(t, p.Execute(context.Background(), "operation_retry", D{"operation_id": "old", "wait_seconds": 0}, alice), "conflict")

	tx, err := p.Store.DB.Begin()
	must(err)
	must(schema7RenameOperations(tx))
	must(tx.Commit())
	runQueue(p)
	assertOK(t, p.Execute(context.Background(), "operation_retry", D{"operation_id": "old", "wait_seconds": 0}, alice))
	op := awaitState(t, p, "old", "succeeded")
	if op["tool"] != "port_delete" || p.Store.Get("ports", "1-20011-tcp") != nil {
		t.Fatalf("the retried operation: %s", encoded(op))
	}
}
