package carrel

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// Plugins from the registry (#1995). The registry is one file of the plugins
// a site can install, each at its newest version, with its archive's url and
// sha256 and the Proxmox VE privileges and settings it needs. An admin lists
// it with plugin_list, and installs or removes a plugin with plugin_create
// and plugin_delete.
//
// carrel keeps none of it. The host of the site reads the registry from its
// own site file (plugin_registry) and does the work: node-agent.py's
// plugin_state and plugin_want call root's `carrel plugin` command there
// (scripts/carrel-cli.py). carrel passes on only a plugin's name, its
// settings and who asked, so a control plane cannot choose the archive or
// the privileges a plugin gets.

// pluginSetting is a setting's value: it goes into an ACL path, a script
// argument and the plugin's environment file.
var pluginSetting = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

func (e *Execution) pluginHost(op string, args D) D {
	if e.P.Config.NoMachines {
		fail("unsupported", "This site has no nodes, so it runs no plugins", D{"recovery": "none"})
	}
	return obj(e.Call(merge(D{"op": op}, args)))
}

// pluginReported is each plugin's versions as the nodes report them now.
func (e *Execution) pluginReported() map[string][]string {
	out := map[string][]string{}
	now := time.Now()
	for _, n := range e.P.nodeConfigs() {
		for _, pl := range e.P.Hub.Plugins(n.Name, now) {
			v := pl.Version
			if !pl.Supported {
				v += " (" + pl.Reason + ")"
			}
			if !slices.Contains(out[pl.Name], v) {
				out[pl.Name] = append(out[pl.Name], v)
			}
		}
	}
	return out
}

// pluginStateOf is one plugin's state: what was asked last, and whether it is done.
// A failed install of an archive the registry no longer lists is past: the
// registry changed since, and a new try may work.
func pluginStateOf(installed, latest, sha string, wanted, last D) string {
	switch {
	case str(wanted["action"]) == "install":
		return "installing"
	case str(wanted["action"]) == "remove":
		return "removing"
	case str(last["result"]) == "failed" && (str(last["sha256"]) == "" || str(last["sha256"]) == sha):
		return "failed"
	case installed == "":
		return "available"
	case latest != "" && installed != latest:
		return "update_available"
	}
	return "installed"
}

