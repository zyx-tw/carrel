package carrel

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// account_import (#1858) invites a list of people in one call: a class, a
// project's members, an outside organization's staff. Each row becomes an
// account in state invited with its own link, and a personal tenant made now,
// so a quota given for the batch holds before the person first signs in.
//
// A batch is all or nothing. Every row is checked first and the report names
// each row's problem; one problem and nothing is written. A partial batch
// would leave the admin with some links to hand out and a list to split by
// hand, and running the same list again would make the rest: the report and
// a rerun are simpler when the batch either happened or did not.
//
// A username that has an account is a problem, so a rerun of the same list
// changes nothing. With renew, a row whose account still waits for its first
// sign-in gets a new link instead (the old one stops), and a row whose
// account signed in already is skipped: the way to hand new links to the
// people who did not use theirs.

const (
	// maxImportAccounts bounds one call. Tenant serials end at 254 (Store.Register).
	maxImportAccounts = 100
	// importLinkDays is how long a batch link lives by default: people in a
	// batch learn of their link from someone else, which takes longer than
	// the 48 hours of a link an admin gives one person.
	importLinkDays    = 7
	maxImportLinkDays = 30
)

// importRow is one row's plan: what the call does with it.
type importRow struct {
	username, name, email string
	// action is create, renew or skip.
	action string
	// slug is the tenant's name; tenantN is set when the tenant exists.
	slug    string
	tenantN int
}

func (e *Execution) accountImport(a, w D) D {
	days := importLinkDays
	if a["link_days"] != nil {
		days = integer(a["link_days"])
		if num(a["link_days"]) != float64(days) || days < 1 || days > maxImportLinkDays {
			failSaying("invalid", "", "link_days is a whole number of days from 1 to {max}", D{"max": maxImportLinkDays}, D{"recovery": "revise_request"})
		}
	}
	group := str(a["group"])
	quota := obj(a["quota"])
	e.checkImportOptions(group, quota)
	// The DNS check may call the provider: once, outside the transaction.
	reserved := e.Reserved()
	renew := boolean(a["renew"])
	plan, problems := importPlan(e.S, dicts(a["accounts"]), renew, reserved)
	ttl := days * 24 * 3600
	expires := time.Now().Unix() + int64(ttl)
	if boolean(a["dry_run"]) {
		out := D{"dry_run": true, "accounts": importReport(plan, nil), "problems": problems, "link_days": days, "tenants_left": tenantsLeft(e.S)}
		if len(problems) == 0 {
			out["expires_at"] = expires
		}
		return out
	}
	if len(problems) > 0 {
		refuseImport(problems)
	}
	origin := strings.TrimRight(e.P.Config.Origin, "/")
	links := map[string]string{}
	e.P.registration.Lock()
	defer e.P.registration.Unlock()
	e.Transaction(func(x *Execution) {
		tx := x.S
		x.checkImportOptions(group, quota)
		// What the plan read may have changed since: plan again inside.
		var again []D
		if plan, again = importPlan(tx, dicts(a["accounts"]), renew, reserved); len(again) > 0 {
			refuseImport(again)
		}
		if left := tenantsLeft(tx); left < newTenants(plan) {
			failSaying("quota_exceeded", "", "The site has room for {left} more tenants", D{"left": left}, D{"tenants_left": left, "recovery": "revise_request"})
		}
		for i := range plan {
			r := &plan[i]
			if r.action == "skip" {
				continue
			}
			links[r.username] = importAccount(tx, origin, r, group, quota, ttl, w)
		}
	})
	return D{"accounts": importReport(plan, links), "created": countAction(plan, "create"), "renewed": countAction(plan, "renew"), "skipped": countAction(plan, "skip"), "link_days": days, "expires_at": expires}
}

