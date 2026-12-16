package carrel

import (
	"net/url"
	"strings"
	"testing"
)

// SHA-crypt strings from Drepper's specification and openssl passwd.
func TestShaCryptChecksTheInstallsHash(t *testing.T) {
	for _, h := range []string{
		"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1",
		"$5$saltstring$5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5",
		"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v.",
	} {
		if !checkPassword(h, "Hello world!") {
			t.Fatalf("%s does not match its password", h)
		}
		if checkPassword(h, "Hello world?") {
			t.Fatalf("%s matches another password", h)
		}
	}
	for _, h := range []string{"$y$j9T$abc$def", "$6$salt$short", "$6$rounds=10$salt$" + strings.Repeat("a", 86), "$1$salt$hash"} {
		if isShaCrypt(h) || checkPassword(h, "Hello world!") {
			t.Fatalf("%s is taken as a SHA-crypt string", h)
		}
	}
}

// The install's root account: an admin with the root password, that no tool
// revokes, invites anew or takes out of admins, and whose name nobody takes.
func TestTheRootAccountIsTheSitesOwn(t *testing.T) {
	app := accountsApp(t)
	s := app.Platform.Store
	ctx := t.Context()
	if _, err := SetRootPassword(s, app.Platform.Config, "short", false); err == nil {
		t.Fatal("a short password was taken")
	}
	if _, err := SetRootPassword(s, app.Platform.Config, "$y$j9T$abc$def", true); err == nil {
		t.Fatal("a yescrypt hash was taken")
	}
	hash := "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"
	r, err := SetRootPassword(s, app.Platform.Config, hash, true)
	must(err)
	root := accountByName(s, "root")
	if obj(r["account"])["root"] != true || root["state"] != accountActive || !boolean(root["admin"]) || !accountsOpen(s) {
		t.Fatalf("root: %v", root)
	}
	if !checkPassword(str(root["password"]), "Hello world!") {
		t.Fatal("root does not take the install's password")
	}
	_, err = InviteAccount(s, app.Platform.Config, "alice", true)
	must(err)
	s.Transaction(func(tx *Store) {
		a := accountByName(tx, "alice")
		a["state"], a["admin"] = accountActive, true
		tx.SitePut(accountKind, str(a["sub"]), a)
	})
	alice := D{"sub": accountByName(s, "alice")["sub"], "username": "alice", "admin": true, "projects": []string{}}
	call := func(tool string, args D) D { return app.Call(ctx, tool, args, alice) }
	for _, c := range []struct {
		tool string
		args D
	}{
		{"account_revoke", D{"username": "root"}},
		{"account_revoke", D{"username": "root", "dry_run": true}},
		{"account_reject", D{"username": "root"}},
		{"account_create", D{"username": "root"}},
		{"account_create", D{"username": "root", "dry_run": true}},
		{"group_update", D{"group": "admins", "remove": []any{"root"}}},
		{"group_update", D{"group": "admins", "remove": []any{"root"}, "dry_run": true}},
	} {
		if r := call(c.tool, c.args); boolean(r["ok"]) {
			t.Fatalf("%s %v: %v", c.tool, c.args, r)
		}
	}
	root = accountByName(s, "root")
	if root["state"] != accountActive || !boolean(root["admin"]) || str(root["password"]) != hash {
		t.Fatalf("root changed: %v", root)
	}
	// Other groups take root and let it go, as any account.
	if r := call("group_create", D{"group": "lab"}); !boolean(r["ok"]) {
		t.Fatalf("group: %v", r)
	}
	if r := call("group_update", D{"group": "lab", "add": []any{"root"}}); r["changed"] != true {
		t.Fatalf("add root to a group: %v", r)
	}
	if r := call("group_update", D{"group": "lab", "remove": []any{"root"}}); r["changed"] != true {
		t.Fatalf("remove root from a group: %v", r)
	}
	if r := call("account_approve", D{"username": "root"}); boolean(r["ok"]) {
		t.Fatalf("approve root: %v", r)
	}
	// Nobody else takes the name.
	if _, err := InviteAccount(s, app.Platform.Config, "rooted", false); err != nil {
		t.Fatal(err)
	}
	s.Transaction(func(tx *Store) {
		if p := attempt(func() { newAccount(tx, "", "root", accountPending, false) }); p == nil {
			t.Fatal("a second root was made")
		}
	})
	// A new password replaces the hash and ends root's tokens.
	s.OAuthPut("local_access", "t", D{"sub": root["sub"]}, 60)
	_, err = SetRootPassword(s, app.Platform.Config, "a long new password", false)
	must(err)
	root = accountByName(s, "root")
	if !strings.HasPrefix(str(root["password"]), "$argon2id$") || !checkPassword(str(root["password"]), "a long new password") || s.OAuthGet("local_access", "t") != nil {
		t.Fatalf("new password: %v", root)
	}
	other, _ := noMachinesApp(t)
	if _, err := SetRootPassword(other.Platform.Store, other.Platform.Config, "a long new password", false); err == nil {
		t.Fatal("an issuer site took a root password")
	}
}

