package carrel

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The shared database (#1999): one database machine an admin names in the
// config, on which each tenant gets databases of its own, instead of a
// machine each. Every database has one role of the same name, t<n>_<name>,
// that logs in with a client certificate from the machines granted, as on
// a database machine of one's own.
//
// The module keeps to a few calls into the rest of carrel, the list the
// plugin SDK would need to offer it (#2009):
//
//	e.Quota          the tenant's disk_gb, charged with each database's size limit
//	e.Machine, e.App the tenant's machines and apps it grants
//	e.Put("peers")   one peer grant from the tenant to the host's port 5432,
//	e.Reconcile      so the firewall lets the tenant's machines reach it
//	databaseCA       the client certificates, signed in databaseReport
//	e.S.Log          the audit row of each change
//
// The host's guest reporter does the work inside Postgres: it makes and
// drops the databases and roles, writes the certificate rules, turns a role
// over its limit to NOLOGIN, dumps every database each night and restores a
// dump over its database.

// SharedDatabaseConfig names the database machine that holds the shared
// databases: a machine made with machine_create database, in the admin's
// own tenant.
type SharedDatabaseConfig struct {
	Tenant  string `json:"tenant"`
	Machine string `json:"machine"`
}

const (
	sharedDatabaseKind  = "shared_databases"
	sharedDatabaseMaxGB = 20
	// Per tenant: each database is a role and a certificate rule per grant.
	sharedDatabasesPerTenant = 10
	sharedDatabaseGrants     = 20
)

var sharedDump = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)

// sharedDatabaseRole is the database and role name: the tenant's number
// first, so no two tenants share one, and no member's own database
// machine can hand out a certificate for it (DatabaseAccess refuses the
// prefix).
func sharedDatabaseRole(n int, name string) string { return fmt.Sprintf("t%d_%s", n, name) }

var sharedRolePrefix = regexp.MustCompile(`^t[0-9]+_`)

// sharedHost is the shared database machine, or nil when the site has none.
func (e *Execution) sharedHost() D {
	c := e.P.Config.SharedDatabase
	if c == nil || c.Tenant == "" || c.Machine == "" {
		return nil
	}
	t := find(e.S.Tenants(), func(t D) bool { return t["slug"] == c.Tenant })
	if t == nil {
		return nil
	}
	return find(e.S.Objects("machines", integer(t["n"])), func(m D) bool {
		return m["name"] == c.Machine && m["database"] != nil && m["state"] != "deleting" && str(m["ip"]) != ""
	})
}

func (e *Execution) requireSharedHost() D {
	h := e.sharedHost()
	if h == nil {
		fail("unsupported", "This site has no shared database; make a database machine with machine_create database", D{"recovery": "resolve_prerequisite"})
	}
	if e.P.databaseCA() == nil {
		fail("unsupported", "This site has no database CA", D{"recovery": "resolve_prerequisite"})
	}
	return h
}

func (e *Execution) sharedDatabases(n int) []D {
	out := e.S.Objects(sharedDatabaseKind, n)
	slices.SortFunc(out, func(a, b D) int { return strings.Compare(str(a["name"]), str(b["name"])) })
	return out
}

func (e *Execution) sharedDatabase(t D, name any) D {
	n := integer(t["n"])
	d := find(e.sharedDatabases(n), func(d D) bool { return d["name"] == name })
	if d == nil {
		fail("not_found", "Database not found; database_list shows yours", D{"recovery": "revise_request"})
	}
	return d
}

// sharedDatabaseGB is what a tenant's shared databases charge to disk_gb:
// each database's limit, on the host's site.
func (e *Execution) sharedDatabaseGB(n int, site string) float64 {
	gb := 0.0
	for _, d := range e.S.Objects(sharedDatabaseKind, n) {
		if site == "" || site == str(d["site"]) {
			gb += num(d["gb"])
		}
	}
	return gb
}

