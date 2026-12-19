package carrel

// Apps that sleep when idle (#2009, item 10). A service is an app that runs
// on the site's service host and sleeps without requests; a member reaches
// both kinds with the app tools. The records stay where they were: a
// service keeps its table, versions, previews, schedules and GitHub link,
// so nothing moves and no member has to act. One tenant has one name space:
// a name is an app or a service, never both.
//
// The schema does not change, so the release before this one still opens
// the database. An operation stored under an old service name is refused
// at retry with the name that replaced it, as other renames are.

// sleeping reports whether name is a service of tenant t.
func (e *Execution) sleeping(t D, name any) bool {
	return str(name) != "" && e.S.Get("services", serviceID(integer(t["n"]), str(name))) != nil
}

// asService turns app arguments into the service handler's: the app's
// name is the service.
func asService(a D, from string) D {
	out := without(a, from)
	out["service"] = a[from]
	return out
}

// sleepingApp presents a service as an app: runs_on says where it runs.
func sleepingApp(r D) D {
	s, ok := r["service"]
	if !ok {
		return r
	}
	r = without(r, "service")
	if app, isApp := copyValue(s).(D); isApp {
		app["runs_on"] = "service_host"
		r["app"] = app
	} else {
		// A part's answer names the app only.
		r["app"] = s
	}
	return r
}

// appRoute is every app tool: an app on a machine goes to AppTool, an app
// that sleeps when idle to the service handlers.
func (e *Execution) appRoute(tool string, a, w, t D) D {
	n := integer(t["n"])
	switch tool {
	case "app_list":
		apps := arr(e.AppTool(tool, a, t)["apps"])
		for _, f := range e.S.Objects("services", n) {
			app := e.PublicService(f)
			app["runs_on"] = "service_host"
			apps = append(apps, app)
		}
		return D{"apps": apps}
	case "app_create":
		if a["image"] == nil {
			if e.sleeping(t, a["name"]) {
				fail("conflict", "An app with this name already exists; unlink it first")
			}
			for _, k := range []string{"machine", "repo", "start", "port"} {
				if a[k] == nil {
					failSaying("invalid", k, "An app on a machine needs machine, repo, start and port; an app that sleeps when idle needs image", nil, D{"recovery": "revise_request"})
				}
			}
			if integer(a["port"]) < 1024 {
				failSaying("invalid", "port", "An app on a machine listens on port 1024 or more", nil, D{"recovery": "revise_request"})
			}
			return e.AppTool(tool, a, t)
		}
		if a["machine"] != nil || a["repo"] != nil || a["mode"] != nil || a["build"] != nil || a["start"] != nil || a["protected_only"] != nil || a["branch"] != nil {
			fail("invalid", "An app with image sleeps on the service host: give no machine, repo, mode, build, start, branch or protected_only", D{"recovery": "revise_request"})
		}
		if e.S.Get("apps", appID(n, str(a["name"]))) != nil {
			fail("conflict", "An app with this name already exists; unlink it first")
		}
		// A new name makes the app; an app that sleeps already gets a new
		// version, as one deploy call always did.
		return sleepingApp(e.ServiceTool("app_deploy", asService(a, "name"), t))
	case "app_deploy":
		if !e.sleeping(t, a["app"]) {
			if serviceOnly(a) {
				fail("invalid", "image and the sleeping settings are for an app that sleeps when idle", D{"recovery": "revise_request"})
			}
			if a["release"] == nil {
				failSaying("invalid", "release", "An app on a machine deploys a stored release: give release from app_get", nil, D{"recovery": "revise_request"})
			}
			return e.AppTool(tool, a, t)
		}
		if a["release"] != nil {
			fail("invalid", "release is for an app on a machine; an app that sleeps when idle deploys an image", D{"recovery": "revise_request"})
		}
		return sleepingApp(e.ServiceTool("app_deploy", asService(a, "app"), t))
	case "app_update":
		if !e.sleeping(t, a["app"]) {
			e.App(t, a["app"])
			fail("invalid", "app_update changes an app that sleeps when idle; an app on a machine keeps its settings in its repository", D{"recovery": "revise_request"})
		}
		return sleepingApp(e.serviceUpdate(asService(a, "app"), w, t))
	case "app_schedule_create", "app_schedule_delete":
		if !e.sleeping(t, a["app"]) {
			fail("not_found", "Schedules are for an app that sleeps when idle; no such app in this tenant")
		}
		return sleepingApp(e.ServiceTool(tool, asService(a, "app"), t))
	case "app_delete":
		if e.sleeping(t, a["app"]) {
			r := e.ServiceTool(tool, asService(a, "app"), t)
			if !boolean(a["dry_run"]) {
				// A new app of the same name is not granted by accident.
				e.dropEnvRecipients(n, map[string]bool{serviceID(n, str(a["app"])): true})
			}
			return sleepingApp(r)
		}
	case "app_get", "app_logs_get", "app_rollback":
		if e.sleeping(t, a["app"]) {
			return sleepingApp(e.ServiceTool(tool, asService(a, "app"), t))
		}
	}
	return e.AppTool(tool, a, t)
}

// serviceOnly reports whether a names an argument only a sleeping app takes.
func serviceOnly(a D) bool {
	for _, k := range []string{"image", "instance", "max_instances", "memory_mb", "idle_seconds", "timeout_seconds", "wake_path"} {
		if a[k] != nil {
			return true
		}
	}
	return false
}
