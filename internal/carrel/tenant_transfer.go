package carrel

import (
	"log/slog"
	"slices"
	"strings"
)

// tenantTransfer is tenant_transfer (#1857): an admin hands a personal tenant,
// with everything in it, to another Carrel account of the site. A site that
// moved from an outside issuer to Carrel accounts leaves each person's old
// tenant under a sign-in nobody can use any more.
//
// The tenant keeps its number and its slug: its addresses (10.200.<n>.0/24),
// VMIDs and names hang on them, so only the owner changes. The receiving
// account may already have a personal tenant of its own, made at its first
// call; with replace_empty, that tenant, when it holds nothing, is parked
// under the old sign-in and suspended, and keeps its slug.
func (e *Execution) tenantTransfer(a, w D) D {
	e.requireAccounts()
	dry := boolean(a["dry_run"])
	slug := str(a["tenant"])
	src := find(e.S.Tenants(), func(t D) bool { return t["slug"] == slug })
	if src == nil {
		fail("not_found", "Tenant not found")
	}
	n := integer(src["n"])
	from := str(src["subject"])
	if !strings.HasPrefix(from, "user:") {
		fail("conflict", "A project tenant belongs to its group; only a personal tenant moves", D{"recovery": "revise_request"})
	}
	if from == personalSubject(e.S, rootCaller) || from == "user:"+str(rootCaller["sub"]) {
		fail("conflict", "The root tenant stays with root", D{"recovery": "revise_request"})
	}
	if src["status"] != "active" {
		fail("conflict", "The tenant is suspended; tenant_resume it first", D{"recovery": "resolve_prerequisite"})
	}
	// Its holder can still sign in: moving it would take their machines
	// from under them. They are revoked first, on purpose.
	if old := accountGet(e.S, strings.TrimPrefix(from, "user:")); old != nil && old["state"] != accountRevoked && old["state"] != accountRejected {
		fail("conflict", "The tenant's account "+str(old["username"])+" can still sign in; account_revoke it first", D{"recovery": "resolve_prerequisite", "account": old["username"]})
	}
	name := str(a["account"])
	if name == rootAccount {
		fail("conflict", "root keeps its own tenant", D{"recovery": "revise_request"})
	}
	acct := accountByName(e.S, name)
	if acct == nil {
		fail("not_found", "No account has this username")
	}
	if acct["state"] != accountActive && acct["state"] != accountInvited {
		fail("conflict", "The account is "+str(acct["state"])+"; only an active or invited account receives a tenant", D{"recovery": "revise_request"})
	}
	// The tenant cannot be acct's own already: acct can sign in, so the
	// check on the tenant's account above refused it.
	to := "user:" + str(acct["sub"])
	if ops := e.S.ActiveOperations(n); len(ops) > 0 {
		fail("conflict", "The tenant has unfinished operations; wait for them", D{"recovery": "wait", "operation": ops[0]["id"]})
	}
	have := e.S.Tenant(to)
	if have != nil {
		if !boolean(a["replace_empty"]) {
			fail("conflict", "The account already has its personal tenant "+str(have["slug"])+"; pass replace_empty when that tenant holds nothing", D{"recovery": "revise_request", "account_tenant": have["slug"]})
		}
		if holds := tenantHoldings(e.S, integer(have["n"])); len(holds) > 0 {
			fail("conflict", "The account's tenant "+str(have["slug"])+" still holds things; they would stay behind with it", D{"recovery": "resolve_prerequisite", "account_tenant": have["slug"], "holdings": holds})
		}
	}
	out := D{"dry_run": dry, "tenant": slug, "account": name, "from_subject": from, "to_subject": to, "holdings": tenantHoldings(e.S, n)}
	if have != nil {
		out["replaced"] = D{"tenant": have["slug"], "status": "suspended", "subject": from}
	}
	if follow := caFollowUp(e.S, n, name); len(follow) > 0 {
		out["follow_up"] = D{"machines": follow, "next_step": "As " + name + ", run machine_access_update with grant [\"" + name + "\"] on each machine: its lab certificate login still names the old owner"}
	}
	if dry {
		return out
	}
	if a["confirm"] != slug {
		fail("confirmation_required", "Pass confirm with the tenant's name to move it", D{"recovery": "confirm"})
	}
	oldSub := strings.TrimPrefix(from, "user:")
	e.Transaction(func(tx *Execution) {
		if have != nil {
			// subject is unique: the moved tenant steps aside first.
			tx.S.Exec("UPDATE tenants SET subject=? WHERE n=?", "transfer:"+str(n), n)
			tx.S.Exec("UPDATE tenants SET subject=?,status='suspended',grace_started_at=NULL,grace_reason=NULL WHERE n=?", from, have["n"])
			tx.S.Log(str(w["sub"]), have["n"], "tenant_transfer_replaced", D{"tenant": have["slug"], "subject_before": to, "subject": from, "by": slug}, "ok")
		}
		tx.S.Exec("UPDATE tenants SET subject=?,grace_started_at=NULL,grace_reason=NULL WHERE n=?", to, n)
		// Short-lived links the old sign-in opened end with its ownership.
		for _, kind := range []string{"consoles", "service_env_links", "env_set_links"} {
			for _, l := range tx.S.Objects(kind, n) {
				if str(l["sub"]) == oldSub {
					tx.S.Remove(kind, l["id"])
				}
			}
		}
		tx.S.Log(str(w["sub"]), n, "tenant_transfer_owner", D{"tenant": slug, "subject_before": from, "subject": to, "account": name}, "ok")
	})
	e.P.invalidateInventory()
	// The nodes and NetBox learn the new owner; the move stands if one is
	// unreachable, and maintenance reconciles again.
	if err := attempt(func() { e.Reconcile() }); err != nil {
		slog.Warn("transfer_reconcile_failed", "tenant", n, "error", describe(err))
	}
	return out
}

// bookkeeping are the records Carrel keeps about a tenant, not things it
// holds: a tenant that only has them is empty, and they stay with it. The
// anvil run of #1857 found a fresh account's tenant with storage_usage and
// errors.
var bookkeeping = map[string]bool{"storage_usage": true, errorKind: true, "netbox_sync": true, "certificates": true}

// tenantHoldings counts what tenant n holds, by kind: its objects, except
// finished operations, and the site records that name it, except bookkeeping.
func tenantHoldings(s *Store, n int) D {
	out := D{}
	add := func(rows []D) {
		for _, r := range rows {
			if k := str(r["kind"]); !bookkeeping[k] {
				out[k] = integer(out[k]) + integer(r["c"])
			}
		}
	}
	add(s.Rows("SELECT kind,count(*) AS c FROM objects WHERE tenant=? AND NOT (kind='operations' AND json_extract(data,'$.state') IN ("+terminalStates+")) GROUP BY kind", n))
	add(s.Rows("SELECT kind,count(*) AS c FROM site WHERE json_valid(data) AND (json_extract(data,'$.tenant_n')=? OR json_extract(data,'$.tenant')=? OR EXISTS(SELECT 1 FROM json_each(data,'$.tenants') WHERE value=?)) GROUP BY kind", n, n, n))
	return out
}

// caFollowUp lists the machines of tenant n whose lab certificate login does
// not take username yet.
func caFollowUp(s *Store, n int, username string) []string {
	out := []string{}
	for _, m := range s.Objects("machines", n) {
		if len(arr(m["ca_principals"])) > 0 && !contains(caPrincipals(m), username) {
			out = append(out, str(m["name"]))
		}
	}
	slices.Sort(out)
	return out
}