// SharedDatabaseAction runs database_create, database_list,
// database_update, database_delete and database_rollback.
func (e *Execution) SharedDatabaseAction(tool string, a, w, t D) D {
	n := integer(t["n"])
	dry := boolean(a["dry_run"])
	by := str(w["sub"])
	if tool == "database_list" {
		out := []any{}
		for _, d := range e.sharedDatabases(n) {
			out = append(out, e.publicSharedDatabase(d))
		}
		return D{"databases": out}
	}
	host := e.requireSharedHost()
	switch tool {
	case "database_create":
		name := str(a["name"])
		role := sharedDatabaseRole(n, name)
		if !databaseNameOK(name) || !databaseNameOK(role) {
			fail("invalid", "name must match ^[a-z][a-z0-9_]{0,31}$ and, with t<tenant>_ before it, fit in 32 characters", D{"recovery": "revise_request"})
		}
		gb := integer(fallback(a, "gb", 1))
		if gb < 1 || gb > sharedDatabaseMaxGB {
			fail("invalid", "gb is 1 to 20", D{"recovery": "revise_request"})
		}
		have := e.sharedDatabases(n)
		if find(have, func(d D) bool { return d["name"] == name }) != nil {
			fail("conflict", "You already have a database of this name", D{"recovery": "revise_request"})
		}
		if len(have) >= sharedDatabasesPerTenant {
			fail("invalid", "A tenant has at most 10 shared databases", D{"recovery": "revise_request"})
		}
		site := e.P.siteOf(host).Name
		q := e.Quota(t, site, D{"disk_gb": gb})
		d := D{"id": strconv.Itoa(n) + "-" + name, "tenant_n": n, "name": name, "role": role, "gb": gb, "site": site,
			"state": "creating", "login": true, "access": []any{}, "created_at": now()}
		if dry {
			return D{"database": e.publicSharedDatabase(d), "dry_run": true, "quota_after": q}
		}
		e.Transaction(func(tx *Execution) {
			tx.S.Put(sharedDatabaseKind, d["id"], n, d)
			tx.sharedPeer(host, n, true)
		})
		e.S.Log(by, n, tool, D{"name": name, "gb": gb}, "ok")
		return D{"database": e.publicSharedDatabase(d), "dry_run": false, "quota_after": e.Quota(t, site),
			"next_action": "database_access_update with database and grant lets a machine or an app in"}
	case "database_update":
		d := e.sharedDatabase(t, a["database"])
		gb := integer(a["gb"])
		if gb < 1 || gb > sharedDatabaseMaxGB {
			fail("invalid", "gb is 1 to 20", D{"recovery": "revise_request"})
		}
		q := e.Quota(t, str(d["site"]), D{"disk_gb": gb - integer(d["gb"])})
		d["gb"] = gb
		if !dry {
			e.S.Put(sharedDatabaseKind, d["id"], n, d)
			e.S.Log(by, n, tool, D{"name": d["name"], "gb": gb}, "ok")
		}
		return D{"database": e.publicSharedDatabase(d), "dry_run": dry, "quota_after": q}
	case "database_delete":
		d := e.sharedDatabase(t, a["database"])
		if str(a["confirm"]) != str(d["name"]) {
			fail("invalid", "confirm must equal the database name", D{"recovery": "revise_request"})
		}
		if dry {
			return D{"database": e.publicSharedDatabase(d), "dry_run": true}
		}
		e.Transaction(func(tx *Execution) {
			d["state"] = "deleting"
			tx.S.Put(sharedDatabaseKind, d["id"], n, d)
			// The last one closes the tenant's way to the host.
			if !slices.ContainsFunc(tx.sharedDatabases(n), func(o D) bool { return o["state"] != "deleting" }) {
				tx.sharedPeer(host, n, false)
			}
			for _, app := range tx.S.Objects("apps", n) {
				if obj(app["database"])["shared"] == d["id"] {
					delete(app, "database")
					tx.S.Put("apps", app["id"], n, app)
				}
			}
		})
		e.S.Log(by, n, tool, D{"name": d["name"]}, "ok")
		return D{"database": e.publicSharedDatabase(d), "dry_run": false, "next_action": "The host drops it within a minute; its nightly dumps go with it"}
	case "database_rollback":
		d := e.sharedDatabase(t, a["database"])
		dump := str(a["dump"])
		if !slices.ContainsFunc(dicts(d["dumps"]), func(x D) bool { return x["name"] == dump }) {
			fail("not_found", "No such dump of this database; database_list shows them", D{"recovery": "revise_request"})
		}
		if str(a["confirm"]) != str(d["name"]) {
			fail("invalid", "confirm must equal the database name: the restore replaces everything in it", D{"recovery": "revise_request"})
		}
		if r := obj(d["restore"]); r["state"] == "pending" {
			fail("conflict", "A restore of this database is still running", D{"recovery": "wait"})
		}
		if dry {
			return D{"database": e.publicSharedDatabase(d), "dry_run": true}
		}
		d["restore"] = D{"id": randomID()[:16], "dump": dump, "state": "pending", "at": now()}
		e.S.Put(sharedDatabaseKind, d["id"], n, d)
		e.S.Log(by, n, tool, D{"name": d["name"], "dump": dump}, "ok")
		return D{"database": e.publicSharedDatabase(d), "dry_run": false,
			"next_action": "The host ends the database's sessions and restores the dump within a minute; database_list shows restore.state"}
	}
	fail("not_found", "Unknown tool")
	return nil
}