// checkImportOptions refuses a group or a quota the batch cannot apply.
func (e *Execution) checkImportOptions(group string, quota D) {
	if group != "" {
		if group == adminGroup {
			// One mistyped batch would make every row an admin.
			fail("invalid", "A batch does not join admins; make an admin with group_update", D{"recovery": "revise_request"})
		}
		if e.S.SiteGet(groupKind, group) == nil {
			failSaying("not_found", "", "No group has the name {group}", D{"group": group}, D{"recovery": "use_group_list"})
		}
	}
	hard := D{"public_ports": 10, "networks": 99, "machines": 100, "ips": 100}
	for dim, amount := range quota {
		if _, plugin := e.pluginDims()[dim]; !plugin {
			validateDimension(dim)
		}
		n, ok := amount.(float64)
		if v, isInt := amount.(int); isInt {
			n, ok = float64(v), true
		}
		if !ok || n != math.Trunc(n) || n < 0 || n > num(fallback(hard, dim, 1000000)) {
			fail("invalid", "A quota is a whole number within the fixed address or resource limit", D{"dimension": dim, "maximum": fallback(hard, dim, 1000000), "recovery": "revise_request"})
		}
	}
}

// importPlan checks every row and says what the call would do with it. A row
// with a problem is left out of the plan.
func importPlan(s *Store, rows []D, renew bool, reserved map[string]bool) ([]importRow, []D) {
	problems := []D{}
	if len(rows) == 0 || len(rows) > maxImportAccounts {
		return nil, []D{{"code": "invalid", "message": fmt.Sprintf("A batch has 1 to %d rows", maxImportAccounts)}}
	}
	slugs := map[string]string{}
	for _, t := range s.Tenants() {
		slugs[str(t["slug"])] = str(t["subject"])
	}
	seen, taken := map[string]int{}, map[string]string{}
	plan := []importRow{}
	for i, row := range rows {
		r := importRow{username: strings.TrimSpace(str(row["username"])), name: strings.TrimSpace(str(row["name"])), email: strings.TrimSpace(str(row["email"])), action: "create"}
		problem := func(code, message string) {
			problems = append(problems, D{"row": i + 1, "username": r.username, "code": code, "message": message})
		}
		if !portalUsername.MatchString(r.username) {
			problem("invalid_username", "A username is 1 to 64 lower-case letters, digits, dots, dashes or underscores, starting with a letter or digit")
			continue
		}
		if first, ok := seen[r.username]; ok {
			problem("duplicate", fmt.Sprintf("The username is on row %d too", first))
			continue
		}
		seen[r.username] = i + 1
		if len(r.name) > 128 {
			problem("invalid_name", "A name is at most 128 characters")
			continue
		}
		if r.email != "" && !matches(`^[^@\s]{1,64}@[^@\s]{1,255}$`, r.email) {
			problem("invalid_email", "An email is one address")
			continue
		}
		subject := ""
		if acct := accountByName(s, r.username); acct != nil || r.username == rootAccount || s.SiteGet(accountNameKind, r.username) != nil {
			state := str(acct["state"])
			switch {
			case acct == nil || r.username == rootAccount:
				problem("taken", "That username is taken")
				continue
			case renew && state == accountInvited && invitesAdmin(s, str(acct["sub"])):
				// A batch link makes no admin, and would replace one that does.
				problem("taken", "The account's invitation makes an admin; give it a new link with account_create")
				continue
			case renew && state == accountInvited:
				r.action, subject = "renew", "user:"+str(acct["sub"])
			case renew && state == accountActive:
				r.action = "skip"
			case renew:
				problem("taken", "The account is "+state+", so it gets no new link")
				continue
			default:
				problem("taken", "An account has that username already; renew gives a new link to the ones not used yet")
				continue
			}
		}
		if r.action != "skip" {
			if t := s.Tenant(subject); subject != "" && t != nil {
				r.slug, r.tenantN = str(t["slug"]), integer(t["n"])
			} else {
				r.slug = normalizeSlug(r.username)
				if !matches(`^[a-z][a-z0-9-]{0,31}$`, r.slug) || contains(reservedLabels, r.slug) {
					problem("bad_slug", "The username makes no tenant name: a tenant name starts with a letter and has at most 32 letters, digits or dashes")
					continue
				}
				if other, ok := taken[r.slug]; ok {
					problem("duplicate_slug", "The username makes the same tenant name as "+other)
					continue
				}
				if _, owned := slugs[r.slug]; owned || reserved[r.slug] {
					problem("slug_taken", "A tenant or a DNS name has the tenant name "+r.slug+" already")
					continue
				}
				taken[r.slug] = r.username
			}
		}
		plan = append(plan, r)
	}
	return plan, problems
}

