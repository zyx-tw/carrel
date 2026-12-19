package carrel

import (
	"slices"
	"time"
)

// requestKind is what one kind of member request adds to the shared flow:
// the fields its idempotency fingerprint hashes (the bytes must not change,
// keys stay valid for 30 days), its validation, and its pending cap.
type requestKind struct {
	name string
	// noun names the kind in the pending cap error; empty means no cap.
	noun string
	// quotaAfter adds the tenant's quota to the answer.
	quotaAfter  bool
	fingerprint func(a D) D
	// check refuses a bad request and returns the fields the kind stores.
	check func(e *Execution, a, t D) D
	// planned adds fields to the answer of a dry run.
	planned func(e *Execution, out, a, t D)
	// review says why a filed request needs an admin, or "" when carrel
	// approves it itself with approve (auto_approve.go). Nil means an admin
	// always decides.
	review  func(e *Execution, r, t D) string
	approve func(e *Execution, a, w, r, t D) D
}

// maxPendingRequests bounds the requests of one kind a tenant can have
// waiting.
const maxPendingRequests = 3

// FileRequest files a request of one kind: it reuses the request of an
// idempotency key, applies the kind's validation and pending cap, and writes
// the request unless the call is a dry run.
func (e *Execution) FileRequest(k requestKind, a, w, t D) D {
	dry, n := boolean(a["dry_run"]), integer(t["n"])
	key := str(a["idempotency_key"])
	fingerprint := digest(string(encoded(k.fingerprint(a))))
	answer := func(r D) D {
		out := D{"request": without(r, "fingerprint", "idempotency_key")}
		if k.quotaAfter {
			out["quota_after"] = e.Quota(t, "")
		}
		return out
	}
	if key != "" && !dry {
		for _, old := range e.S.Objects("requests", n) {
			if old["idempotency_key"] == key {
				if old["fingerprint"] != fingerprint {
					fail("conflict", "Idempotency key was already used for different arguments", D{"recovery": "revise_request"})
				}
				out := answer(old)
				out["reused"] = true
				return out
			}
		}
	}
	fields := k.check(e, a, t)
	if k.noun != "" {
		pending := filter(e.S.Objects("requests", n), func(r D) bool { return r["kind"] == k.name && r["status"] == "pending" })
		if len(pending) >= maxPendingRequests {
			failSaying("quota_exceeded", "", "A tenant has at most {max} pending {kind} requests; wait for a decision", D{"max": maxPendingRequests, "kind": k.noun}, D{"recovery": "revise_request"})
		}
	}
	r := merge(D{"id": randomID()[:16], "tenant_n": n, "kind": k.name, "status": "pending", "reason": a["reason"], "actor": w["sub"], "created_at": time.Now().Unix()}, fields)
	if !dry {
		if key != "" {
			r["idempotency_key"], r["fingerprint"] = key, fingerprint
		}
		e.Put("requests", r["id"], n, r)
		if k.review != nil {
			// The approval may change the tenant it is given (a quota
			// limit): a copy keeps a failed one out of t, and the answer
			// reads the tenant again.
			r = e.autoApprove(r, t, func() string { return k.review(e, r, t) }, func(r, a, w D) D { return k.approve(e, a, w, r, clone(t)) })
			if r["status"] == "approved" {
				t = e.S.TenantN(n)
			}
		}
		e.tellOperator(r, w)
	} else {
		r = without(r, "id", "tenant_n", "actor", "created_at")
		r["status"] = "planned"
	}
	out := answer(r)
	out["dry_run"] = dry
	if dry && k.review != nil {
		if why := k.review(e, r, t); why != "" {
			out["request"].(D)["review"] = why
		} else {
			out["approval"] = "automatic"
		}
	}
	if dry && k.planned != nil {
		k.planned(e, out, a, t)
	}
	return out
}

// decideRequest records the decision on a pending request. An approval runs
// grant inside the transaction that saves the request; a dry run only marks
// the request as planned.
func (e *Execution) decideRequest(tool string, dry bool, w, r D, grant func(tx *Execution)) {
	approve := tool == "request_approve"
	switch {
	case dry && approve:
		r["status"] = "planned_approval"
	case dry:
		r["status"] = "planned_rejection"
	default:
		e.Transaction(func(tx *Execution) {
			if approve {
				grant(tx)
				r["status"] = "approved"
			} else {
				r["status"] = "rejected"
			}
			r["decided_by"] = w["sub"]
			tx.Put("requests", r["id"], integer(r["tenant_n"]), r)
		})
	}
}

// requestKinds are the kinds request_create files (#2009): the kind, the
// arguments it takes besides kind and reason, the ones it needs, and the
// site feature it needs ("" for none). One tool for every request, so an
// agent learns one way to ask an admin.
var requestKinds = map[string]struct {
	kind     requestKind
	args     []string
	required []string
	feature  string
}{
	"quota":     {quotaRequestKind, []string{"dimension", "amount", "until", "site"}, []string{"dimension", "amount"}, ""},
	"domain":    {domainRequestKind, []string{"name", "domain_kind", "machine", "target_port"}, []string{"name"}, "domains"},
	"port":      {portRequestKind, []string{"public_port", "machine", "port", "proto"}, nil, "public_entry"},
	"public_ip": {publicIPRequestKind, nil, nil, "public_entry"},
	"site":      {siteRequestFlow, []string{"site"}, []string{"site"}, ""},
}

// requestEnvelope are the arguments every kind takes.
var requestEnvelope = []string{"kind", "reason", "tenant", "dry_run", "idempotency_key"}

// requestFeature is the site feature a request_create call needs, or "".
func requestFeature(a D) string {
	k := requestKinds[str(a["kind"])]
	if k.feature == "domains" && str(a["domain_kind"]) == "srv" {
		return "srv_names"
	}
	return k.feature
}

// createRequest is request_create: it checks the arguments against the kind,
// as the schema of one tool per kind did, and files the request.
func (e *Execution) createRequest(a, w, t D) D {
	name := str(a["kind"])
	k, ok := requestKinds[name]
	if !ok {
		failSaying("invalid", "kind", "Unknown request kind {kind}", D{"kind": name}, D{"recovery": "revise_request"})
	}
	for field := range a {
		if !slices.Contains(requestEnvelope, field) && !slices.Contains(k.args, field) {
			failSaying("invalid", field, "A {kind} request takes no {field}", D{"kind": name, "field": field}, D{"recovery": "revise_request"})
		}
	}
	for _, field := range k.required {
		if a[field] == nil {
			failSaying("invalid", field, "A {kind} request needs {field}", D{"kind": name, "field": field}, D{"recovery": "revise_request"})
		}
	}
	// The kinds read their own arguments: a domain's kind is domain_kind
	// here, as the stored request names it.
	args := without(a, "kind", "domain_kind")
	if a["domain_kind"] != nil {
		args["kind"] = a["domain_kind"]
	}
	return e.FileRequest(k.kind, args, w, t)
}
