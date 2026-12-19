package carrel

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Compact only the presentation. Durable results retain the full accounting
// and allocation identities for retries, diagnostics and detail=full clients.
// Every result goes to a model, so the default says what a caller needs for
// its next step and each tool's description says where the rest is (#1744,
// #1751). The site's own pages ask for detail=full where they show more.
func memberResponse(tool string, args, result D) D {
	if args["detail"] == "full" {
		return result
	}
	if !boolean(result["ok"]) {
		return errorSummary(result)
	}
	if tool == "node_list" {
		return nodeListSummary(result)
	}
	r := merge(result)
	if !named("admin_tools", tool) {
		r = clone(result)
	}
	r = quotaChange(r)
	if boolean(args["dry_run"]) || tool == "deployment_plan" {
		return r
	}
	if op, ok := r["operation"]; ok {
		r["operation"] = operationSummary(obj(op))
		if obj(op)["state"] == "succeeded" {
			r = without(r, "quota_after", "dry_run")
		}
	}
	if len(obj(r["delta"])) == 0 {
		delete(r, "delta")
	}
	switch tool {
	case "operation_list":
		return operationListSummary(r)
	case "catalog_get":
		return catalogSummary(r)
	case "capacity_get":
		r["capacity"] = capacitySummary(obj(r["capacity"]))
		return r
	case "whoami", "tenant_list":
		return tenantsSummary(tool, r)
	case "quota_get":
		return quotaSummary(r)
	case "audit_list":
		return auditSummary(r)
	case "request_list":
		return requestsSummary(r)
	case "machine_metrics_get":
		r["metrics"] = metricsSummary(dicts(r["metrics"]))
		return r
	case "ssh_key_create", "ssh_key_delete":
		return without(r, "quota_after", "delta", "dry_run")
	case "machine_list":
		r["machines"] = each(r["machines"], machineListRow)
	case "app_list":
		r["apps"] = each(r["apps"], func(a D) D {
			if a["runs_on"] == "service_host" {
				return merge(serviceListRow(a), D{"runs_on": "service_host"})
			}
			return appListRow(a)
		})
	}
	if ops, ok := r["operations"]; ok {
		r["operations"] = each(ops, operationSummary)
	}
	if named("admin_tools", tool) {
		return r
	}
	if ms, ok := r["machines"]; ok && tool != "machine_list" {
		r["machines"] = each(ms, machineSummary)
	}
	if m, ok := r["machine"].(D); ok {
		r["machine"] = changedMachine(tool, m)
	}
	if a, ok := r["app"].(D); ok {
		if a["runs_on"] == "service_host" {
			r["app"] = merge(serviceSummary(a), D{"runs_on": "service_host"})
		} else {
			r["app"] = appSummary(a)
		}
	}
	if s, ok := r["service"].(D); ok {
		r["service"] = serviceSummary(s)
	}
	if part, ok := r["env"].(D); ok && part["service"] != nil {
		// app_update answers with the version each part built.
		r["env"] = merge(part, D{"service": serviceSummary(obj(part["service"]))})
	}
	for _, kind := range []string{"ports", "domains", "peers", "networks", "vips"} {
		if values, exists := r[kind]; exists {
			r[kind] = each(values, func(g D) D { return grantSummary(kind, g) })
		}
	}
	return r
}

// each applies f to every object of a list.
func each(list any, f func(D) D) []D {
	out := []D{}
	for _, v := range dicts(list) {
		out = append(out, f(v))
	}
	return out
}

