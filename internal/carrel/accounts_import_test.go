package carrel

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// importAdmin is an accounts site with an active admin, and a call as them.
func importAdmin(t *testing.T) (*App, func(string, D) D) {
	t.Helper()
	app := accountsApp(t)
	s := app.Platform.Store
	_, err := InviteAccount(s, app.Platform.Config, "alice", true)
	must(err)
	alice := accountByName(s, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	return app, func(tool string, args D) D { return app.Call(t.Context(), tool, args, admin) }
}

func peopleRows(n int) []any {
	rows := []any{}
	for i := range n {
		rows = append(rows, D{"username": fmt.Sprintf("p%02d", i), "name": fmt.Sprintf("Person %d", i), "email": fmt.Sprintf("p%02d@example.test", i)})
	}
	return rows
}

func importAudits(s *Store, tool string) int {
	return integer(s.Rows("SELECT count(*) AS n FROM audit WHERE tool=?", tool)[0]["n"])
}

func tokenOf(link string) string {
	_, token, _ := strings.Cut(link, "#")
	return token
}

// 80 people in one call: each an invited account with its own link, a tenant
// with the batch's quota, the group and one audit entry; the links work, and
// the same list again changes nothing.
func TestAccountImportInvitesABatch(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	app, call := importAdmin(t)
	s := app.Platform.Store
	if r := call("group_create", D{"group": "yuanta"}); !boolean(r["ok"]) {
		t.Fatalf("group: %v", r)
	}
	args := D{"accounts": peopleRows(80), "group": "yuanta", "quota": D{"vcpu": 4, "memory_mb": 8192, "machines": 1}}
	plan := call("account_import", merge(args, D{"dry_run": true}))
	if !boolean(plan["ok"]) || len(arr(plan["problems"])) != 0 || len(arr(plan["accounts"])) != 80 || accountByName(s, "p00") != nil {
		t.Fatalf("dry run: %v", plan)
	}
	before := importAudits(s, "account_create")
	r := call("account_import", args)
	if !boolean(r["ok"]) || integer(r["created"]) != 80 {
		t.Fatalf("import: %v", r)
	}
	if got := importAudits(s, "account_create") - before; got != 80 {
		t.Fatalf("%d audit entries for 80 accounts", got)
	}
	if at := integer(r["expires_at"]); at < int(time.Now().Unix())+7*24*3600-60 {
		t.Fatalf("a batch link lives 7 days: %v", r["expires_at"])
	}
	links := map[string]bool{}
	for _, row := range dicts(r["accounts"]) {
		link := str(row["invite_url"])
		if !strings.HasPrefix(link, "https://carrel.test/accounts/invite#") || links[link] {
			t.Fatalf("link: %v", row)
		}
		links[link] = true
		acct := accountByName(s, str(row["username"]))
		if acct["state"] != accountInvited || !contains(stringList(acct["groups"]), "yuanta") || boolean(acct["admin"]) || acct["email"] != row["email"] {
			t.Fatalf("account: %v", acct)
		}
		tenant := s.Tenant("user:" + str(acct["sub"]))
		if tenant == nil || tenant["slug"] != row["tenant"] {
			t.Fatalf("tenant of %v: %v", row, tenant)
		}
		q := obj(tenant["quota"])
		if integer(q["vcpu"]) != 4 || integer(q["memory_mb"]) != 8192 || integer(q["machines"]) != 1 || integer(q["disk_gb"]) != integer(DefaultQuota["disk_gb"]) {
			t.Fatalf("quota: %v", q)
		}
	}
	// The links are in the answer only: not in the audit and not in the log.
	audit := string(encoded(s.Rows("SELECT * FROM audit")))
	for link := range links {
		if token := tokenOf(link); strings.Contains(audit, token) || strings.Contains(logs.String(), token) {
			t.Fatal("an invite token is in the audit or the log")
		}
	}
	// 2 people use their links and sign in.
	for _, row := range dicts(r["accounts"])[:2] {
		code, out := postJSON(app, "/accounts/invite", D{"token": tokenOf(str(row["invite_url"])), "password": "correct horse battery"}, "")
		if code != 200 || accountByName(s, str(row["username"]))["state"] != accountActive {
			t.Fatalf("invite of %v: %d %v", row["username"], code, out)
		}
	}
	list := call("account_list", D{})
	for _, a := range dicts(list["accounts"]) {
		if a["username"] == "alice" {
			continue
		}
		if waiting := a["state"] == accountInvited; waiting != (a["invite_expires_at"] != nil) {
			t.Fatalf("invite_expires_at: %v", a)
		}
	}
	// The same list again: every row is taken and nothing changes.
	accounts, audits, invites := len(s.SiteRows(accountKind)), importAudits(s, "account_create"), s.Rows("SELECT count(*) AS n FROM oauth WHERE kind='account_invite'")[0]["n"]
	again := call("account_import", args)
	problems := dicts(obj(again["error"])["problems"])
	if boolean(again["ok"]) || len(problems) != 80 || problems[0]["code"] != "taken" {
		t.Fatalf("rerun: %v", again)
	}
	if len(s.SiteRows(accountKind)) != accounts || importAudits(s, "account_create") != audits || s.Rows("SELECT count(*) AS n FROM oauth WHERE kind='account_invite'")[0]["n"] != invites {
		t.Fatal("a refused rerun changed something")
	}
	if strings.Contains(string(encoded(again)), "invite#") {
		t.Fatalf("a refusal carries a link: %v", again)
	}
}

// Each row problem is reported by the dry run, and the batch is refused whole.
func TestAccountImportReportsEveryRowProblem(t *testing.T) {
	app, call := importAdmin(t)
	s := app.Platform.Store
	s.Transaction(func(tx *Store) { tx.Register("user:someone", "taken-slug") })
	rows := []any{
		D{"username": "good"},
		D{"username": "Bad Name"},
		D{"username": "good"},
		D{"username": "alice"},
		D{"username": "root"},
		D{"username": "0digit"},
		D{"username": "a.b"},
		D{"username": "a-b"},
		D{"username": "taken-slug"},
		D{"username": "longname", "name": strings.Repeat("x", 129)},
		D{"username": "mail", "email": "not an address"},
		D{"username": strings.Repeat("l", 40)},
	}
	want := []string{"invalid_username", "duplicate", "taken", "taken", "bad_slug", "duplicate_slug", "slug_taken", "invalid_name", "invalid_email", "bad_slug"}
	codes := func(problems []D) []string {
		out := []string{}
		for _, p := range problems {
			out = append(out, str(p["code"]))
		}
		return out
	}
	plan := call("account_import", D{"accounts": rows, "dry_run": true})
	if got := codes(dicts(plan["problems"])); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("problems %v, want %v: %v", got, want, plan)
	}
	accounts := len(s.SiteRows(accountKind))
	r := call("account_import", D{"accounts": rows})
	if boolean(r["ok"]) || obj(r["error"])["code"] != "conflict" || strings.Join(codes(dicts(obj(r["error"])["problems"])), ",") != strings.Join(want, ",") {
		t.Fatalf("import: %v", r)
	}
	if len(s.SiteRows(accountKind)) != accounts || accountByName(s, "good") != nil || s.Tenant("user:good") != nil {
		t.Fatal("a refused batch created something")
	}
}

