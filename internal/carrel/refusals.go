package carrel

import (
	"fmt"
	"regexp"
)

// failSaying is fail for a refusal a person reads (#1946). say is the English
// sentence with {name} parts that params fill. The error keeps the filled
// sentence as its message, for agents, and the sentence and its parts apart,
// so the console says it in the page's language. field, when set, is the
// argument at fault, and the console shows the sentence next to it.
func failSaying(code, field, say string, params D, details ...D) {
	out := D{"message": fill(say, params)}
	if field != "" {
		out["field"] = field
	}
	if len(params) > 0 {
		out["template"], out["params"] = say, saidParts(params)
	}
	fail(code, str(out["message"]), append(details, out)...)
}

// saidParts are params as the message says them, for the console to fill
// the template with: a string, a bool or a number as it is, anything else
// (a duration, an address) as its text, never as its JSON.
func saidParts(params D) D {
	out := D{}
	for k, v := range params {
		switch v.(type) {
		case nil, string, bool, int, int64, float64:
			out[k] = v
		default:
			out[k] = fmt.Sprint(v)
		}
	}
	return out
}

var templatePart = regexp.MustCompile(`\{(\w+)\}`)

// fill puts params in the {name} parts of say.
func fill(say string, params D) string {
	return templatePart.ReplaceAllStringFunc(say, func(part string) string {
		if v, ok := params[part[1:len(part)-1]]; ok {
			return fmt.Sprint(v)
		}
		return part
	})
}

// refuseQuota refuses a change that takes a tenant over the limit v names:
// its dimension, what it would use and the limit.
func refuseQuota(v, details D) {
	failSaying("quota_exceeded", quotaField[str(v["dimension"])], "Tenant quota would be exceeded: {dimension} would be {used}, the limit is {limit}", pick(v, "dimension", "used", "limit"), merge(v, details))
}

// quotaField is the machine argument behind a quota dimension, so a quota
// refusal of machine_create or machine_update points at the field to lower.
var quotaField = map[string]string{"vcpu": "cpu", "memory_mb": "memory_mb", "disk_gb": "disk_gb"}

// A pattern that is not a name form is said by what it takes (#1946): form
// names it for the console, say is the English sentence, example shows one
// value it takes.
type patternForm struct{ form, say, example string }