func operationSummary(op D) D {
	// Failures, partial cleanup and recovery instructions stay intact. Only
	// the quota table of a refusal goes (its violations name what is over) and
	// the machines it names get short.
	if op["state"] != "succeeded" {
		r := errorSummary(op)
		if ms, ok := r["machines"]; ok {
			r["machines"] = each(ms, machineSummary)
		}
		return r
	}
	r := pick(op, "id", "tool", "state", "done", "next_action", "resource_changes")
	if op["created_at"] != nil && op["updated_at"] != nil {
		r["duration_seconds"] = math.Round((num(op["updated_at"])-num(op["created_at"]))*1000) / 1000
	}
	result := without(obj(op["result"]), "ok", "resource_changes", "quota_before", "quota_after", "dry_run", "deployment")
	if len(obj(result["delta"])) == 0 {
		delete(result, "delta")
	} else {
		result["delta"] = rounded(result["delta"])
	}
	result = pluginResultSummary(result)
	if m, ok := result["machine"].(D); ok {
		result["machine"] = changedMachine(str(op["tool"]), m)
		delete(result, "nics") // Named NICs are already included in the machine summary.
	}
	for _, key := range []string{"machines", "updated_machines"} {
		if ms, ok := result[key]; ok {
			result[key] = each(ms, func(m D) D { return changedMachine(str(op["tool"]), m) })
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

// machineSummary is one machine for a caller that will use it: what it is,
// whether it is up and how to reach it. A check that is in order is left out:
// access is there only when traffic is limited, network_verification only
// before it is verified, lab_ca and netbox only with something to act on.
// resize names the next step; its commands are in the result of
// machine_update and in detail=full (#1751).
func machineSummary(m D) D {
	r := pick(m, "name", "site", "kind", "cpu", "memory_mb", "disk_gb", "data_disk_gb", "data_disks", "state", "power_state", "ssh_ready", "reason", "ssh", "ssh_short", "ssh_config", "tunnel", "install", "ip", "public_ip", "ipv6", "database", "labels", "created_by", "admin_action")
	// A machine from before #182 is shown with the spelling of today.
	r["image"] = imageName(str(m["image"]))
	if len(obj(r["labels"])) == 0 {
		delete(r, "labels")
	}
	if access := obj(m["access"]); access["inbound"] != nil && access["inbound"] != "tenant" || len(arr(access["allowed_connections"])) > 0 {
		r["access"] = pick(access, "inbound", "allowed_connections")
	}
	if v := m["network_verification"]; v != nil && v != "verified" {
		r["network_verification"] = v
	}
	if ca := obj(m["lab_ca"]); len(ca) > 0 && (ca["applied"] != "applied" || len(arr(ca["grants"])) > 0) {
		r["lab_ca"] = ca
	}
	if failure := obj(m["netbox"])["last_error"]; failure != nil && failure != "" {
		r["netbox"] = D{"last_error": failure}
	}
	if resize := obj(m["resize"]); len(resize) > 0 {
		r["resize"] = pick(resize, "next_action")
	}
	if len(arr(m["nics"])) > 0 {
		r["nics"] = each(m["nics"], func(nic D) D { return pick(nic, "index", "network_name", "mode", "ip", "prefix", "mtu") })
	}
	if readiness, ok := m["readiness"]; ok {
		r["readiness"] = readinessSummary(obj(readiness))
	}
	return r
}

// readinessSummary keeps what the guest last said. freshness is there when
// the report is not a current one, and the failed step and the checks when
// there are any.
func readinessSummary(readiness D) D {
	r := pick(readiness, "initialization_status", "application_status", "service_status", "service_port")
	if step := readiness["failed_step"]; step != nil {
		r["failed_step"] = step
	}
	if f := readiness["freshness"]; f != nil && f != "fresh" && f != "not_applicable" {
		r["freshness"], r["reported_at"] = f, readiness["reported_at"]
	}
	if s := readiness["ssh_status"]; s != nil && s != "verified" {
		r["ssh_status"] = s
	}
	if len(arr(readiness["checks"])) > 0 {
		r["checks"] = readiness["checks"]
	}
	return r
}

// changedMachine is the machine in the result of the tool that changed it:
// what that tool changed is there in full.
func changedMachine(tool string, m D) D {
	r := machineSummary(m)
	switch tool {
	case "machine_update":
		r = merge(r, pick(m, "resize"))
	case "access_update", "deployment_apply":
		r = merge(r, pick(m, "access"))
	}
	return r
}

// machineListRow is one machine in machine_list: enough to pick a target and the
// next call. machine_get has the rest (#1744). reason and labels are there
// only for a machine that has them.
func machineListRow(m D) D {
	r := pick(m, "name", "site", "kind", "state", "power_state", "ip", "cpu", "memory_mb", "disk_gb", "ssh_short", "reason", "labels", "admin_action")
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
	r := pick(n, "name", "drained", "drained_since", "guests", "error")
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