// sharedPeer keeps the host tenant's peer grant that lets tenant n reach
// port 5432 on the host: there while n has a shared database.
func (e *Execution) sharedPeer(host D, n int, want bool) {
	hn := integer(host["tenant_n"])
	if hn == n {
		return
	}
	src, target := tenantPrefix(n), str(host["ip"])
	for _, p := range e.peers(hn) {
		if p.Source == src && p.Target == target && p.Port == 5432 && p.protocol() == "tcp" {
			if !want && p.State != "deleting" {
				p.State = "deleting"
				e.Put("peers", p.ID, hn, p)
				e.Reconcile()
				e.S.Remove("peers", p.ID)
			}
			return
		}
	}
	if want {
		p := peerGrant{ID: randomID()[:16], TenantN: hn, Source: src, Target: target, Port: 5432, Proto: "tcp"}
		e.Put("peers", p.ID, hn, p)
		e.Reconcile()
	}
}

func (e *Execution) publicSharedDatabase(d D) D {
	out := pick(d, "name", "gb", "state", "created_at")
	out["used_mb"] = integer(num(d["used_bytes"]) / (1 << 20))
	if d["login"] == false {
		out["state"] = "over_limit"
		out["next_action"] = "Raise gb with database_update to log in again, then delete data; logins resume within a minute of being under"
	}
	dumps := []any{}
	for _, x := range dicts(d["dumps"]) {
		dumps = append(dumps, pick(x, "name", "bytes"))
	}
	out["dumps"] = dumps
	if r := obj(d["restore"]); len(r) > 0 {
		out["restore"] = pick(r, "dump", "state", "error", "at")
	}
	machines := []any{}
	n := integer(d["tenant_n"])
	for _, g := range dicts(d["access"]) {
		if c := e.grantedMachine(n, databaseGrant{VMID: integer(g["vmid"]), AllocationID: str(g["allocation_id"])}); c != nil {
			machines = append(machines, c["name"])
		}
	}
	out["machines"] = machines
	return out
}

