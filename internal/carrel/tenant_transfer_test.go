package carrel

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// transferSite is the partner site of #1857: Carrel accounts, the person's
// old tenant hhh1715 (n 1) under an issuer's sign-in nobody can use, with a
// running machine, and their new account jay with the empty tenant its
// first call made.
type transferSite struct {
	p     *Platform
	b     *fakeBackend
	app   *App
	admin D
	jay   D
}

func newTransferSite(t *testing.T) *transferSite {
	t.Helper()
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	s.Register("user:github-4711", "hhh1715")
	b := &fakeBackend{inventory: baseInventory()}
	p := NewPlatform(s, b, Config{Origin: "https://carrel.test", PublicAddress: "140.113.60.184",
		Nodes: []NodeConfig{{Name: "carrel01", Target: "carrel-node"}}}.WithDefaults())
	p.sshProbe = func(context.Context, D) bool { return false }
	t.Cleanup(func() { p.Close(); s.DB.Close() })
	_, err = InviteAccount(s, p.Config, "alice", true)
	must(err)
	alice := accountByName(s, "alice")
	var jay D
	s.Transaction(func(tx *Store) {
		jay = newAccount(tx, "", "jay", accountActive, false).D
		tx.SitePut(accountKind, str(jay["sub"]), jay)
	})
	m := seedMachine(p, "web", 10100)
	m["ssh_user_ca"], m["ca_principals"] = "ssh-ed25519 AAAA ca", []any{"hhh1715"}
	s.Put("machines", 10100, 1, m)
	site := &transferSite{p: p, b: b, app: NewApp(p, nil),
		admin: D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}},
		jay:   D{"sub": jay["sub"], "username": "jay", "admin": false, "projects": []string{}}}
	// jay's first call registers the tenant jay.
	assertOK(t, site.call("whoami", D{}, site.jay))
	if s.Tenant("user:"+str(jay["sub"])) == nil {
		t.Fatal("jay has no tenant")
	}
	return site
}

func (x *transferSite) call(tool string, args, who D) D {
	return x.app.Call(context.Background(), tool, args, who)
}

func (x *transferSite) tenants() string { return string(encoded(x.p.Store.Tenants())) }

func transferAudits(s *Store, tool string) []D {
	return s.Rows("SELECT * FROM audit WHERE tool=? ORDER BY id", tool)
}

