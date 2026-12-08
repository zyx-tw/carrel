package carrel

import (
	"net/url"
	"slices"
	"strings"
	"testing"
)

// Admins make groups and fill them; admins is built in and follows the admin
// flag; a project group is a project tenant; deleting a group empties it.
func TestAdminsManageGroups(t *testing.T) {
	app, _ := providerSite(t)
	s := app.Platform.Store
	s.Transaction(func(tx *Store) { newAccount(tx, "", "bob", accountActive, false) })
	alice := accountByName(s, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	call := func(tool string, args D) D { return app.Call(t.Context(), tool, args, admin) }

	if r := call("group_create", D{"group": "robotics", "project": true, "description": "Robot arm lab"}); r["changed"] != true {
		t.Fatalf("create: %v", r)
	}
	if r := call("group_create", D{"group": "robotics"}); boolean(r["ok"]) {
		t.Fatalf("create twice: %v", r)
	}
	s.Register("someone-else", "taken")
	for _, bad := range []string{"1lab", "taken", "www"} {
		if r := call("group_create", D{"group": bad, "project": true}); boolean(r["ok"]) {
			t.Fatalf("project %s: %v", bad, r)
		}
	}
	s.Transaction(func(tx *Store) { newAccount(tx, "", "carol", accountRevoked, false) })
	if r := call("group_update", D{"group": "admins", "add": []any{"carol"}}); boolean(r["ok"]) {
		t.Fatalf("a revoked account joins admins: %v", r)
	}
	if r := call("group_create", D{"group": "admins"}); boolean(r["ok"]) {
		t.Fatalf("create admins: %v", r)
	}
	if r := call("group_update", D{"group": "robotics", "add": []any{"bob", "nobody"}}); boolean(r["ok"]) {
		t.Fatalf("add an unknown account: %v", r)
	}
	if r := call("group_update", D{"group": "robotics", "add": []any{"bob"}, "dry_run": true}); !slices.Contains(stringList(obj(r["group"])["members"]), "bob") || len(stringList(accountByName(s, "bob")["groups"])) != 0 {
		t.Fatalf("dry run: %v", r)
	}
	if r := call("group_update", D{"group": "robotics", "add": []any{"bob"}}); r["changed"] != true {
		t.Fatalf("add: %v", r)
	}
	if r := call("group_update", D{"group": "robotics", "add": []any{"bob"}}); r["changed"] != false {
		t.Fatalf("add again: %v", r)
	}
	bob := accountByName(s, "bob")
	if got := accountProjects(s, bob); len(got) != 1 || got[0] != projectSubject+"robotics" {
		t.Fatalf("projects: %v", got)
	}
	if r := call("group_update", D{"group": "admins", "add": []any{"bob"}}); r["changed"] != true || !boolean(accountByName(s, "bob")["admin"]) {
		t.Fatalf("make bob an admin: %v", r)
	}
	if r := call("group_update", D{"group": "admins", "remove": []any{"alice"}}); boolean(r["ok"]) {
		t.Fatalf("remove yourself from admins: %v", r)
	}
	list := call("group_list", D{})
	groups := list["groups"].([]D)
	if len(groups) != 2 || groups[0]["name"] != "admins" || groups[0]["builtin"] != true || strings.Join(stringList(groups[0]["members"]), ",") != "alice,bob" || strings.Join(stringList(groups[1]["members"]), ",") != "bob" {
		t.Fatalf("list: %v", list)
	}
	accounts := call("account_list", D{})["accounts"].([]D)
	for _, a := range accounts {
		if a["username"] == "bob" && strings.Join(stringList(a["groups"]), ",") != "admins,robotics" {
			t.Fatalf("account_list groups: %v", a)
		}
	}
	if r := app.Call(t.Context(), "group_list", D{}, D{"sub": "x", "username": "x", "admin": false, "projects": []string{}}); boolean(r["ok"]) {
		t.Fatalf("a member lists groups: %v", r)
	}
	if r := call("group_delete", D{"group": "robotics"}); boolean(r["ok"]) {
		t.Fatalf("delete without confirm: %v", r)
	}
	if r := call("group_delete", D{"group": "admins", "confirm": "admins"}); boolean(r["ok"]) {
		t.Fatalf("delete admins: %v", r)
	}
	if r := call("group_delete", D{"group": "robotics", "confirm": "robotics"}); r["changed"] != true || slices.Contains(stringList(accountByName(s, "bob")["groups"]), "robotics") {
		t.Fatalf("delete: %v", r)
	}
	other, _ := noMachinesApp(t)
	if e := obj(other.Call(t.Context(), "group_list", D{}, person("carol", true))["error"]); e["code"] != "unsupported" {
		t.Fatalf("issuer site: %v", e)
	}
}

// A client that asks for the groups scope gets the groups claim in the ID
// token and from userinfo; one that does not, gets neither.
func TestCarrelAuthHandsOutTheGroupsClaim(t *testing.T) {
	app, client := providerSite(t)
	s := app.Platform.Store
	alice := accountByName(s, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	app.Call(t.Context(), "group_create", D{"group": "robotics"}, admin)
	app.Call(t.Context(), "group_update", D{"group": "robotics", "add": []any{"alice"}}, admin)
	id, secret := str(obj(client["client"])["client_id"]), str(client["client_secret"])
	for _, scope := range []string{"openid groups", "openid profile"} {
		_, back, _ := passwordSignIn(t, app, authorizeQuery(id, url.Values{"scope": {scope}}), "correct horse battery")
		_, tokens := opForm(app, "/accounts/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "redirect_uri": {"https://rp.test/cb"}}, map[string]string{"Authorization": "Basic " + b64std(id+":"+secret)})
		claims := jwtClaims(t, str(tokens["id_token"]))
		w := requestApp(app, "GET", "/accounts/userinfo", "", map[string]string{"Host": "carrel.test", "Authorization": "Bearer " + str(tokens["access_token"])})
		want := scope == "openid groups"
		if got := strings.Join(stringList(claims["groups"]), ","); (got == "admins,robotics") != want || (got == "" && want) {
			t.Fatalf("%s: id token groups %q", scope, got)
		}
		if strings.Contains(w.Body.String(), `"groups":["admins","robotics"]`) != want {
			t.Fatalf("%s: userinfo %s", scope, w.Body)
		}
	}
}
