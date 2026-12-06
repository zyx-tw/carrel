package carrel

// service_update changes a service's settings in one call: its environment
// (env), its registry credentials (registry) and its GitHub link (link), each
// given to set it or named in clear to remove it. A part runs the way its
// own tool did before the three were one.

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
			fail("invalid", part+" is both given and in clear; choose one", D{"recovery": "revise_request"})
		}
		if !given && !cleared[part] {
			continue
		}
		calls[part] = merge(obj(a[part]), D{"service": f["name"], "clear": cleared[part]})
	}
	if len(calls) == 0 {
		fail("invalid", "Give env, registry or link, or name one of them in clear", D{"recovery": "revise_request"})
	}
	run := func(part string, dry bool) D {
		args := merge(calls[part], D{"dry_run": dry})
		switch part {
		case "link":
			return e.serviceLink(args, t)
		case "registry":
			return e.serviceRegistry(args, w, t)
		}
		return e.serviceEnv(args, w, t)
	}
	// Every part is checked before one is applied: a part refuses before its
	// first write, so a dry pass over all of them leaves nothing half done.
	out := D{"service": f["name"]}
	for _, pass := range []bool{true, false} {
		if !pass && dry {
			break
		}
		for _, part := range serviceUpdateParts {
			if calls[part] == nil {
				continue
			}
			r := run(part, pass)
			// The accounting of the part that builds is the call's.
			if q := r["quota_after"]; q != nil {
				out["quota_after"] = q
			}
			out[part] = without(r, "dry_run", "quota_after")
		}
	}
	return out
}