// The case of #1857: a dry run shows the move and changes nothing; the move
// needs confirm; then jay sees the machine in a tenant that kept its name,
// its address and its machine, jay's empty tenant is parked, and the audit
// records both owners.
func TestTenantTransferHandsTheOldTenantToTheNewAccount(t *testing.T) {
	x := newTransferSite(t)
	s := x.p.Store
	args := D{"tenant": "hhh1715", "account": "jay", "replace_empty": true}
	// What Carrel keeps about jay's tenant is not something it holds.
	jayN := integer(s.Tenant("user:" + str(x.jay["sub"]))["n"])
	s.Put("storage_usage", "jay", jayN, D{"id": "jay", "bytes": 0})
	s.Put("netbox_sync", "jay", jayN, D{"id": "jay"})
	s.Put("certificates", "jay", jayN, D{"id": "jay"})
	s.Put("operations", "done", jayN, D{"id": "done", "tenant_n": jayN, "state": "failed"})
	s.SitePut(errorKind, "e1", D{"id": "e1", "tenant_n": jayN})
	before := x.tenants()
	plan := x.call("tenant_transfer", merge(args, D{"dry_run": true}), x.admin)
	assertOK(t, plan)
	if !boolean(plan["dry_run"]) || integer(obj(plan["holdings"])["machines"]) != 1 || obj(plan["replaced"])["tenant"] != "jay" || !equal(obj(plan["follow_up"])["machines"], []any{"web"}) {
		t.Fatalf("plan: %s", encoded(plan))
	}
	if x.tenants() != before {
		t.Fatal("the dry run changed a tenant")
	}
	if len(transferAudits(s, "tenant_transfer")) != 1 || len(transferAudits(s, "tenant_transfer_owner")) != 0 {
		t.Fatal("the dry run is audited and moves nothing")
	}
	assertCode(t, x.call("tenant_transfer", args, x.admin), "confirmation_required")
	assertCode(t, x.call("tenant_transfer", merge(args, D{"confirm": "jay"}), x.admin), "confirmation_required")
	if x.tenants() != before {
		t.Fatal("an unconfirmed move changed a tenant")
	}
	reconciles := x.b.count("reconcile")
	r := x.call("tenant_transfer", merge(args, D{"confirm": "hhh1715"}), x.admin)
	assertOK(t, r)
	if boolean(r["dry_run"]) || r["from_subject"] != "user:github-4711" {
		t.Fatalf("move: %s", encoded(r))
	}
	jaySubject := "user:" + str(x.jay["sub"])
	moved := s.Tenant(jaySubject)
	if moved == nil || moved["slug"] != "hhh1715" || integer(moved["n"]) != 1 || moved["status"] != "active" {
		t.Fatalf("moved tenant: %v", moved)
	}
	parked := s.Tenant("user:github-4711")
	if parked == nil || parked["slug"] != "jay" || parked["status"] != "suspended" {
		t.Fatalf("parked tenant: %v", parked)
	}
	if x.b.count("reconcile") <= reconciles {
		t.Fatal("the nodes were not told")
	}
	list := x.call("machine_list", D{}, x.jay)
	assertOK(t, list)
	ms := dicts(list["machines"])
	if len(ms) != 1 || ms[0]["name"] != "web" {
		t.Fatalf("jay's machines: %s", encoded(list))
	}
	if m := s.Get("machines", "10100"); m["ip"] != "10.200.1.10" || integer(m["tenant_n"]) != 1 {
		t.Fatalf("the machine moved: %v", m)
	}
	who := x.call("whoami", D{}, x.jay)
	if who["default_tenant"] != "hhh1715" || len(arr(who["tenants"])) != 1 {
		t.Fatalf("whoami: %s", encoded(who))
	}
	owner := transferAudits(s, "tenant_transfer_owner")
	replaced := transferAudits(s, "tenant_transfer_replaced")
	if len(owner) != 1 || integer(owner[0]["tenant"]) != 1 || owner[0]["actor"] != x.admin["sub"] || len(replaced) != 1 || integer(replaced[0]["tenant"]) != integer(parked["n"]) {
		t.Fatalf("audit: %v %v", owner, replaced)
	}
	if d := decode(str(owner[0]["args"])); d["subject_before"] != "user:github-4711" || d["subject"] != jaySubject {
		t.Fatalf("audit args: %v", d)
	}
	// The same call again: the tenant is jay's now.
	assertCode(t, x.call("tenant_transfer", merge(args, D{"confirm": "hhh1715"}), x.admin), "conflict")
}

// An account with no tenant yet takes the tenant without replace_empty, and
// the old sign-in's short-lived links end.
func TestTenantTransferToAnAccountWithoutTenant(t *testing.T) {
	x := newTransferSite(t)
	s := x.p.Store
	var kim D
	s.Transaction(func(tx *Store) {
		kim = newAccount(tx, "", "kim", accountInvited, false).D
		tx.SitePut(accountKind, str(kim["sub"]), kim)
	})
	s.Put("consoles", "old", 1, D{"id": "old", "tenant_n": 1, "vmid": 10100, "sub": "github-4711", "expires": now() + 60})
	s.Put("consoles", "admin", 1, D{"id": "admin", "tenant_n": 1, "vmid": 10100, "sub": x.admin["sub"], "expires": now() + 60})
	r := x.call("tenant_transfer", D{"tenant": "hhh1715", "account": "kim", "confirm": "hhh1715"}, x.admin)
	assertOK(t, r)
	if r["replaced"] != nil || obj(s.Tenant("user:" + str(kim["sub"])))["slug"] != "hhh1715" || s.Tenant("user:github-4711") != nil {
		t.Fatalf("move: %s %s", encoded(r), x.tenants())
	}
	if s.Get("consoles", "old") != nil || s.Get("consoles", "admin") == nil {
		t.Fatal("links: the old owner's go, others stay")
	}
}

