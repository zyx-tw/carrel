package carrel

import (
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