func (e *Execution) pluginList() D {
	st := e.pluginHost("plugin_state", D{})
	installed := map[string]string{}
	for _, p := range dicts(st["installed"]) {
		installed[str(p["name"])] = str(p["version"])
	}
	wanted, last, reported := obj(st["wanted"]), obj(st["last"]), e.pluginReported()
	rows := []any{}
	listed := map[string]bool{}
	for _, p := range dicts(st["registry"]) {
		name := str(p["name"])
		listed[name] = true
		row := D{
			"name": name, "description": p["description"], "version": p["version"], "installed": installed[name],
			"state":    pluginStateOf(installed[name], str(p["version"]), str(p["sha256"]), obj(wanted[name]), obj(last[name])),
			"settings": p["settings"], "pve": p["pve"], "network": p["network"],
		}
		rows = append(rows, pluginRowExtras(row, obj(last[name]), reported[name]))
	}
	names := []string{}
	for name := range installed {
		if !listed[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		// Installed from the site file, or no longer in the registry: it keeps running.
		row := D{"name": name, "installed": installed[name], "in_registry": false,
			"state": pluginStateOf(installed[name], "", "", obj(wanted[name]), obj(last[name]))}
		rows = append(rows, pluginRowExtras(row, obj(last[name]), reported[name]))
	}
	out := D{"plugins": rows, "registry": st["registry_url"]}
	if st["registry_error"] != nil {
		out["registry_error"] = st["registry_error"]
	}
	return out
}

func pluginRowExtras(row, last D, reported []string) D {
	if len(last) > 0 {
		row["last"] = merge(pick(last, "action", "result", "version", "detail", "by"), D{"at": eventTime(last["at"])})
	}
	if reported != nil {
		row["running"] = reported
	}
	return row
}

// pluginEntry is the registry's entry of name, from the host, and what is installed.
func (e *Execution) pluginEntry(name string) (D, string) {
	st := e.pluginHost("plugin_state", D{})
	if st["registry_error"] != nil {
		failSaying("unavailable", "", "The host cannot read the plugin registry: {why}", D{"why": str(st["registry_error"])}, D{"recovery": "retry_later"})
	}
	installed := ""
	for _, p := range dicts(st["installed"]) {
		if str(p["name"]) == name {
			installed = str(p["version"])
		}
	}
	for _, p := range dicts(st["registry"]) {
		if str(p["name"]) == name {
			return p, installed
		}
	}
	return nil, installed
}

func (e *Execution) pluginCreate(a, w D) D {
	name := str(a["plugin"])
	entry, installed := e.pluginEntry(name)
	if entry == nil {
		failSaying("not_found", "plugin", "The registry has no plugin {plugin}", D{"plugin": name}, D{"recovery": "use_plugin_list"})
	}
	settings := obj(a["settings"])
	need := []string{}
	for _, s := range arr(entry["settings"]) {
		need = append(need, str(s))
	}
	for key, v := range settings {
		if !slices.Contains(need, key) {
			failSaying("invalid", "settings", "{plugin} has no setting {setting}; it takes: {settings}", D{"plugin": name, "setting": key, "settings": pluginSettingNames(need)}, D{"recovery": "revise_request"})
		}
		if !pluginSetting.MatchString(str(v)) {
			failSaying("invalid", "settings", "Setting {setting} is letters, digits, '.', '_' and '-', at most 63", D{"setting": key}, D{"recovery": "revise_request"})
		}
	}
	for _, key := range need {
		if _, ok := settings[key]; !ok {
			failSaying("invalid", "settings", "{plugin} needs the setting {setting}; it takes: {settings}", D{"plugin": name, "setting": key, "settings": pluginSettingNames(need)}, D{"recovery": "revise_request"})
		}
	}
	grants := []any{}
	for _, g := range dicts(entry["pve"]) {
		path := str(g["path"])
		for key, v := range settings {
			path = strings.ReplaceAll(path, "{"+key+"}", str(v))
		}
		grants = append(grants, D{"path": path, "privs": g["privs"]})
	}
	plan := D{
		"name": name, "version": entry["version"], "installed": installed, "description": entry["description"],
		"pve": grants, "network": entry["network"], "env_file": entry["env_file"], "settings": settings,
	}
	if boolean(a["dry_run"]) {
		return D{"plugin": plan, "dry_run": true}
	}
	if str(a["confirm"]) != name {
		failSaying("confirmation_required", "confirm", "Set confirm to {plugin} after reading the dry run's pve and network", D{"plugin": name}, D{"recovery": "confirm"})
	}
	e.pluginHost("plugin_want", D{"install": D{"name": name, "settings": settings}, "by": str(w["username"])})
	return D{"plugin": merge(plan, D{"state": "installing"}), "next": "plugin_list shows the result in a minute or two"}
}

func pluginSettingNames(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func (e *Execution) pluginDelete(a, w D) D {
	name := str(a["plugin"])
	st := e.pluginHost("plugin_state", D{})
	installed := ""
	for _, p := range dicts(st["installed"]) {
		if str(p["name"]) == name {
			installed = str(p["version"])
		}
	}
	if installed == "" {
		failSaying("not_found", "plugin", "This site has no plugin {plugin} installed", D{"plugin": name}, D{"recovery": "use_plugin_list"})
	}
	plan := D{"name": name, "installed": installed}
	if boolean(a["dry_run"]) {
		return D{"plugin": plan, "dry_run": true}
	}
	if str(a["confirm"]) != name {
		failSaying("confirmation_required", "confirm", "Set confirm to {plugin}", D{"plugin": name}, D{"recovery": "confirm"})
	}
	e.pluginHost("plugin_want", D{"remove": name, "by": str(w["username"])})
	return D{"plugin": merge(plan, D{"state": "removing"}), "next": "plugin_list shows the result in a minute or two"}
}