// importAccount makes or renews one row's account, its tenant and its link,
// and writes its audit entry. It returns the link.
func importAccount(tx *Store, origin string, r *importRow, group string, quota D, ttl int, w D) string {
	var acct D
	if r.action == "create" {
		acct = newAccount(tx, "", r.username, accountInvited, false).D
		if r.name != "" {
			acct["name"] = r.name
		}
		if r.email != "" {
			acct["email"] = r.email
		}
	} else {
		acct = accountByName(tx, r.username)
	}
	if group != "" && !contains(stringList(acct["groups"]), group) {
		acct["groups"] = append(stringList(acct["groups"]), group)
	}
	tx.SitePut(accountKind, str(acct["sub"]), acct)
	link := inviteAccountFor(tx, origin, r.username, false, ttl)
	subject := "user:" + str(acct["sub"])
	t := tx.Tenant(subject)
	if t == nil {
		t = tx.Register(subject, r.slug)
	}
	r.tenantN = integer(t["n"])
	if len(quota) > 0 {
		tx.Exec("UPDATE tenants SET quota=? WHERE n=?", string(encoded(merge(obj(t["quota"]), quota))), t["n"])
	}
	logged := D{"username": r.username, "import": r.action}
	for k, v := range (D{"name": r.name, "email": r.email, "group": group}) {
		if v != "" {
			logged[k] = v
		}
	}
	if len(quota) > 0 {
		logged["quota"] = quota
	}
	tx.Log(str(w["sub"]), r.tenantN, "account_create", logged, "ok")
	return str(link["invite_url"])
}

// importReport is the plan as the answer lists it, with each link made.
func importReport(plan []importRow, links map[string]string) []D {
	out := []D{}
	for _, r := range plan {
		row := D{"username": r.username, "action": r.action}
		for k, v := range (D{"name": r.name, "email": r.email, "tenant": r.slug, "invite_url": links[r.username]}) {
			if v != "" {
				row[k] = v
			}
		}
		out = append(out, row)
	}
	return out
}

func countAction(plan []importRow, action string) int {
	n := 0
	for _, r := range plan {
		if r.action == action {
			n++
		}
	}
	return n
}

// newTenants counts the rows that need a tenant made.
func newTenants(plan []importRow) int {
	n := 0
	for _, r := range plan {
		if r.action != "skip" && r.tenantN == 0 {
			n++
		}
	}
	return n
}

// tenantsLeft is how many more tenants the site can make: serials are never
// reused and end at 254.
func tenantsLeft(s *Store) int {
	r := s.Rows("SELECT seq FROM sqlite_sequence WHERE name='tenants'")
	if len(r) == 0 {
		return 254
	}
	return max(0, 254-integer(r[0]["seq"]))
}

// inviteExpiries maps each account with a live invitation to when it ends.
func inviteExpiries(s *Store) map[string]int64 {
	out := map[string]int64{}
	for _, r := range s.Rows("SELECT json_extract(data,'$.sub') AS sub, expires FROM oauth WHERE kind='account_invite' AND expires>?", time.Now().Unix()) {
		out[str(r["sub"])] = int64(integer(r["expires"]))
	}
	return out
}

// invitesAdmin says whether an account's live invitation makes it an admin.
func invitesAdmin(s *Store, sub string) bool {
	for _, r := range s.Rows("SELECT data FROM oauth WHERE kind='account_invite' AND json_extract(data,'$.sub')=? AND expires>?", sub, time.Now().Unix()) {
		if boolean(decode(str(r["data"]))["admin"]) {
			return true
		}
	}
	return false
}

// refuseImport refuses a batch with problems, naming the first few rows in
// the message for a reader without the list.
func refuseImport(problems []D) {
	named := []string{}
	for _, p := range problems[:min(len(problems), 5)] {
		if p["row"] == nil {
			named = append(named, str(p["message"]))
			continue
		}
		named = append(named, fmt.Sprintf("row %v %s: %s", p["row"], str(p["username"]), str(p["code"])))
	}
	details := D{"problems": problems, "recovery": "revise_request"}
	if len(problems) > 5 {
		failSaying("conflict", "", "{count} of the rows have a problem ({named} and {more} more); nothing was created", D{"count": len(problems), "named": strings.Join(named, ", "), "more": len(problems) - 5}, details)
	}
	failSaying("conflict", "", "{count} of the rows have a problem ({named}); nothing was created", D{"count": len(problems), "named": strings.Join(named, ", ")}, details)
}
