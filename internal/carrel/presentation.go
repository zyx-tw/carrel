package carrel

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Compact only the MCP presentation. Durable results retain the full accounting
// and allocation identities for retries, diagnostics and detail=full clients.
func memberResponse(tool string, args, result D) D {
	if tool == "node_list" && boolean(result["ok"]) && (args["detail"] == "summary" || args["detail"] == nil && args["node"] == nil) {
		return nodeListSummary(result)
	}
	if named("admin_tools", tool) || args["detail"] == "full" || boolean(args["dry_run"]) || !boolean(result["ok"]) {
		return result
	}
	r := clone(result)
	if op, ok := r["operation"]; ok {
		r["operation"] = operationSummary(obj(op))
		if obj(op)["state"] == "succeeded" {
			r = without(r, "quota_before", "quota_after", "dry_run")
			if len(obj(r["delta"])) == 0 {
				delete(r, "delta")
			}
		}
	}
	if ops, ok := r["operations"]; ok {
		out := []D{}
		for _, op := range dicts(ops) {
			out = append(out, operationSummary(op))
		}
		r["operations"] = out
	}
	if tool == "catalog_get" {
		return catalogSummary(r)
	}
	if tool == "machine_get" || tool == "machine_list" {
		out := []D{}
		for _, m := range dicts(r["machines"]) {
			if tool == "machine_list" {
				out = append(out, machineListRow(m))
			} else {
				out = append(out, machineSummary(m))
			}
		}
		r["machines"] = out
	}
	if tool == "ssh_key_create" || tool == "ssh_key_delete" {
		return without(r, "quota_before", "quota_after", "delta", "dry_run")
	}
	for _, kind := range []string{"ports", "domains", "peers", "networks", "vips"} {
		if values, exists := r[kind]; exists {
			out := []D{}
			for _, g := range dicts(values) {
				out = append(out, grantSummary(kind, g))
			}
			r[kind] = out
		}
	}
	return r
}

func operationSummary(op D) D {
	// Failures, partial cleanup and recovery instructions must stay intact.
	if op["state"] != "succeeded" {
		return op
	}
	r := pick(op, "id", "tool", "state", "done", "next_action", "resource_changes")
	if op["created_at"] != nil && op["updated_at"] != nil {
		r["duration_seconds"] = math.Round((num(op["updated_at"])-num(op["created_at"]))*1000) / 1000
	}
	result := without(obj(op["result"]), "quota_before", "quota_after", "dry_run", "deployment")
	if len(obj(result["delta"])) == 0 {
		delete(result, "delta")
	}
	if m, ok := result["machine"]; ok {
		result["machine"] = machineSummary(obj(m))
		delete(result, "nics") // Named NICs are already included in the machine summary.
	}
	for _, key := range []string{"machines", "updated_machines"} {
		if ms, ok := result[key]; ok {
			out := []D{}
			for _, m := range dicts(ms) {
				out = append(out, machineSummary(m))
			}
			result[key] = out
		}
	}
	if snapshot, ok := result["snapshot"]; ok {
		result["snapshot"] = pick(obj(snapshot), "name", "state", "disk_gb")
		delete(result, "snapshot_storage")
	}
	if port, ok := result["port"]; ok && boolean(obj(port)["own_address"]) {
		// A record of the owner's own address (#1102): its endpoint is theirs.
		result["port"] = pick(obj(port), "id", "machine", "address", "public_port", "port", "proto", "endpoint", "state", "verification", "own_address")
	} else if ok {
		pub := grantSummary("ports", obj(port))
		if op["tool"] == "port_create" {
			pub["endpoint"] = fmt.Sprintf("%s:%d", publicHost, integer(pub["public_port"]))
			pub["verification"] = "routing_configured"
		}
		result["port"] = pub
	}
	if domain, ok := result["domain"]; ok {
		pub := grantSummary("domains", obj(domain))
		if op["tool"] == "domain_create" {
			if pub["sub"] != "*" && !strings.HasPrefix(str(pub["name"]), "*.") && !strings.HasPrefix(str(pub["name"]), "_") {
				pub["url"] = "https://" + str(pub["name"])
			}
			pub["verification"] = "routing_configured"
		}
		result["domain"] = pub
	}
	for singular, plural := range map[string]string{"peer": "peers", "network": "networks", "vip": "vips"} {
		if value, ok := result[singular]; ok {
			result[singular] = grantSummary(plural, obj(value))
		}
	}
	r["result"] = result
	return r
}

