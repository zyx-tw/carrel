package carrel

import (
	"database/sql"
	"encoding/json"
)

// Schema 7 (#1490): stored operations take the names of the one tool
// vocabulary. An operation keeps the tool and the arguments it was
// submitted with, and a retry runs them again, so a row with an old name
// would be one carrel no longer runs. The audit log and the event log are
// history and keep the names of their time.
//
// The two tables are the names as this migration found them. They are a
// copy on purpose: a later rename must not change what this one did.

var schema7Tools = map[string]string{
	"skills_list":          "skill_list",
	"machine_resize":       "machine_update",
	"machine_access":       "machine_access_update",
	"database_access":      "database_access_update",
	"env_access":           "env_access_update",
	"machine_reset_access": "machine_access_reset",
	"machine_metrics":      "machine_metrics_get",
	"machine_console_url":  "machine_console_create",
	"ssh_key_add":          "ssh_key_create",
	"ssh_key_remove":       "ssh_key_delete",
	"port_open":            "port_create",
	"port_close":           "port_delete",
	"domain_add":           "domain_create",
	"domain_remove":        "domain_delete",
	"domain_proxy":         "domain_update",
	"peer_allow":           "peer_create",
	"peer_revoke":          "peer_delete",
	"vip_add":              "vip_create",
	"vip_remove":           "vip_delete",
	"vpn_client_add":       "vpn_client_create",
	"vpn_client_remove":    "vpn_client_delete",
	"public_ip_bind":       "public_ip_attach",
	"public_ip_release":    "public_ip_delete",
	"audit_log":            "audit_list",
	"usage_report":         "usage_get",
	"quota_set":            "quota_update",
	"site_access_set":      "site_access_update",
	"plugin_record_forget": "plugin_record_delete",
	"source_add":           "source_create",
	"zone_add":             "zone_create",
	"zone_remove":          "zone_delete",
	"app_link":             "app_create",
	"app_unlink":           "app_delete",
	"app_logs":             "app_logs_get",
	"env_remove":           "env_delete",
	"runner_add":           "runner_create",
	"runner_remove":        "runner_delete",
	"webhook_add":          "webhook_create",
	"webhook_remove":       "webhook_delete",
	"service_remove":       "service_delete",
	"service_logs":         "service_logs_get",
}

// schema7Args is keyed by the tool's new name: the argument it had, and
// the one it has now.
var schema7Args = map[string]map[string]string{
	"ssh_key_delete":    {"id": "ssh_key_id"},
	"port_delete":       {"id": "port_id"},
	"peer_delete":       {"id": "peer_id"},
	"request_approve":   {"id": "request_id"},
	"request_reject":    {"id": "request_id"},
	"operation_get":     {"id": "operation_id"},
	"operation_retry":   {"id": "operation_id"},
	"operation_cancel":  {"id": "operation_id"},
	"domain_delete":     {"name": "domain"},
	"domain_update":     {"name": "domain"},
	"domain_transfer":   {"name": "domain"},
	"vip_delete":        {"name": "vip"},
	"vpn_client_delete": {"name": "vpn_client"},
	"image_delete":      {"name": "image"},
	"zone_delete":       {"name": "zone"},
	"skill_get":         {"name": "skill"},
	"service_deploy":    {"name": "service"},
	"env_upload":        {"set": "env"},
	"env_access_update": {"set": "env"},
	"env_delete":        {"set": "env"},
}

func schema7RenameOperation(d D) bool {
	if d["plugin"] != nil {
		// A plugin's operation carries the plugin's own names.
		return false
	}
	tool, args := str(d["tool"]), obj(d["args"])
	if args == nil {
		args = D{}
	}
	before := tool
	// The fingerprint hashes the tool and the arguments as they were
	// submitted. A run may have changed the stored arguments since (a bound
	// machine is kept by its VMID), and then the submitted ones are gone.
	submitted := d["fingerprint"] == digest(string(encoded([]any{tool, withoutPortalKeys(args)})))
	renamed := false
	if tool == "machine_media" {
		// One tool with an action became two tools.
		tool = "machine_iso_detach"
		if args["action"] == "insert" {
			tool = "machine_iso_attach"
		} else {
			delete(args, "iso")
		}
		delete(args, "action")
	} else if to, ok := schema7Tools[tool]; ok {
		tool = to
	}
	for old, to := range schema7Args[tool] {
		v, has := args[old]
		if !has {
			continue
		}
		if _, taken := args[to]; !taken {
			args[to] = v
		}
		delete(args, old)
		renamed = true
	}
	if tool == before && !renamed {
		return false
	}
	d["tool"], d["args"] = tool, args
	// The fingerprint follows only when the stored arguments are the
	// submitted ones: it is then what the operation queue computes for the
	// same call under the new names. Otherwise it stays, and a resubmission
	// with the same key answers conflict, never the wrong operation.
	if submitted {
		d["fingerprint"] = digest(string(encoded([]any{tool, withoutPortalKeys(args)})))
	}
	return true
}

func schema7RenameOperations(tx *sql.Tx) error {
	type row struct{ id, data string }
	rs, err := tx.Query(`SELECT id,data FROM objects WHERE kind='operations'`)
	if err != nil {
		return err
	}
	var rows []row
	for rs.Next() {
		var r row
		if err := rs.Scan(&r.id, &r.data); err != nil {
			rs.Close()
			return err
		}
		rows = append(rows, r)
	}
	if err := rs.Err(); err != nil {
		rs.Close()
		return err
	}
	rs.Close()
	for _, r := range rows {
		var d D
		if err := json.Unmarshal([]byte(r.data), &d); err != nil {
			return err
		}
		if !schema7RenameOperation(d) {
			continue
		}
		if _, err := tx.Exec(`UPDATE objects SET data=? WHERE kind='operations' AND id=? AND data=?`, string(encoded(d)), r.id, r.data); err != nil {
			return err
		}
	}
	return nil
}
