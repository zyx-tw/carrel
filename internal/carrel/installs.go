package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// An install is one machine an admin installs with the carrel install image
// in agent mode (#1529, #1534). install_create returns the agent config for
// make-install-image.sh --agent-config, with a report token; the image
// POSTs each step to /v1/installs/report with that token as a bearer.
//
// Only the token's SHA-256 is stored. The control plane never holds the
// Cloudflare token, a private key or the root password: the config it
// returns leaves them for the admin to fill in.
const (
	installKind      = "installs"
	installTokenKind = "install_tokens"
	// installTokenPrefix marks a report token, so a leaked one is easy to
	// recognise in a log or a paste.
	installTokenPrefix = "cit_"
	// installHistory is how many reports an install keeps, newest last.
	installHistory = 200
	// installFinishedListed is how many finished installs install_list
	// returns after the unfinished ones.
	installFinishedListed = 50
	// installReportsPerMinute bounds one token: the image reports a step
	// change at once and progress at most every 2 seconds.
	installReportsPerMinute = 120
	// Several boxes behind one address each report: 5 installs' worth.
	installReportsPerAddress = 5 * installReportsPerMinute
	// installTokenTTL is how long a report token works: an install that
	// failed or stopped reporting does not keep a live token (#1554).
	installTokenTTL = 7 * 24 * 3600
	// installLimiterKeys bounds the keys one minute counts, so made-up
	// tokens or addresses cannot grow the map without end (#1554).
	installLimiterKeys = 10000
)

// installStates are the states a report may carry; created is the state
// before the first one.
var installStates = map[string]bool{"starting": true, "installing": true, "restarting": true, "failed": true, "done": true}

func newInstallToken() string { return installTokenPrefix + random(32) }

func (e *Execution) installCreate(a, w D) D {
	origin := strings.TrimRight(e.P.Config.Origin, "/")
	config := D{
		"disk_serial":  a["disk_serial"],
		"report_url":   origin + "/v1/installs/report",
		"report_token": "",
	}
	for _, key := range []string{"origin", "issuer", "admin_group", "member_group", "root_ssh_keys"} {
		if a[key] != nil {
			config[key] = a[key]
		}
	}
	requireWholeKeys(arr(a["root_ssh_keys"]))
	fill := []string{}
	if a["root_ssh_keys"] == nil {
		fill = append(fill, "root_password_hash (openssl passwd -6) or root_ssh_keys")
	}
	if a["origin"] != nil {
		fill = append(fill, "cloudflare_token, or certificate_pem with key_pem")
	}
	if boolean(a["dry_run"]) {
		return D{"dry_run": true, "agent_config": config, "fill_in": fill, "host_contract": hostContract}
	}
	token := newInstallToken()
	config["report_token"] = token
	install := D{
		"id": "ins_" + randomID()[:16], "name": a["name"], "disk_serial": a["disk_serial"], "by": str(w["sub"]),
		"created_at": now(), "updated_at": now(), "state": "created", "token_sha256": digest(token), "reports": 0, "history": []any{},
	}
	e.Transaction(func(tx *Execution) {
		for _, old := range tx.S.SiteRows(installKind) {
			if old["name"] == a["name"] && !installFinished(old) {
				fail("conflict", "An unfinished install has this name", D{"install_id": old["id"], "recovery": "revise_request"})
			}
		}
		tx.S.SitePut(installKind, str(install["id"]), install)
		tx.S.SitePut(installTokenKind, str(install["token_sha256"]), D{"install_id": install["id"]})
	})
	return D{"dry_run": false, "install": installView(install, false), "agent_config": config, "fill_in": fill, "host_contract": hostContract,
		"next_action": "Fill in what fill_in names, then run make-install-image.sh --agent-config with this config. The report token is shown only now; follow the install with install_get: preflight shows each item of host_contract the machine checked, with a fix for each that failed, before anything is erased."}
}

func installFinished(i D) bool { return i["state"] == "done" }

// installView is an install as the tools return it: never the token's digest.
func installView(i D, history bool) D {
	out := D{}
	for k, v := range i {
		if k != "token_sha256" && (history || k != "history") {
			out[k] = v
		}
	}
	out["created_at"], out["updated_at"] = eventTime(i["created_at"]), eventTime(i["updated_at"])
	return out
}

