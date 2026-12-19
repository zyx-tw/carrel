package carrel

// Tool names follow one vocabulary (#1490, PLAN section 4): a tool is
// <noun>_<verb>, and the verb is one of toolVerbs. Making a thing is always
// create and removing one always delete, whatever the thing is.

// toolVerbs are the verbs a core tool's name may end with. whoami is the
// one tool without a verb. A new verb is added here only when none of these
// says what the tool does.
var toolVerbs = []string{
	// Reading.
	"get", "list",
	// The life of a thing.
	"create", "update", "delete", "rename", "import",
	// Joining two things that both stay.
	"attach", "detach",
	// Asking and deciding.
	"approve", "reject", "plan", "apply",
	// What a thing is told to do.
	"deploy", "rollback", "retry", "cancel", "run", "test", "rotate", "upload", "trust", "reset",
	"power", "freeze", "thaw", "migrate", "unfence", "drain", "undrain", "suspend", "resume",
	"pair", "revoke", "transfer",
}

// renamedTools maps each tool name from before the vocabulary to what
// replaced it. Nothing accepts an old name: a call with one is refused,
// and the refusal names the replacement so the caller reads the tools again.
var renamedTools = map[string]string{
	"skills_list":          "skill_list",
	"machine_resize":       "machine_update",
	"machine_access":       "access_update",
	"database_access":      "access_update",
	"env_access":           "access_update",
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
	"usage_report":         "tenant_list",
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
	"service_remove":       "app_delete",
	"service_logs":         "app_logs_get",
	"request_list_all":     "request_list with all true",
	"machine_media":        "machine_iso_attach or machine_iso_detach",
	"service_env":          "access_update with env, then env_upload",
	"service_registry":     "app_update with registry",
	"service_link":         "app_update with link",
	"service_schedule":     "app_schedule_create or app_schedule_delete",
	// Folded into another tool (#2009).
	"usage_get":              "tenant_list",
	"quota_request":          "request_create with kind quota",
	"domain_request":         "request_create with kind domain",
	"port_request":           "request_create with kind port",
	"public_ip_request":      "request_create with kind public_ip",
	"site_request":           "request_create with kind site",
	"machine_access_update":  "access_update with machine",
	"database_access_update": "access_update with database or machine",
	"env_access_update":      "access_update with env",
	// A service is an app that sleeps when idle (#2009).
	"service_deploy":          "app_create with image, or app_deploy",
	"service_get":             "app_get",
	"service_list":            "app_list",
	"service_logs_get":        "app_logs_get",
	"service_rollback":        "app_rollback",
	"service_delete":          "app_delete",
	"service_update":          "app_update, or access_update with env for variables",
	"service_schedule_create": "app_schedule_create",
	"service_schedule_delete": "app_schedule_delete",
}

// unknownTool is the refusal for a name no tool has.
func unknownTool(name string) D {
	if now, ok := renamedTools[name]; ok {
		return D{"code": "invalid", "message": name + " was renamed: use " + now + ". List the tools again for the arguments, some of which were renamed too", "recovery": "revise_request", "renamed_to": now}
	}
	return D{"code": "invalid", "message": "Unknown tool or missing required field"}
}