// SharedDatabaseAccess is database_access_update with database: grant
// and revoke take {machine} or {app}; the role is the database's own.
func (e *Execution) SharedDatabaseAccess(a, w, t D) D {
	n := integer(t["n"])
	dry := boolean(a["dry_run"])
	host := e.requireSharedHost()
	d := e.sharedDatabase(t, a["database"])
	if d["state"] == "deleting" {
		fail("conflict", "This database is being deleted", D{"recovery": "revise_request"})
	}
	pair := func(v any) (D, D) {
		x := obj(v)
		if x["role"] != nil && x["role"] != d["role"] {
			fail("invalid", "A shared database has one role, its own; leave role out", D{"recovery": "revise_request"})
		}
		if (x["machine"] == nil) == (x["app"] == nil) {
			fail("invalid", "Name a machine or an app in each entry, not both", D{"recovery": "revise_request"})
		}
		var app D
		if x["app"] != nil {
			app = e.App(t, x["app"])
			x = D{"machine": e.appMachine(n, app)["name"]}
		}
		c := e.Machine(t, x["machine"])
		if c["kind"] != "vm" || str(c["allocation_id"]) == "" {
			fail("invalid", "Only a VM takes a database certificate", D{"recovery": "revise_request", "machine": c["name"]})
		}
		return c, app
	}
	grants := filter(dicts(d["access"]), func(g D) bool {
		return e.grantedMachine(n, databaseGrant{VMID: integer(g["vmid"]), AllocationID: str(g["allocation_id"])}) != nil
	})
	bind, unbind := []D{}, []D{}
	for _, v := range arr(a["revoke"]) {
		c, app := pair(v)
		if app != nil && obj(app["database"])["shared"] == d["id"] {
			unbind = append(unbind, app)
		}
		grants = filter(grants, func(g D) bool { return integer(g["vmid"]) != integer(c["vmid"]) })
	}
	for _, v := range arr(a["grant"]) {
		c, app := pair(v)
		if app != nil {
			if b := obj(app["database"]); len(b) > 0 && b["shared"] != d["id"] {
				failSaying("conflict", "", "The app {app} already uses another database or role; revoke it first", D{"app": app["name"]}, D{"recovery": "revise_request"})
			}
			bind = append(bind, app)
		}
		if !slices.ContainsFunc(grants, func(g D) bool { return integer(g["vmid"]) == integer(c["vmid"]) }) {
			grants = append(grants, D{"vmid": c["vmid"], "allocation_id": c["allocation_id"], "by": w["sub"], "at": now()})
		}
	}
	if len(grants) > sharedDatabaseGrants {
		fail("invalid", "A shared database takes at most 20 grants", D{"recovery": "revise_request"})
	}
	planned := merge(d, D{"access": grants})
	if dry || a["grant"] == nil && a["revoke"] == nil {
		return D{"database": e.publicSharedDatabase(planned), "dry_run": dry}
	}
	e.Transaction(func(tx *Execution) {
		tx.S.Put(sharedDatabaseKind, d["id"], n, planned)
		for _, app := range unbind {
			cur := tx.App(t, app["name"])
			delete(cur, "database")
			tx.S.Put("apps", cur["id"], n, cur)
		}
		for _, app := range bind {
			cur := tx.App(t, app["name"])
			cur["database"] = D{"shared": d["id"], "file": "database-" + str(host["name"]) + "-" + str(d["role"]) + ".env"}
			tx.S.Put("apps", cur["id"], n, cur)
		}
	})
	e.S.Log(str(w["sub"]), n, "database_access_update", D{"database": d["name"], "grant": a["grant"], "revoke": a["revoke"]}, "ok")
	return D{"database": e.publicSharedDatabase(planned), "dry_run": false,
		"connect": "A machine let in finds ~/database-" + str(host["name"]) + "-" + str(d["role"]) + ".env within a minute. An app named in the grant gets DATABASE_URL in its environment and restarts once the file is there."}
}

// sharedAppFile is appDatabaseFile for an app bound to a shared database:
// the file named when it was bound, while the grant stands.
func (s *Store) sharedAppFile(app D) string {
	b := obj(app["database"])
	d := s.Get(sharedDatabaseKind, str(b["shared"]))
	if d == nil || d["state"] == "deleting" || integer(d["tenant_n"]) != integer(app["tenant_n"]) {
		return ""
	}
	c := s.Get("machines", strconv.Itoa(integer(app["vmid"])))
	if c == nil {
		return ""
	}
	for _, g := range dicts(d["access"]) {
		if integer(g["vmid"]) == integer(c["vmid"]) && str(g["allocation_id"]) == str(c["allocation_id"]) {
			return str(b["file"])
		}
	}
	return ""
}