func (e *Execution) installGet(a D) D {
	i := e.S.SiteGet(installKind, str(a["install_id"]))
	if i == nil {
		fail("not_found", "Install not found", D{"recovery": "revise_request", "use": "install_list"})
	}
	return D{"install": installView(i, true)}
}

// installList returns every unfinished install, however old, then the latest
// finished ones, newest first.
func (e *Execution) installList(a D) D {
	open, done := []D{}, []D{}
	for _, i := range e.S.SiteRows(installKind) {
		if installFinished(i) {
			done = append(done, i)
		} else {
			open = append(open, i)
		}
	}
	newest := func(s []D) {
		sort.SliceStable(s, func(x, y int) bool { return num(s[x]["updated_at"]) > num(s[y]["updated_at"]) })
	}
	newest(open)
	newest(done)
	out := []D{}
	for _, i := range open {
		out = append(out, installView(i, false))
	}
	if a["state"] != "unfinished" {
		for k, i := range done {
			if k == installFinishedListed {
				break
			}
			out = append(out, installView(i, false))
		}
	}
	return D{"installs": out, "unfinished": len(open)}
}

// installReport is one step the image reports, checked.
type installReport struct {
	Step         int            `json:"step"`
	Steps        int            `json:"steps"`
	StepName     string         `json:"step_name"`
	State        string         `json:"state"`
	StepProgress float64        `json:"step_progress"`
	Detail       string         `json:"detail"`
	Time         float64        `json:"time"`
	Checks       []installCheck `json:"checks"`
}

// installCheck is one item of the host contract the image checked (#1613):
// what it saw and, when it failed, what to change.
type installCheck struct {
	Check string `json:"check"`
	OK    bool   `json:"ok"`
	Saw   string `json:"saw"`
	Fix   string `json:"fix"`
}

// installChecksMax bounds the checks one report carries.
const installChecksMax = 12

var installCheckName = regexp.MustCompile(`^[a-z][a-z_]{0,39}$`)

func (r installReport) valid() bool {
	if len(r.Checks) > installChecksMax {
		return false
	}
	for _, c := range r.Checks {
		if !installCheckName.MatchString(c.Check) || len(c.Saw) > 300 || len(c.Fix) > 300 {
			return false
		}
	}
	return r.Steps >= 1 && r.Steps <= 20 && r.Step >= 1 && r.Step <= r.Steps && installStates[r.State] &&
		r.StepProgress >= 0 && r.StepProgress <= 1 && len(r.StepName) <= 80 && len(r.Detail) <= 2000
}

// hostContract is what a machine needs before carrel installs on it
// (#1613): install_create returns it, and the image checks each item before
// it erases anything (carrel-installer.py HOST_CONTRACT), then runs one real
// job once the site is up.
var hostContract = []D{
	{"check": "virtualization", "requires": "Intel VT-x or AMD-V is on, so /dev/kvm is there"},
	{"check": "disk", "requires": "the disk named by disk_serial is one plain disk of at least 64 GB"},
	{"check": "https", "requires": "outbound HTTPS reaches GitHub releases and the URLs in the config"},
	{"check": "time", "requires": "the clock is within 2 minutes of the time HTTPS answers give"},
	{"check": "proxmox", "requires": "Proxmox VE 9, or the version the image installs"},
	{"check": "first_job", "requires": "once the site is up, its control plane gets the node's inventory (node_list)"},
}

// installLimiter counts reports per token digest in the current minute.
type installLimiter struct {
	mu     sync.Mutex
	minute int64
	counts map[string]int
	// now is the clock the minute is read by; nil is time.Now. Tests pin it.
	now func() time.Time
}

func (l *installLimiter) allow(key string) bool { return l.allowUpTo(key, installReportsPerMinute) }

func (l *installLimiter) allowUpTo(key string, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now
	if l.now != nil {
		now = l.now
	}
	if m := now().Unix() / 60; m != l.minute || l.counts == nil {
		l.minute, l.counts = m, map[string]int{}
	}
	if _, seen := l.counts[key]; !seen && len(l.counts) >= installLimiterKeys {
		return false
	}
	l.counts[key]++
	return l.counts[key] <= limit
}

var errInstallRefused = errors.New("install report refused")

