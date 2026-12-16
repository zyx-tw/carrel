package carrel

import (
	"fmt"
	"strings"
)

// errorCode documents one code a tool answers with. The HTTP status comes
// from toolStatus; a test fails when the code fails with one not listed here.
type errorCode struct{ code, cause, fix string }

var errorCodes = []errorCode{
	{"invalid", "An argument is missing, misspelled or out of range. `details` names it.", "Correct the request and send it again."},
	{"not_found", "Nothing has that name or ID in your tenant, or no tool that you may run has that name.", "List what is there, such as with `machine_list`. Give `tenant` for something in a group."},
	{"forbidden", "You may not do this: it is for admins, the tenant is suspended, or you are not in that group.", "Ask an admin."},
	{"conflict", "Something is in the way: the name is taken, another operation runs on the machine, or something still uses it.", "Read the message, resolve what it names, and send the request again."},
	{"confirmation_required", "The request has an effect that you have to confirm.", "Read what the message says, then send the request again with the field it names."},
	{"quota_exceeded", "Your tenant would go past its limit in `dimension`.", "Free something, or ask for more with `quota_request`."},
	{"capacity_exhausted", "The site has no room for this now, whatever your quota.", "Ask for less, or ask an admin. `capacity_get` shows what is left."},
	{"unsupported", "This site, or this kind of machine, does not have the feature.", "`catalog_get` shows what the site has, and why a feature is off."},
	{"guest_not_ready", "The machine was made, and its first start did not finish or its check failed.", "Log in and repair it, then use `operation_retry`."},
	{"cancelled", "The operation was cancelled before it changed anything.", "Use `operation_retry` to run it after all."},
	{"expired", "The link or the request is too old.", "Ask for a new one."},
	{"revoked", "Access was taken away.", "Ask an admin."},
	{"pending", "The account or the request waits for an admin.", "Ask an admin to approve it."},
	{"refused", "A sign-in was not accepted.", "Try again, or use the other way to sign in."},
	{"rate_limited", "Too many requests from your address.", "Wait as long as `Retry-After` says."},
	{"site_mismatch", "The machine is on another site than the one in the request.", "Leave `site` out, or give the site that `machine_get` shows."},
	{"plugin_failed", "A plugin, such as the one for backups, could not do its work.", "Read the message. An admin finds the reason with `error_get`."},
	{"unavailable", "A part of the site does not answer now.", "Try again in a minute."},
	{"backend_unavailable", "A node or a service that Carrel needs did not answer.", "Try again with `operation_retry`. If it fails again, give an admin the `error_id`."},
	{"internal", "Carrel has a fault.", "Give an admin the `error_id`."},
}

func errorReference() string {
	var b strings.Builder
	b.WriteString("| Code | HTTP | Cause | What to do |\n| --- | --- | --- | --- |\n")
	for _, e := range errorCodes {
		status := ""
		if s := toolStatus[e.code]; s != 0 {
			status = fmt.Sprint(s)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", docCode(e.code), status, e.cause, e.fix)
	}
	return b.String()
}