// sharedClients is the database_clients entries of a machine let in to
// shared databases.
func (e *Execution) sharedClients(m D, sign func(csr, role string) string, asked D) []any {
	host := e.sharedHost()
	if host == nil {
		return nil
	}
	out := []any{}
	for _, d := range e.S.Objects(sharedDatabaseKind, integer(m["tenant_n"])) {
		if d["state"] == "deleting" {
			continue
		}
		for _, g := range dicts(d["access"]) {
			if integer(g["vmid"]) != integer(m["vmid"]) || str(g["allocation_id"]) != str(m["allocation_id"]) {
				continue
			}
			key := str(host["name"]) + "/" + str(d["role"])
			c := D{"key": key, "machine": host["name"], "host": host["ip"], "port": 5432, "database": d["role"], "role": d["role"]}
			if cert := sign(str(obj(asked["clients"])[key]), str(d["role"])); cert != "" {
				c["cert"] = cert
			}
			out = append(out, c)
		}
	}
	return out
}

// sharedHostAnswer is the host's part of the answer: every database with
// the addresses let in and whether its role may log in, the ones to drop,
// and a restore to run. It also takes in what the host reported: sizes,
// dumps, drops done and a restore finished.
func (e *Execution) sharedHostAnswer(m, body D) D {
	host := e.sharedHost()
	if host == nil || integer(host["vmid"]) != integer(m["vmid"]) {
		return nil
	}
	report := obj(body["database_shared"])
	sizes, dumps, dropped := obj(report["sizes"]), obj(report["dumps"]), arr(report["dropped"])
	restored := obj(report["restored"])
	dbs, drop := []any{}, []any{}
	var restore D
	for _, d := range e.S.Objects(sharedDatabaseKind) {
		role := str(d["role"])
		changed := false
		if d["state"] == "deleting" {
			if slices.Contains(dropped, any(role)) {
				e.S.Remove(sharedDatabaseKind, d["id"])
				continue
			}
			drop = append(drop, role)
			continue
		}
		if v, ok := sizes[role]; ok {
			used := num(v)
			login := used <= num(d["gb"])*GiB
			if d["used_bytes"] != used || d["login"] != login || d["state"] != "ready" {
				d["used_bytes"], d["login"], d["state"], changed = used, login, "ready", true
			}
		}
		if list, ok := dumps[role].([]any); ok {
			kept := []any{}
			for _, x := range list {
				if v := obj(x); sharedDump.MatchString(str(v["name"])) && len(kept) < 14 {
					kept = append(kept, D{"name": v["name"], "bytes": integer(v["bytes"])})
				}
			}
			if !equal(d["dumps"], kept) {
				d["dumps"], changed = kept, true
			}
		}
		r := obj(d["restore"])
		if r["state"] == "pending" {
			if restored["id"] == r["id"] {
				r["state"], r["error"], changed = "done", restored["error"], true
				if str(restored["error"]) != "" {
					r["state"] = "failed"
				}
				d["restore"] = r
			} else if restore == nil {
				restore = D{"id": r["id"], "database": role, "dump": r["dump"]}
			}
		}
		if changed {
			e.S.Put(sharedDatabaseKind, d["id"], integer(d["tenant_n"]), d)
		}
		rules := []any{}
		n := integer(d["tenant_n"])
		for _, g := range dicts(d["access"]) {
			if c := e.grantedMachine(n, databaseGrant{VMID: integer(g["vmid"]), AllocationID: str(g["allocation_id"])}); c != nil && str(c["ip"]) != "" {
				rules = append(rules, c["ip"])
			}
		}
		dbs = append(dbs, D{"name": role, "login": d["login"] != false, "ips": rules})
	}
	out := D{"databases": dbs, "drop": drop}
	if restore != nil {
		out["restore"] = restore
	}
	return out
}
