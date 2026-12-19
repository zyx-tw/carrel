package carrel

import (
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

// The short forms of the reads that answer for many objects at once (#1751).

const (
	// finishedOperationsShown is how many finished operations operation_list
	// returns by default; detail=full returns closedOperationsListed.
	finishedOperationsShown = 10
	auditEntriesShown       = 30
	decidedRequestsShown    = 10
	shownText               = 200
)

// rounded cuts every fraction in v to 2 decimals.
func rounded(v any) any {
	switch x := v.(type) {
	case float64:
		return math.Round(x*100) / 100
	case D:
		r := D{}
		for k, e := range x {
			r[k] = rounded(e)
		}
		return r
	}
	return v
}

// head is the start of s, cut at n bytes.
func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// present drops the empty values of d: nil, "", and empty lists and objects.
func present(d D) D {
	r := D{}
	for k, v := range d {
		if v == nil || v == "" {
			continue
		}
		switch x := v.(type) {
		case D:
			if len(x) == 0 {
				continue
			}
		case []any, []D, []string:
			if len(arr(x)) == 0 {
				continue
			}
		}
		r[k] = v
	}
	return r
}

// errorSummary drops the whole quota table from a refusal: dimension, limit,
// used and violations say what is over, and quota_get has the rest.
func errorSummary(r D) D {
	if failure, ok := r["error"].(D); ok && failure["quota_after"] != nil && len(arr(failure["violations"])) > 0 {
		return merge(r, D{"error": without(failure, "quota_after")})
	}
	return r
}

// quotaChange replaces the quota before and after a change by quota_after of
// the dimensions it changes: delta and limit_delta name them.
func quotaChange(r D) D {
	after, ok := r["quota_after"].(D)
	if !ok {
		return r
	}
	delete(r, "quota_before")
	names := []string{}
	for k := range merge(obj(r["delta"]), obj(r["limit_delta"])) {
		names = append(names, k)
	}
	if len(names) == 0 {
		delete(r, "quota_after")
		return r
	}
	short := D{}
	for _, k := range []string{"used", "limit", "remaining"} {
		short[k] = rounded(pick(obj(after[k]), names...))
	}
	if len(arr(after["over_limit"])) > 0 {
		short["over_limit"] = after["over_limit"]
	}
	r["quota_after"] = short
	return r
}

// operationListSummary is a row per operation: enough to find one, and what an
// unfinished or failed one needs next. operation_get has its result.
func operationListSummary(r D) D {
	ops := dicts(r["operations"])
	if most := integer(r["unfinished"]) + finishedOperationsShown; len(ops) > most {
		ops = ops[:most]
		r["more"] = "detail=full lists more finished operations"
	}
	r["operations"] = each(ops, operationRow)
	return r
}

func operationRow(op D) D {
	r := pick(op, "id", "tool", "target", "state", "done")
	if at := num(op["created_at"]); at > 0 {
		r["created_at"] = int64(at)
	}
	if op["state"] == "succeeded" {
		return r
	}
	r = merge(r, present(pick(op, "phase", "poll_after_seconds", "next_action", "waiting_for", "ready_at", "progress")))
	if failure := obj(op["error"]); len(failure) > 0 {
		r["error"] = D{"code": failure["code"], "message": head(str(failure["message"]), shownText)}
	}
	return r
}

// pluginResultSummary is what a plugin operation did. The operation already
// names the tool, and the object's record repeats its name and state.
func pluginResultSummary(result D) D {
	object := obj(result["object"])
	if len(object) == 0 || result["plugin"] == nil {
		return result
	}
	r := without(result, "plugin", "operation", "node", "task")
	kind := str(object["kind"])
	if record, ok := r[kind].(D); ok {
		r[kind] = present(without(record, "id", "vmid", "operation_id"))
		delete(r, "object")
		if r["name"] == obj(r[kind])["name"] {
			delete(r, "name")
		}
	}
	return r
}

// tenantQuota is a tenant's quota where it says something: the dimensions in
// use, and the limits that are not the default ones.
func tenantQuota(q, defaults D) D {
	r, used, own := D{}, D{}, D{}
	for k, v := range obj(q["used"]) {
		if num(v) != 0 {
			used[k] = rounded(v)
		}
	}
	for k, v := range obj(q["limit"]) {
		if num(v) != num(defaults[k]) || defaults[k] == nil {
			own[k] = v
		}
	}
	r["used"] = used
	if len(own) > 0 {
		r["own_limit"] = own
	}
	if len(arr(q["over_limit"])) > 0 {
		r["over_limit"] = q["over_limit"]
	}
	return r
}

// tenantsSummary is whoami and tenant_list: default_limit once, and
// per tenant what it uses and the limits that differ.
func tenantsSummary(tool string, r D) D {
	defaults := obj(r["default_limit"])
	r["tenants"] = each(r["tenants"], func(t D) D {
		row := merge(present(without(t, "quota", "subject", "images_gb", "following_default")), tenantQuota(obj(t["quota"]), defaults))
		if subject := str(t["subject"]); subject != "" {
			row["kind"] = "project"
			if strings.HasPrefix(subject, "user:") {
				row["kind"] = "personal"
			}
		}
		return row
	})
	if tool == "tenant_list" {
		r = without(r, "skills", "titles", "plugin_dimensions", "defaults")
	}
	if tool == "whoami" {
		r = present(without(r, "capabilities"))
		r["service"] = pick(obj(r["service"]), "name", "version")
	}
	return r
}

// quotaSummary is quota_get: the totals, and a site only where its numbers
// are not the totals. Units are in the names (_gb is GiB, _mb is MiB,
// _hours is hours).
func quotaSummary(r D) D {
	quota := obj(r["quota"])
	short := D{}
	for _, k := range []string{"used", "limit", "remaining"} {
		short[k] = rounded(quota[k])
	}
	if len(arr(quota["over_limit"])) > 0 {
		short["over_limit"] = quota["over_limit"]
	}
	out := merge(without(r, "titles", "plugin_dimensions", "defaults", "following_default"), D{"quota": short})
	for k := range out {
		if strings.HasSuffix(k, "_storage") {
			delete(out, k)
		}
	}
	if images, ok := r["images_gb"].(D); ok {
		out["images_gb"] = present(rounded(images).(D))
	}
	periods := D{}
	for k, v := range obj(r["periods"]) {
		periods[k] = pick(obj(v), "period", "resets_at")
	}
	if len(periods) > 0 {
		out["periods"] = periods
	}
	if sites, ok := r["sites"].(D); ok {
		own, same := D{}, []string{}
		for name, v := range sites {
			differs := D{}
			for _, k := range []string{"used", "limit", "remaining"} {
				d := D{}
				for dim, n := range obj(obj(v)[k]) {
					if num(n) != num(obj(quota[k])[dim]) {
						d[dim] = rounded(n)
					}
				}
				if len(d) > 0 {
					differs[k] = d
				}
			}
			if len(differs) > 0 {
				own[name] = differs
			} else {
				same = append(same, name)
			}
		}
		delete(out, "sites")
		if len(own) > 0 {
			out["sites"] = own
		}
		if len(same) > 0 {
			sort.Strings(same)
			out["sites_same_as_quota"] = same
		}
	}
	return out
}

// capacitySummary is the hardware and what admission has left. The policy is
// static, so only a storage mark that is not ok and a block are shown.
func capacitySummary(c D) D {
	r := D{"allocatable": rounded(c["allocatable"]), "units": c["units"]}
	for _, k := range []string{"scope", "node_count", "unavailable_nodes", "checked_at"} {
		if c[k] != nil {
			r[k] = c[k]
		}
	}
	if physical := obj(c["physical"]); len(physical) > 0 {
		short := rounded(physical).(D)
		short["disk"] = pick(obj(short["disk"]), "storage", "total", "used", "free", "thin_metadata_used")
		r["physical"] = short
	}
	policy := obj(c["policy"])
	if mark := policy["storage_watermark"]; mark != nil && mark != "ok" {
		r["storage_watermark"] = mark
	}
	if boolean(policy["storage_admission_blocked"]) {
		r["storage_admission_blocked"] = true
	}
	// Each site the tenant may use, in the same short form (#1924).
	if sites := dicts(c["sites"]); len(sites) > 0 {
		each := []D{}
		for _, s := range sites {
			each = append(each, merge(D{"site": s["site"]}, capacitySummary(s)))
		}
		r["sites"] = each
	}
	return r
}

// auditSummary is the latest entries, with the arguments of a call that had
// any.
func auditSummary(r D) D {
	entries := dicts(r["entries"])
	if len(entries) > auditEntriesShown {
		entries = entries[:auditEntriesShown]
		r["more"] = "detail=full lists the latest 100"
	}
	r["entries"] = each(entries, func(e D) D {
		row := present(pick(e, "at", "tool", "outcome", "tenant_slug"))
		if name := str(e["actor_username"]); name != "" {
			row["actor"] = name
		} else if e["actor"] != nil {
			row["actor"] = e["actor"]
		}
		if args := str(e["args"]); args != "" && args != "{}" {
			row["args"] = head(args, shownText)
		}
		return row
	})
	return r
}

// requestsSummary keeps every request that waits for a decision as it is, and
// a row for the latest decided ones.
func requestsSummary(r D) D {
	times := []float64{}
	for _, q := range dicts(r["requests"]) {
		if q["status"] != "pending" {
			times = append(times, num(q["created_at"]))
		}
	}
	since := 0.0
	if len(times) > decidedRequestsShown {
		sort.Sort(sort.Reverse(sort.Float64Slice(times)))
		since = times[decidedRequestsShown-1]
		r["more"] = "detail=full lists every decided request"
	}
	out := []D{}
	for _, q := range dicts(r["requests"]) {
		if q["status"] == "pending" {
			out = append(out, q)
		} else if num(q["created_at"]) >= since {
			out = append(out, present(without(q, "actor", "decided_by", "grant", "reason", "review", "domain_kind", "existing_record", "key_sha256")))
		}
	}
	r["requests"] = out
	return r
}

// metricsSummary is each series of the last hour as its last, average and
// highest value; a value that did not change is given once.
func metricsSummary(samples []D) D {
	series := map[string][]float64{}
	first, last := 0.0, 0.0
	for _, s := range samples {
		at := num(s["time"])
		if first == 0 || at < first {
			first = at
		}
		last = max(last, at)
		for k, v := range s {
			if k != "time" && v != nil {
				series[k] = append(series[k], num(v))
			}
		}
	}
	r := D{"samples": len(samples), "from": int64(first), "to": int64(last)}
	for k, values := range series {
		sum, top, low := 0.0, values[0], values[0]
		for _, v := range values {
			sum, top, low = sum+v, max(top, v), min(low, v)
		}
		if top == low {
			r[k] = significant(top)
			continue
		}
		r[k] = D{"last": significant(values[len(values)-1]), "avg": significant(sum / float64(len(values))), "max": significant(top)}
	}
	return r
}

// significant keeps whole numbers from 1000 up, and 3 digits below.
func significant(v float64) float64 {
	if v == 0 || math.Abs(v) >= 1000 {
		return math.Round(v)
	}
	scale := math.Pow(10, 2-math.Floor(math.Log10(math.Abs(v))))
	return math.Round(v*scale) / scale
}

// releasesShown is how many releases or versions a get shows.
const releasesShown = 3

// latest is the newest entries of a list and the two a rollback is about.
func latest(v D, list, id string) []D {
	out := []D{}
	for i, e := range dicts(v[list]) {
		if i < releasesShown || e[id] != nil && (e[id] == v["current"] || e[id] == v["previous"]) {
			out = append(out, e)
		}
	}
	return out
}

// appListRow is one app in app_list; app_get has its releases and settings.
func appListRow(a D) D {
	r := present(pick(a, "name", "machine", "repo", "branch", "port", "agent", "current", "previous", "pending"))
	if releases := dicts(a["releases"]); len(releases) > 0 {
		r["latest"] = pick(releases[0], "id", "state")
	}
	return r
}

// appSummary is one app with its last releases; a failed one keeps its error
// and log.
func appSummary(a D) D {
	r := present(without(a, "releases", "created_at"))
	if a["releases"] == nil {
		return r
	}
	r["releases"] = each(latest(a, "releases", "id"), func(v D) D {
		row := present(pick(v, "id", "sha", "state", "created_at", "error", "log"))
		row["sha"] = shortSHA(v["sha"])
		if v["state"] == "failed" {
			row = merge(row, present(pick(v, "run_url")))
		}
		return present(row)
	})
	return r
}

// serviceListRow is one service in app_list; app_get has its
// settings and versions.
func serviceListRow(s D) D {
	r := present(pick(s, "name", "state", "current", "pending", "repo", "preview_of", "urls"))
	if s["host"] != "connected" {
		r["host"] = s["host"]
	}
	return r
}

// serviceSummary is one service with the settings of its current version, and
// of each kept version what tells it apart.
func serviceSummary(s D) D {
	r := present(without(s, "versions", "created_at"))
	if s["versions"] == nil {
		return r
	}
	r["versions"] = each(latest(s, "versions", "version"), func(v D) D {
		row := present(pick(v, "version", "state", "error", "created_at", "size_mb"))
		for _, k := range append([]string{"env_keys"}, serviceSpecKeys...) {
			// The image differs with every build: its digest is in detail=full.
			if k != "image" && v[k] != nil && s[k] != nil && !equal(v[k], s[k]) {
				row[k] = v[k]
			}
		}
		row["sha"] = shortSHA(v["sha"])
		if v["state"] == "failed" {
			row = merge(row, present(pick(v, "run_url")))
		}
		return present(row)
	})
	return r
}

// shortSHA is a commit as git shortens it.
func shortSHA(v any) string {
	if s := str(v); len(s) > 12 {
		return s[:12]
	}
	return str(v)
}