var patternForms = map[string]patternForm{
	`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`:                                                          {"domain", "{field} takes a domain name in lowercase, such as {example}", "app.example.com"},
	`^(\*\.|_[a-z0-9]([a-z0-9-]{0,13}[a-z0-9])?\._(tcp|udp)\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`: {"domain", "{field} takes a domain name in lowercase, such as {example}", "app.example.com"},
	`^(\*|[a-z][a-z0-9-]{0,31})$`:                                   {"subdomain", "{field} takes * or a lowercase label, such as {example}", "web"},
	`^(all|(tcp|udp)/[0-9]{1,5})$`:                                  {"ports", "{field} takes all, or a protocol and a port, such as {example}", "tcp/443"},
	`^(ssh-|ecdsa-|sk-)`:                                            {"ssh_key", "{field} takes an SSH public key, the line that starts with {example}", "ssh-ed25519"},
	`^[0-9]{1,3}(\.[0-9]{1,3}){3}$`:                                 {"ipv4", "{field} takes an IPv4 address, such as {example}", "203.0.113.10"},
	`^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$`: {"window", "{field} takes a start and an end time, such as {example}", "02:00-04:00"},
	`^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$`:                        {"wireguard_key", "{field} takes a WireGuard public key: 44 characters ending in =", ""},
	`^SHA256:[A-Za-z0-9+/]{43}$`:                                    {"fingerprint", "{field} takes an SSH key fingerprint that starts with {example}", "SHA256:"},
	`^([0-9A-Fa-f]{2}:){31}[0-9A-Fa-f]{2}$`:                         {"fingerprint", "{field} takes a SHA-256 fingerprint: 32 pairs of hex digits joined by :", ""},
	`^v[0-9]+\.[0-9]+\.[0-9]+$`:                                     {"version", "{field} takes a version, such as {example}", "v1.2.3"},
	`^https://`:                                                     {"url", "{field} takes an address that starts with {example}", "https://"},
	`^https?://`:                                                    {"url", "{field} takes an address that starts with {example}", "https://"},
	`^https://[a-z0-9.-]+$`:                                         {"url", "{field} takes https:// and a host name, such as {example}", "https://example.com"},
	`^https://[A-Za-z0-9.:-]+(/[A-Za-z0-9._-]+)+/?$`:                {"url", "{field} takes an https:// address with a path, such as {example}", "https://git.example.com/team/app"},
	`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`:         {"repo", "{field} takes an owner and a repository, such as {example}", "team/app"},
	`^([A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}|(https|ssh)://[A-Za-z0-9._~@:/+-]+|[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/+-]+)$`: {"repo", "{field} takes an owner and a repository, such as {example}, or a Git address", "team/app"},
	`^/[ -~]{0,254}$`:                 {"path", "{field} takes a path that starts with /, such as {example}", "/healthz"},
	`^/[^\r\n]*$`:                     {"path", "{field} takes a path that starts with /, such as {example}", "/healthz"},
	`^[a-z0-9.-]+(:[0-9]{1,5})?$`:     {"registry", "{field} takes a host name with an optional port, such as {example}", "registry.example.com:5000"},
	`^(shutdown|start)-[0-9a-f]{12}$`: {"code", "{field} takes the code the preview gave", ""},
	`^wh_[a-z0-9]{1,32}$`:             {"id", "{field} takes a webhook id, such as {example}", "wh_3f9a"},
}

// hexForm says a pattern of hex digits of one length, such as a release or
// an error id: ^[0-9a-f]{32}$ is 32 hex digits.
var hexForm = regexp.MustCompile(`^\^([a-z]+_)?\[(?:0-9a-f|a-f0-9)\]\{(\d+)\}\$$`)

// spanForm is a pattern of one character class: ^[class]{1,n}$ or ^[class]+$.
var spanForm = regexp.MustCompile(`^\^\[([^\]]+)\](?:\{1,(\d+)\}|\+)\$$`)

// describePattern adds to out what pattern takes and returns the English
// sentence, or "" when the pattern has no words yet.
func describePattern(pattern, field string, out D) string {
	if c := nameForm(pattern); c != nil {
		for key, v := range c {
			out[key] = v
		}
		return fmt.Sprintf("%s takes only %s, starting with %s, at most %d characters", field, sayList(c["chars"].([]string)), sayList(c["first"].([]string)), c["max"])
	}
	if f, ok := patternForms[pattern]; ok {
		params := D{"field": field}
		if f.example != "" {
			params["example"] = f.example
		}
		out["form"], out["template"], out["params"] = f.form, f.say, params
		return fill(f.say, params)
	}
	if m := hexForm.FindStringSubmatch(pattern); m != nil {
		n := 0
		fmt.Sscan(m[2], &n)
		say, params := "{field} takes {n} hex digits (0-9, a-f)", D{"field": field, "n": n}
		if m[1] != "" {
			say, params["prefix"] = "{field} takes {prefix} and {n} hex digits (0-9, a-f)", m[1]
		}
		out["form"], out["template"], out["params"] = "hex", say, params
		return fill(say, params)
	}
	if m := spanForm.FindStringSubmatch(pattern); m != nil {
		out["form"], out["chars"] = "chars", charWords(m[1])
		if m[2] != "" {
			n := 0
			fmt.Sscan(m[2], &n)
			out["max"] = n
			return fmt.Sprintf("%s takes only %s, at most %d characters", field, sayList(out["chars"].([]string)), n)
		}
		return fmt.Sprintf("%s takes only %s", field, sayList(out["chars"].([]string)))
	}
	return ""
}
