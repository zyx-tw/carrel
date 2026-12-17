package carrel

// siteTools are the tools a site with no machines (no_machines, the main
// site) lists: the ones that need no node. The others stay callable by
// name and answer as before, but an agent is not shown 100 tools that can
// only fail there (#1527).
var siteTools = map[string]bool{
	"whoami": true, "skill_list": true, "skill_get": true,
	"operation_get": true, "operation_list": true, "request_list": true,
	"request_approve": true, "request_reject": true, "site_request": true,
	"site_pair": true, "site_pair_cancel": true, "site_revoke": true, "site_access_update": true,
	"tenant_list": true, "tenant_suspend": true, "tenant_resume": true, "tenant_transfer": true, "audit_list": true, "error_get": true, "error_list": true,
	"status_get": true, "incident_create": true, "incident_update": true, "incident_delete": true,
	"install_create": true, "install_get": true, "install_list": true,
	"org_create": true, "org_list": true, "org_claim_create": true, "org_report_approve": true,
	"account_list": true, "account_create": true, "account_import": true, "account_approve": true, "account_reject": true, "account_revoke": true,
	"client_list": true, "client_create": true, "client_delete": true,
	"group_list": true, "group_create": true, "group_update": true, "group_delete": true,
}

// listsTool tells whether tools/list and GET /v1/tools show a contract tool.
func (c Config) listsTool(name string) bool { return !c.NoMachines || siteTools[name] }
