package carrel

// service_update changes a service's settings in one call: its environment
// (env), its registry credentials (registry) and its GitHub link (link), each
// given to set it or named in clear to remove it. A part runs the way its
// own tool did before the three were one, and the parts of one call are
// written in one transaction: all of them, or none (#1498).

// serviceUpdateParts is the order the parts are applied in. env is last: it
// is the one that starts a build.
var serviceUpdateParts = []string{"link", "registry", "env"}

func (e *Execution) serviceUpdate(a, w, t D) D {
	dry := boolean(a["dry_run"])
	f := e.Service(t, a["service"])
	cleared := map[string]bool{}
	for _, part := range arr(a["clear"]) {
		cleared[str(part)] = true
	}
	// The arguments each part's handler takes, in the order they are applied.
	calls := map[string]D{}
	for _, part := range serviceUpdateParts {
		given := a[part] != nil
		if given && cleared[part] {
			failSaying("invalid", "", "{part} is both given and in clear; choose one", D{"part": part}, D{"recovery": "revise_request"})
		}
		if !given && !cleared[part] {
			continue
		}
		calls[part] = merge(obj(a[part]), D{"service": f["name"], "clear": cleared[part]})
	}
	if len(calls) == 0 {
		fail("invalid", "Give env, registry or link, or name one of them in clear", D{"recovery": "revise_request"})
	}
	// Previews a link change removed: the gateway still routes to them.
	removed := false
	out := D{"service": f["name"]}
	// on is the execution the pass runs on: the transaction's own for the
	// real pass. A read on any other store would wait for the connection the
	// transaction holds.
	pass := func(on *Execution, dry bool) {
		for _, part := range serviceUpdateParts {
			if calls[part] == nil {
				continue
			}
			args := merge(calls[part], D{"dry_run": dry})
			var r D
			switch part {
			case "link":
				var gone bool
				r, gone = on.serviceLink(args, t)
				removed = removed || gone
			case "registry":
				r = on.serviceRegistry(args, w, t)
			default:
				r = on.serviceEnv(args, w, t)
			}
			// The accounting of the part that builds is the call's.
			if q := r["quota_after"]; q != nil {
				out["quota_after"] = q
			}
			out[part] = without(r, "dry_run", "quota_after")
		}
	}
	// Every part is checked before one is applied, so a call that names a
	// part wrongly is refused whole, with nothing written.
	pass(e, true)
	if dry {
		return out
	}
	// A write that fails after a part was applied undoes that part too.
	e.Transaction(func(tx *Execution) { pass(tx, false) })
	if removed {
		// After the commit: the maintenance loop reads what is stored.
		e.P.kickMaintenance()
	}
	return out
}