func machineSummary(m D) D {
	r := pick(m, "name", "site", "kind", "image", "cpu", "memory_mb", "disk_gb", "data_disk_gb", "state", "power_state", "ssh_ready", "runtime", "reason", "ssh", "ssh_short", "ssh_config", "ssh_short_requires", "ssh_jump", "install", "ip", "access", "network_verification", "resize", "netbox", "public_ip", "ipv6", "lab_ca", "database", "labels")
	// A machine from before #182 is shown with the spelling of today.
	r["image"] = imageName(str(m["image"]))
	if len(arr(m["nics"])) > 0 {
		out := []D{}
		for _, nic := range dicts(m["nics"]) {
			out = append(out, pick(nic, "index", "network_name", "mode", "ip", "prefix", "mtu"))
		}
		r["nics"] = out
	}
	if readiness, ok := m["readiness"]; ok {
		r["readiness"] = pick(obj(readiness), "ssh_ready", "initialization_status", "application_status", "reported_at", "failed_step", "freshness", "ssh_status", "ssh_checked_at")
		if len(arr(obj(readiness)["checks"])) > 0 {
			obj(r["readiness"])["checks"] = obj(readiness)["checks"]
		}
	}
	return r
}

// machineListRow is one machine in machine_list: enough to pick a target and the
// next call. machine_get has the rest (#1744). reason and labels are there
// only for a machine that has them.
func machineListRow(m D) D {
	r := pick(m, "name", "site", "kind", "state", "power_state", "ip", "cpu", "memory_mb", "disk_gb", "ssh_short", "reason", "labels")
	if len(obj(r["labels"])) == 0 {
		delete(r, "labels")
	}
	return r
}

// nodeListSummary is node_list without the inventories: whether each node is
// there and what it has left. A site with one node keeps that node's fields
// at the top level, with the two inventory facts the installer's first job
// reads (scripts/carrel-installer.py).
func nodeListSummary(result D) D {
	r := pick(result, "ok", "control_plane", "stale_nodes", "lagging_nodes", "degraded_nodes")
	if nodes, ok := result["nodes"]; ok {
		out := []D{}
		for _, n := range dicts(nodes) {
			out = append(out, nodeSummary(n))
		}
		r["nodes"] = out
		return r
	}
	r = merge(r, nodeSummary(result))
	if inventory := obj(result["inventory"]); len(inventory) > 0 {
		r["inventory"] = pick(inventory, "node", "programs")
	}
	return r
}

func nodeSummary(n D) D {
	r := pick(n, "name", "drained", "error")
	if agent, ok := n["agent"]; ok {
		r["connected"] = boolean(obj(agent)["connected"])
		if boolean(obj(agent)["certificate_expiring"]) {
			r["certificate_expiring"] = true
		}
	}
	if version := obj(n["programs"])["version"]; version != nil {
		r["version"] = version
	}
	if capacity := obj(n["capacity"]); len(capacity) > 0 {
		remaining := D{}
		for name, v := range obj(capacity["allocatable"]) {
			if left, ok := obj(v)["remaining"]; ok {
				remaining[name] = math.Round(num(left)*100) / 100
			}
		}
		r["remaining"] = remaining
		if mark := obj(capacity["policy"])["storage_watermark"]; mark != nil && mark != "ok" {
			r["storage_watermark"] = mark
		}
	}
	return r
}

// catalogSummary names what a site has, and gives a reason only for what it
// lacks. Each feature's tools, each plugin tool's access and nodes, and the
// build facts of the images are in detail=full.
func catalogSummary(r D) D {
	r["control_plane"] = availability(obj(r["control_plane"]))
	sites := []D{}
	for _, s := range dicts(r["sites"]) {
		sites = append(sites, merge(s, D{"features": availability(obj(s["features"])), "plugins": pluginsSummary(obj(s["plugins"]))}))
	}
	r["sites"] = sites
	environment := D{}
	for image, v := range obj(r["vm_environment"]) {
		environment[image] = pick(obj(v), "packages", "node_archive")
	}
	r["vm_environment"] = environment
	return r
}

// availability turns {name: {available, reason}} into the names that are
// available and the reason for each one that is not.
func availability(all D) D {
	on, off := []string{}, D{}
	for name, v := range all {
		if boolean(obj(v)["available"]) {
			on = append(on, name)
		} else {
			off[name] = obj(v)["reason"]
		}
	}
	sort.Strings(on)
	r := D{"available": on}
	if len(off) > 0 {
		r["unavailable"] = off
	}
	return r
}

// pluginsSummary lists each plugin's tools once, those for admins apart.
func pluginsSummary(plugins D) D {
	tools, admin := D{}, D{}
	for _, t := range dicts(plugins["tools"]) {
		list, plugin := tools, str(t["plugin"])
		if t["access"] == "admin" {
			list = admin
		}
		names, _ := list[plugin].([]string)
		list[plugin] = append(names, str(t["tool"]))
	}
	r := merge(plugins, D{"tools": tools})
	if len(admin) > 0 {
		r["admin_tools"] = admin
	}
	return r
}