// recordInstallReport keeps a report on the install its token names. A token
// stops working once its install reports done. Every refusal is the same
// error, so a caller learns nothing about which tokens exist.
func (p *Platform) recordInstallReport(ctx context.Context, token string, r installReport) error {
	if !strings.HasPrefix(token, installTokenPrefix) {
		return errInstallRefused
	}
	sum := digest(token)
	p.writer.Lock()
	defer p.writer.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	refused := false
	p.execution(ctx).Transaction(func(tx *Execution) {
		ref := tx.S.SiteGet(installTokenKind, sum)
		var i D
		if ref != nil {
			i = tx.S.SiteGet(installKind, str(ref["install_id"]))
		}
		if i == nil || !secureEqual(str(i["token_sha256"]), sum) || installFinished(i) {
			refused = true
			return
		}
		if now()-num(i["created_at"]) > installTokenTTL {
			tx.S.SiteRemove(installTokenKind, sum)
			refused = true
			return
		}
		entry := D{"time": eventTime(now()), "step": r.Step, "state": r.State, "step_progress": r.StepProgress, "detail": r.Detail}
		history := append(arr(i["history"]), entry)
		if len(history) > installHistory {
			history = history[len(history)-installHistory:]
		}
		i["history"] = history
		i["state"], i["step"], i["steps"], i["step_name"] = r.State, r.Step, r.Steps, r.StepName
		i["step_progress"], i["detail"], i["updated_at"] = r.StepProgress, r.Detail, now()
		i["reports"] = integer(i["reports"]) + 1
		if r.Checks != nil {
			// A report's checks replace the earlier ones of the same name
			// and keep the rest, so the first job's report adds first_job
			// to the host contract instead of erasing it (review of
			// 2026-12-09). The list stays bounded by the check names.
			checks := []any{}
			at := map[string]int{}
			for _, c := range dicts(obj(i["preflight"])["checks"]) {
				at[str(c["check"])] = len(checks)
				checks = append(checks, c)
			}
			for _, c := range r.Checks {
				row := D{"check": c.Check, "ok": c.OK, "saw": c.Saw, "fix": c.Fix}
				if k, seen := at[c.Check]; seen {
					checks[k] = row
					continue
				}
				if len(checks) >= maxPreflightChecks {
					continue
				}
				at[c.Check] = len(checks)
				checks = append(checks, row)
			}
			failed := 0
			for _, c := range dicts(checks) {
				if c["ok"] != true {
					failed++
				}
			}
			i["preflight"] = D{"at": eventTime(now()), "step": r.Step, "ok": failed == 0, "failed": failed, "checks": checks}
		}
		tx.S.SitePut(installKind, str(i["id"]), i)
		if installFinished(i) {
			tx.S.SiteRemove(installTokenKind, sum)
		}
	})
	if refused {
		return errInstallRefused
	}
	return nil
}

// maxPreflightChecks bounds the checks an install keeps across its reports:
// the host contract's items and the agent config's, with room to spare.
const maxPreflightChecks = 24

func (a *App) installRoutes(mux *http.ServeMux) {
	p := a.Platform
	mux.HandleFunc("POST /v1/installs/report", func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		// Only a token of the right shape is counted: made-up ones cost nothing.
		if !ok || !strings.HasPrefix(token, installTokenPrefix) || len(token) > 200 {
			jsonResponse(w, 401, D{"ok": false, "error": D{"code": "refused"}})
			return
		}
		// Per address first: made-up tokens from one address never fill the
		// keys the real installs' tokens need.
		if !a.installLimit.allowUpTo("ip:"+clientIP(r, p.Config.TrustedProxy), installReportsPerAddress) || !a.installLimit.allow(digest(token)) {
			jsonResponse(w, 429, D{"ok": false, "error": D{"code": "rate_limited"}})
			return
		}
		var report installReport
		dec := json.NewDecoder(io.LimitReader(r.Body, 16384))
		if err := dec.Decode(&report); err != nil || !report.valid() {
			jsonResponse(w, 400, D{"ok": false, "error": D{"code": "invalid", "message": "The body is one step of the install image's report"}})
			return
		}
		var err error
		if failed := attempt(func() { err = p.recordInstallReport(r.Context(), token, report) }); failed != nil {
			jsonResponse(w, 503, D{"ok": false, "error": D{"code": "backend_unavailable"}})
			return
		}
		if err != nil {
			jsonResponse(w, 401, D{"ok": false, "error": D{"code": "refused"}})
			return
		}
		w.WriteHeader(204)
	})
}