// Every refusal leaves every tenant as it was.
func TestTenantTransferRefusals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(x *transferSite)
		who   func(x *transferSite) D
		args  D
		code  string
		msg   string
	}{
		{name: "not an admin", who: func(x *transferSite) D { return x.jay }, code: "forbidden", msg: "admin"},
		{name: "no such tenant", args: D{"tenant": "nobody"}, code: "not_found", msg: "Tenant not found"},
		{name: "project tenant", setup: func(x *transferSite) { x.p.Store.Register("winlab-projects/lab", "lab") }, args: D{"tenant": "lab"}, code: "conflict", msg: "project tenant"},
		{name: "root tenant", setup: func(x *transferSite) { x.p.Store.Register("user:"+str(rootCaller["sub"]), "root") }, args: D{"tenant": "root"}, code: "conflict", msg: "root tenant"},
		{name: "suspended tenant", setup: func(x *transferSite) { x.p.Store.Exec("UPDATE tenants SET status='suspended' WHERE n=1") }, code: "conflict", msg: "suspended"},
		{name: "its account still signs in", setup: func(x *transferSite) {
			x.p.Store.Transaction(func(tx *Store) {
				a := newAccount(tx, "", "hhh1715", accountActive, false).D
				tx.SitePut(accountKind, str(a["sub"]), a)
				tx.Exec("UPDATE tenants SET subject=? WHERE n=1", "user:"+str(a["sub"]))
			})
		}, code: "conflict", msg: "can still sign in"},
		{name: "no such account", args: D{"account": "nobody"}, code: "not_found", msg: "No account"},
		{name: "root account", args: D{"account": "root"}, code: "conflict", msg: "root keeps"},
		{name: "revoked account", setup: func(x *transferSite) {
			a := accountByName(x.p.Store, "jay")
			a["state"] = accountRevoked
			x.p.Store.SitePut(accountKind, str(a["sub"]), a)
		}, code: "conflict", msg: "is revoked"},
		{name: "already the account's", setup: func(x *transferSite) {}, args: D{"tenant": "jay"}, code: "conflict", msg: "can still sign in"},
		{name: "the account has a tenant", args: D{"replace_empty": false}, code: "conflict", msg: "pass replace_empty"},
		{name: "the account's tenant holds a key", setup: func(x *transferSite) {
			n := integer(x.p.Store.Tenant("user:" + str(x.jay["sub"]))["n"])
			x.p.Store.Put("ssh_keys", "k1", n, D{"id": "k1", "name": "laptop"})
		}, code: "conflict", msg: "still holds"},
		{name: "the account's tenant runs an operation", setup: func(x *transferSite) {
			n := integer(x.p.Store.Tenant("user:" + str(x.jay["sub"]))["n"])
			x.p.Store.Put("operations", "op1", n, D{"id": "op1", "tenant_n": n, "state": "queued"})
		}, code: "conflict", msg: "still holds"},
		{name: "unfinished operation", setup: func(x *transferSite) {
			x.p.Store.Put("operations", "op2", 1, D{"id": "op2", "tenant_n": 1, "state": "running"})
		}, code: "conflict", msg: "unfinished operations"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTransferSite(t)
			if tc.setup != nil {
				tc.setup(x)
			}
			who := x.admin
			if tc.who != nil {
				who = tc.who(x)
			}
			args := merge(D{"tenant": "hhh1715", "account": "jay", "replace_empty": true, "confirm": "hhh1715"}, tc.args)
			before := x.tenants()
			for _, dry := range []bool{true, false} {
				a := merge(args, D{"dry_run": dry})
				if dry {
					delete(a, "confirm")
				}
				r := x.call("tenant_transfer", a, who)
				assertCode(t, r, tc.code)
				if m := str(obj(r["error"])["message"]); !strings.Contains(m, tc.msg) {
					t.Fatalf("refused for another reason: %s", m)
				}
			}
			if x.tenants() != before {
				t.Fatalf("a refusal changed a tenant: %s", x.tenants())
			}
			if len(transferAudits(x.p.Store, "tenant_transfer_owner")) != 0 {
				t.Fatal("a refusal recorded a move")
			}
		})
	}
}