// The batch's options and its caller are checked before anything is made.
func TestAccountImportRefusals(t *testing.T) {
	app, call := importAdmin(t)
	s := app.Platform.Store
	call("group_create", D{"group": "class"})
	one := []any{D{"username": "bob"}}
	for name, args := range map[string]D{
		"admins group":      {"accounts": one, "group": "admins"},
		"missing group":     {"accounts": one, "group": "nobody"},
		"unknown dimension": {"accounts": one, "quota": D{"wings": 2}},
		"negative quota":    {"accounts": one, "quota": D{"vcpu": -1}},
		"fraction quota":    {"accounts": one, "quota": D{"vcpu": 1.5}},
		"over the plan":     {"accounts": one, "quota": D{"public_ports": 11}},
		"no days":           {"accounts": one, "link_days": 0},
		"too many days":     {"accounts": one, "link_days": 31},
		"no rows":           {"accounts": []any{}},
		"too many rows":     {"accounts": peopleRows(101)},
	} {
		for _, dry := range []bool{true, false} {
			r := call("account_import", merge(args, D{"dry_run": dry}))
			if boolean(r["ok"]) && len(arr(r["problems"])) == 0 {
				t.Errorf("%s (dry_run %v) was accepted: %v", name, dry, r)
			}
		}
	}
	if accountByName(s, "bob") != nil {
		t.Fatal("a refused batch made bob")
	}
	member := D{"sub": "x", "username": "x", "admin": false, "projects": []string{}}
	if r := app.Call(t.Context(), "account_import", D{"accounts": one}, member); boolean(r["ok"]) || accountByName(s, "bob") != nil {
		t.Fatalf("a member imports: %v", r)
	}
	other, _ := noMachinesApp(t)
	r := other.Call(t.Context(), "account_import", D{"accounts": one}, person("carol", true))
	if e := obj(r["error"]); e["code"] != "unsupported" {
		t.Fatalf("issuer site: %v", r)
	}
	// Tenant serials end at 254: a batch that would pass the end is refused whole.
	s.Exec("UPDATE sqlite_sequence SET seq=252 WHERE name='tenants'")
	if len(s.Rows("SELECT seq FROM sqlite_sequence WHERE name='tenants'")) == 0 {
		s.Exec("INSERT INTO sqlite_sequence(name,seq) VALUES('tenants',252)")
	}
	if plan := call("account_import", D{"accounts": peopleRows(3), "dry_run": true}); integer(plan["tenants_left"]) != 2 {
		t.Fatalf("tenants_left: %v", plan)
	}
	if r := call("account_import", D{"accounts": peopleRows(3)}); boolean(r["ok"]) || obj(r["error"])["code"] != "quota_exceeded" || accountByName(s, "p00") != nil {
		t.Fatalf("past the serials: %v", r)
	}
}

