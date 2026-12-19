package carrel

// access_update is one tool for who may use a thing (#2009): who may sign
// in to a machine, which machines and apps may log in to a database, which
// apps get an environment set. The thing is machine, database or env; each
// grant or revoke entry names who, as user (a person), machine or app, with
// role for a database. With neither grant nor revoke it shows the lists.
func (e *Execution) updateAccess(a, w, t D) D {
	targets := 0
	for _, k := range []string{"machine", "database", "env"} {
		if a[k] != nil {
			targets++
		}
	}
	if targets != 1 {
		failSaying("invalid", "", "Name one of machine, database or env", nil, D{"recovery": "revise_request"})
	}
	grant, revoke := arr(a["grant"]), arr(a["revoke"])
	entries := append(append([]any{}, grant...), revoke...)
	people := 0
	for _, v := range entries {
		if obj(v)["user"] != nil {
			people++
		}
	}
	if people > 0 && people != len(entries) {
		failSaying("invalid", "grant", "Grant people (user) or machines and apps in one call, not both", nil, D{"recovery": "revise_request"})
	}
	base := pick(a, "tenant", "dry_run")
	if a["env"] != nil {
		apps := func(list []any) []any {
			out := []any{}
			for _, v := range list {
				d := obj(v)
				if d["app"] == nil || len(d) != 1 {
					failSaying("invalid", "grant", "An environment set is for apps: give {\"app\": name} entries", nil, D{"recovery": "revise_request"})
				}
				out = append(out, d["app"])
			}
			return out
		}
		return e.EnvTool("access_update", merge(base, D{"env": a["env"], "grant": apps(grant), "revoke": apps(revoke)}), w, t)
	}
	if a["database"] != nil {
		if people > 0 {
			failSaying("invalid", "grant", "A database is for machines and apps: give machine or app entries", nil, D{"recovery": "revise_request"})
		}
		return e.DatabaseAccess(merge(base, pick(a, "database", "grant", "revoke")), w, t)
	}
	if people > 0 {
		names := func(list []any) []any {
			out := []any{}
			for _, v := range list {
				d := obj(v)
				if len(d) != 1 {
					failSaying("invalid", "grant", "A person's entry has user alone", nil, D{"recovery": "revise_request"})
				}
				out = append(out, d["user"])
			}
			return out
		}
		return e.MachineAccess(merge(base, D{"machine": a["machine"], "grant": names(grant), "revoke": names(revoke)}), w, t)
	}
	if len(entries) > 0 {
		return e.DatabaseAccess(merge(base, pick(a, "machine", "grant", "revoke")), w, t)
	}
	// Both lists of a database machine: access is who logs in to the
	// database, sign_in who signs in to the machine.
	m := e.Machine(t, a["machine"])
	if m["database"] == nil {
		return e.MachineAccess(merge(base, D{"machine": a["machine"]}), w, t)
	}
	out := e.DatabaseAccess(merge(base, D{"machine": a["machine"]}), w, t)
	if str(m["ssh_user_ca"]) != "" {
		out["sign_in"] = e.MachineAccess(merge(base, D{"machine": a["machine"]}), w, t)["access"]
	}
	return out
}
