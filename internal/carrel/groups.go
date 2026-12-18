package carrel

import (
	"slices"
	"strings"
	"time"
)

// Groups of Carrel accounts (#1615): a site with no issuer names its groups
// here, and Carrel Auth hands them to clients in the groups claim.
//
// A group is a row of kind account_group; its members are the accounts that
// list it in their groups. The group admins is built in: its members are the
// accounts with admin set. A group marked project is also a project tenant,
// as a group under oidc.project_group_prefix is on a site with an issuer.

const (
	groupKind = "account_group"
	// adminGroup is the built-in group of the site's admins.
	adminGroup = "admins"
)

var groupTools = []string{"group_list", "group_create", "group_update", "group_delete"}

// groupsOf is what the groups claim says for an account, sorted.
func groupsOf(acct D) []string {
	out := stringList(acct["groups"])
	if boolean(acct["admin"]) {
		out = append(out, adminGroup)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// accountProjects are the project tenants an account's groups make it a
// member of.
func accountProjects(s *Store, acct D) []string {
	out := []string{}
	for _, g := range stringList(acct["groups"]) {
		if row := s.SiteGet(groupKind, g); row != nil && boolean(row["project"]) {
			out = append(out, projectSubject+g)
		}
	}
	return out
}

func groupMembers(s *Store, name string) []string {
	out := []string{}
	for _, acct := range s.SiteRows(accountKind) {
		if slices.Contains(groupsOf(acct), name) {
			out = append(out, str(acct["username"]))
		}
	}
	slices.Sort(out)
	return out
}

func publicGroup(s *Store, row D) D {
	name := str(row["name"])
	return D{"name": name, "description": str(row["description"]), "project": boolean(row["project"]), "builtin": name == adminGroup, "members": groupMembers(s, name)}
}

// groupTool runs a group tool.
func (e *Execution) groupTool(tool string, a, w D) D {
	e.requireAccounts()
	if tool == "group_list" {
		out := []D{publicGroup(e.S, D{"name": adminGroup, "description": "The site's admins"})}
		rows := e.S.SiteRows(groupKind)
		slices.SortFunc(rows, func(x, y D) int { return strings.Compare(str(x["name"]), str(y["name"])) })
		for _, row := range rows {
			out = append(out, publicGroup(e.S, row))
		}
		return D{"groups": out}
	}
	name := str(a["group"])
	if !matches(`^[a-z0-9][a-z0-9._-]{0,63}$`, name) {
		fail("invalid", "group is 1 to 64 lowercase letters, digits, '.', '_' or '-'", D{"recovery": "revise_request"})
	}
	row := e.S.SiteGet(groupKind, name)
	if name == adminGroup {
		row = D{"name": adminGroup, "description": "The site's admins"}
	}
	description := strings.TrimSpace(str(a["description"]))
	if len(description) > 200 {
		fail("invalid", "description is at most 200 characters", D{"recovery": "revise_request"})
	}
	switch tool {
	case "group_create":
		if row != nil {
			fail("conflict", "A group has that name", D{"recovery": "use_group_list"})
		}
		// A project group becomes a tenant: its name must make a free slug.
		if boolean(a["project"]) {
			s := normalizeSlug(name)
			if !matches(`^[a-z][a-z0-9-]{0,31}$`, s) || contains(reservedLabels, s) {
				fail("invalid", "A project group's name starts with a letter, has at most 32 characters and is not reserved", D{"recovery": "revise_request"})
			}
			if t := find(e.S.Tenants(), func(t D) bool { return t["slug"] == s }); t != nil && t["subject"] != projectSubject+name {
				failSaying("conflict", "", "A tenant already has the name {name}", D{"name": s}, D{"recovery": "revise_request"})
			}
		}
		row = D{"name": name, "description": description, "project": boolean(a["project"]), "created_at": time.Now().Unix(), "by": w["username"]}
		if boolean(a["dry_run"]) {
			return D{"dry_run": true, "group": publicGroup(e.S, row)}
		}
		e.S.Transaction(func(tx *Store) {
			if tx.SiteGet(groupKind, name) != nil {
				fail("conflict", "A group has that name", D{"recovery": "use_group_list"})
			}
			tx.SitePut(groupKind, name, row)
		})
		return D{"group": publicGroup(e.S, row), "changed": true}
	case "group_delete":
		if row == nil {
			return D{"group": name, "changed": false}
		}
		if name == adminGroup {
			fail("conflict", "The admins group is built in", D{"recovery": "revise_request"})
		}
		if boolean(a["dry_run"]) {
			return D{"dry_run": true, "group": publicGroup(e.S, row)}
		}
		if str(a["confirm"]) != name {
			fail("confirmation_required", "Pass confirm with the group's name to delete it", D{"recovery": "confirm"})
		}
		// A project's machines would pass to the next group of that name.
		if t := e.S.Tenant(projectSubject + name); t != nil && len(e.S.Objects("machines", integer(t["n"]))) > 0 {
			fail("conflict", "The project still has machines: delete them first", D{"recovery": "revise_request"})
		}
		out := publicGroup(e.S, row)
		e.S.Transaction(func(tx *Store) {
			tx.SiteRemove(groupKind, name)
			for _, acct := range tx.SiteRows(accountKind) {
				if gs := stringList(acct["groups"]); slices.Contains(gs, name) {
					acct["groups"] = slices.DeleteFunc(gs, func(g string) bool { return g == name })
					tx.SitePut(accountKind, str(acct["sub"]), acct)
				}
			}
		})
		return D{"group": out, "changed": true}
	}
	// group_update
	if row == nil {
		fail("not_found", "No group has that name", D{"recovery": "use_group_list"})
	}
	add, remove := stringList(a["add"]), stringList(a["remove"])
	for _, u := range append(slices.Clone(add), remove...) {
		if accountByName(e.S, u) == nil {
			failSaying("not_found", "", "No account has the username {username}", D{"username": u}, D{"recovery": "use_account_list"})
		}
	}
	// A revoked account would come back with the group when approved.
	for _, u := range add {
		if st := accountByName(e.S, u)["state"]; st == accountRevoked || st == accountRejected {
			failSaying("conflict", "", "{account} is {state}: approve the account first", D{"account": u, "state": str(st)}, D{"recovery": "use_account_list"})
		}
	}
	for _, u := range add {
		if slices.Contains(remove, u) {
			failSaying("invalid", "", "{account} is in both add and remove", D{"account": u}, D{"recovery": "revise_request"})
		}
	}
	if name == adminGroup && slices.Contains(remove, rootAccount) {
		fail("conflict", "root is an admin for good", D{"recovery": "revise_request"})
	}
	if name == adminGroup && slices.Contains(remove, str(w["username"])) {
		fail("conflict", "You cannot remove yourself from admins", D{"recovery": "revise_request"})
	}
	if name == adminGroup && a["description"] != nil {
		fail("conflict", "The admins group is built in", D{"recovery": "revise_request"})
	}
	if boolean(a["dry_run"]) {
		members := slices.DeleteFunc(append(groupMembers(e.S, name), add...), func(u string) bool { return slices.Contains(remove, u) })
		slices.Sort(members)
		return D{"dry_run": true, "group": merge(publicGroup(e.S, row), D{"members": slices.Compact(members)})}
	}
	changed := false
	e.S.Transaction(func(tx *Store) {
		if name != adminGroup {
			if row = tx.SiteGet(groupKind, name); row == nil {
				fail("not_found", "No group has that name", D{"recovery": "use_group_list"})
			}
			if a["description"] != nil && str(row["description"]) != description {
				row["description"], changed = description, true
				tx.SitePut(groupKind, name, row)
			}
		}
		for _, u := range append(slices.Clone(add), remove...) {
			acct := accountByName(tx, u)
			if acct == nil {
				failSaying("not_found", "", "No account has the username {username}", D{"username": u}, D{"recovery": "use_account_list"})
			}
			in := slices.Contains(add, u)
			if name == adminGroup {
				if boolean(acct["admin"]) == in {
					continue
				}
				acct["admin"] = in
			} else {
				gs := stringList(acct["groups"])
				if slices.Contains(gs, name) == in {
					continue
				}
				if in {
					gs = append(gs, name)
				} else {
					gs = slices.DeleteFunc(gs, func(g string) bool { return g == name })
				}
				slices.Sort(gs)
				acct["groups"] = gs
			}
			tx.SitePut(accountKind, str(acct["sub"]), acct)
			changed = true
		}
	})
	return D{"group": publicGroup(e.S, row), "changed": changed}
}