// renew gives a new link to the rows that have not signed in, skips the ones
// that did, and refuses the rest.
func TestAccountImportRenewsUnusedLinks(t *testing.T) {
	app, call := importAdmin(t)
	s := app.Platform.Store
	r := call("account_import", D{"accounts": peopleRows(3), "quota": D{"vcpu": 2}})
	first := dicts(r["accounts"])
	if code, out := postJSON(app, "/accounts/invite", D{"token": tokenOf(str(first[0]["invite_url"])), "password": "correct horse battery"}, ""); code != 200 {
		t.Fatalf("invite: %v", out)
	}
	call("account_revoke", D{"username": "p02"})
	rows := append(peopleRows(3), D{"username": "newcomer"})
	if plan := call("account_import", D{"accounts": rows, "renew": true, "dry_run": true}); len(arr(plan["problems"])) != 1 || dicts(plan["problems"])[0]["username"] != "p02" {
		t.Fatalf("a revoked account is not renewed: %v", plan)
	}
	rows = append(peopleRows(2), D{"username": "newcomer"})
	again := call("account_import", D{"accounts": rows, "renew": true, "link_days": 14})
	if !boolean(again["ok"]) || integer(again["renewed"]) != 1 || integer(again["skipped"]) != 1 || integer(again["created"]) != 1 {
		t.Fatalf("renew: %v", again)
	}
	got := dicts(again["accounts"])
	if got[0]["action"] != "skip" || got[0]["invite_url"] != nil || got[1]["action"] != "renew" {
		t.Fatalf("rows: %v", got)
	}
	// p01's old link stopped and its new one works; its tenant is the same.
	if code, _ := postJSON(app, "/accounts/invite", D{"token": tokenOf(str(first[1]["invite_url"])), "password": "correct horse battery"}, ""); code == 200 {
		t.Fatal("the old link still works")
	}
	if code, out := postJSON(app, "/accounts/invite", D{"token": tokenOf(str(got[1]["invite_url"])), "password": "correct horse battery"}, ""); code != 200 {
		t.Fatalf("new link: %v", out)
	}
	if got[1]["tenant"] != first[1]["tenant"] || len(s.Tenants()) != 4 {
		t.Fatalf("tenants: %v %v", got[1], s.Tenants())
	}
	// An invitation that makes an admin is not replaced by a batch link.
	call("account_create", D{"username": "boss", "admin": true})
	if plan := call("account_import", D{"accounts": []any{D{"username": "boss"}}, "renew": true, "dry_run": true}); len(arr(plan["problems"])) != 1 {
		t.Fatalf("admin invitation: %v", plan)
	}
}