// A site with an issuer has no Carrel accounts to hand a tenant to.
func TestTenantTransferNeedsCarrelAccounts(t *testing.T) {
	p, _ := fixture(t)
	r := NewApp(p, nil).Call(context.Background(), "tenant_transfer", D{"tenant": "alice", "account": "bob", "dry_run": true}, person("admin", true))
	assertCode(t, r, "unsupported")
}

// The keys that come with the tenant (#34 in the backlog): a key an admin
// saved in the old tenant goes on the new owner's later machines, and keys
// on the machines stay, though machine_get shows none. The dry run and the
// owner's audit_list name each one by fingerprint and who saved it.
func TestTenantTransferListsTheKeysThatComeWithIt(t *testing.T) {
	x := newTransferSite(t)
	s := x.p.Store
	adminKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIATestAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA admin@laptop"
	oldKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIGoldenGoldenGoldenGoldenGoldenGoldenGoldAAA hhh"
	s.Put("keys", "1-a1", 1, D{"id": "a1", "key": adminKey, "by": "alice"})
	m := s.Get("machines", "10100")
	m["ssh_keys"] = []any{oldKey, adminKey, adminKey + " again"}
	s.Put("machines", 10100, 1, m)
	adminPrint := keyFingerprint(strings.Fields(adminKey)[1])
	check := func(where string, keys D) {
		t.Helper()
		saved, machines := dicts(keys["saved"]), dicts(keys["machines"])
		if len(saved) != 1 || saved[0]["id"] != "a1" || saved[0]["by"] != "alice" || saved[0]["fingerprint"] != adminPrint || saved[0]["type"] != "ssh-ed25519" {
			t.Fatalf("%s saved keys: %s", where, encoded(keys))
		}
		if len(machines) != 1 || machines[0]["machine"] != "web" || len(dicts(machines[0]["keys"])) != 2 || dicts(machines[0]["keys"])[1]["fingerprint"] != adminPrint {
			t.Fatalf("%s machine keys: %s", where, encoded(keys))
		}
		if strings.Contains(string(encoded(keys)), "AAAAC3") {
			t.Fatalf("%s shows a whole key: %s", where, encoded(keys))
		}
	}
	args := D{"tenant": "hhh1715", "account": "jay", "replace_empty": true}
	plan := x.call("tenant_transfer", merge(args, D{"dry_run": true}), x.admin)
	assertOK(t, plan)
	check("dry run", obj(plan["inherited_keys"]))
	if !strings.Contains(str(obj(plan["inherited_keys"])["next_step"]), "ssh_key_delete") {
		t.Fatalf("next step: %s", encoded(plan))
	}
	assertOK(t, x.call("tenant_transfer", merge(args, D{"confirm": "hhh1715"}), x.admin))
	log := x.call("audit_list", D{"detail": "full"}, x.jay)
	assertOK(t, log)
	entry := find(dicts(log["entries"]), func(e D) bool { return e["tool"] == "tenant_transfer_owner" })
	if entry == nil {
		t.Fatalf("jay's audit_list has no transfer: %s", encoded(log))
	}
	check("audit", obj(decode(str(entry["args"]))["inherited_keys"]))
}