// An account named root from before the name was kept loses what its holder
// gave it: the passkey, the groups and the profile (review of 2026-12-09).
func TestRootTakesOverAnOlderAccountOfThatName(t *testing.T) {
	app := accountsApp(t)
	s := app.Platform.Store
	s.Transaction(func(tx *Store) {
		a := D{"sub": "acct-old", "username": "root", "state": accountActive, "admin": false, "passkeys": `[{"id":"AAAA"}]`, "groups": []any{"lab"}, "email": "x@y.z", "signup_from": "f"}
		tx.SitePut(accountNameKind, "root", D{"sub": "acct-old"})
		tx.SitePut(accountKind, "acct-old", a)
	})
	_, err := SetRootPassword(s, app.Platform.Config, "a long enough password", false)
	must(err)
	root := accountByName(s, "root")
	if root["passkeys"] != "[]" || root["groups"] != nil || root["email"] != nil || root["signup_from"] != nil || !boolean(root["admin"]) || !boolean(root["root"]) {
		t.Fatalf("root kept the old holder's things: %v", root)
	}
	// A second run keeps what root itself has.
	s.Transaction(func(tx *Store) {
		root := accountByName(tx, "root")
		root["groups"] = []any{"lab"}
		tx.SitePut(accountKind, str(root["sub"]), root)
	})
	_, err = SetRootPassword(s, app.Platform.Config, "another long password", false)
	must(err)
	if len(stringList(accountByName(s, "root")["groups"])) != 1 {
		t.Fatalf("a second run dropped root's groups: %v", accountByName(s, "root"))
	}
}

// A crypt hash signs in once as it is, then gives way to argon2id.
func TestACryptHashBecomesArgon2idAtSignIn(t *testing.T) {
	app, client := providerSite(t)
	s := app.Platform.Store
	hash := "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"
	s.Transaction(func(tx *Store) {
		a := accountByName(tx, "alice")
		a["password"] = hash
		tx.SitePut(accountKind, str(a["sub"]), a)
	})
	id := str(obj(client["client"])["client_id"])
	if code, _, _ := passwordSignIn(t, app, authorizeQuery(id, url.Values{}), "Hello world?"); code != 400 || accountByName(s, "alice")["password"] != hash {
		t.Fatalf("a wrong password: %d", code)
	}
	if code, back, _ := passwordSignIn(t, app, authorizeQuery(id, url.Values{}), "Hello world!"); code != 200 || back.Query().Get("code") == "" {
		t.Fatalf("sign in with the crypt hash: %d %v", code, back.String())
	}
	got := str(accountByName(s, "alice")["password"])
	if !strings.HasPrefix(got, "$argon2id$") || !checkPassword(got, "Hello world!") {
		t.Fatalf("not rehashed: %q", got)
	}
}

// Root on the box and the root account reach one tenant, whoever came first,
// and the audit still tells them apart (#1792).
func TestRootOnTheBoxSharesTheRootAccountsTenant(t *testing.T) {
	web := func(s *Store) D {
		return D{"sub": accountByName(s, "root")["sub"], "username": "root", "admin": true, "projects": []string{}}
	}
	// works fails unless who gets an answer from the tools that take a tenant,
	// and returns the number of the tenant root.
	works := func(t *testing.T, app *App, who D) int {
		t.Helper()
		for _, tool := range []string{"operation_list", "machine_list", "quota_get"} {
			for _, args := range []D{{}, {"tenant": "root"}} {
				if r := app.Call(t.Context(), tool, args, who); !boolean(r["ok"]) {
					t.Fatalf("%s %v as %v: %v", tool, args, who["sub"], r)
				}
			}
		}
		r := app.Call(t.Context(), "whoami", D{}, who)
		if r["default_tenant"] != "root" || len(dicts(r["onboarding"])) != 0 || len(dicts(r["tenants"])) != 1 {
			t.Fatalf("whoami as %v: %v", who["sub"], r)
		}
		all := app.Platform.Store.Tenants()
		if len(all) != 1 || all[0]["slug"] != "root" {
			t.Fatalf("tenants: %v", all)
		}
		return integer(all[0]["n"])
	}
	password := func(app *App) {
		_, err := SetRootPassword(app.Platform.Store, app.Platform.Config, "a long enough password", false)
		must(err)
	}

	t.Run("the account first", func(t *testing.T) {
		app := accountsApp(t)
		s := app.Platform.Store
		password(app)
		if n := works(t, app, web(s)); works(t, app, rootCaller) != n {
			t.Fatal("the host has another tenant")
		}
		if len(s.Rows("SELECT id FROM audit WHERE actor='local:root' AND tool='operation_list'")) != 2 {
			t.Fatal("the audit does not name the host")
		}
	})
	t.Run("the host first", func(t *testing.T) {
		app := accountsApp(t)
		s := app.Platform.Store
		n := works(t, app, rootCaller)
		password(app)
		if works(t, app, web(s)) != n || works(t, app, rootCaller) != n {
			t.Fatal("the account did not take the host's tenant over")
		}
	})
	t.Run("a site from before the rule", func(t *testing.T) {
		app := accountsApp(t)
		s := app.Platform.Store
		password(app)
		n := integer(s.Register("user:local:root", "root")["n"])
		for _, want := range []bool{true, false} {
			if joined, err := MigrateRootTenant(s); err != nil || joined != want {
				t.Fatalf("joined %v, want %v: %v", joined, want, err)
			}
		}
		if works(t, app, web(s)) != n || works(t, app, rootCaller) != n {
			t.Fatal("the tenant was not kept")
		}
	})
	// An account of that name from before the name was kept is not the site's:
	// the host does not enter its tenant.
	t.Run("somebody else's root", func(t *testing.T) {
		app := accountsApp(t)
		s := app.Platform.Store
		s.Transaction(func(tx *Store) {
			tx.SitePut(accountNameKind, "root", D{"sub": "acct-old"})
			tx.SitePut(accountKind, "acct-old", D{"sub": "acct-old", "username": "root", "state": accountActive, "passkeys": "[]"})
		})
		if got := personalSubject(s, rootCaller); got != "user:local:root" {
			t.Fatalf("the host is %s", got)
		}
	})
}
