package carrel

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func installReportBody(step int, state string) string {
	return string(encoded(D{"step": step, "steps": 8, "step_name": "Erasing the disk", "state": state, "step_progress": 0.5, "detail": "", "time": 1}))
}

func postReport(app *App, token, body string) int {
	headers := map[string]string{"Content-Type": "application/json", "Host": "carrel.test"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	return requestApp(app, "POST", "/v1/installs/report", body, headers).Code
}

// install_create on the main site returns an agent config with a report
// token the image reports with; install_get follows it, and the token stops
// working once the install is done (#1534).
func TestInstallReportsFollowOneInstall(t *testing.T) {
	app, _ := noMachinesApp(t)
	admin := person("carol", true)
	e := func() *Execution { return app.Platform.execution(context.Background()) }

	preview := e().Admin("install_create", D{"name": "server5", "disk_serial": "ZK30MJVP", "dry_run": true}, admin)
	if obj(preview["agent_config"])["report_token"] != "" || len(dicts(e().Admin("install_list", D{}, admin)["installs"])) != 0 {
		t.Fatalf("a preview made an install: %s", encoded(preview))
	}
	out := e().Admin("install_create", D{"name": "server5", "disk_serial": "ZK30MJVP", "origin": "https://carrel.example.org"}, admin)
	config := obj(out["agent_config"])
	token := str(config["report_token"])
	if !strings.HasPrefix(token, installTokenPrefix) || config["report_url"] != "https://carrel.test/v1/installs/report" || config["disk_serial"] != "ZK30MJVP" {
		t.Fatalf("agent config %s", encoded(config))
	}
	if len(arr(out["fill_in"])) != 2 {
		t.Fatalf("fill_in %v", out["fill_in"])
	}
	id := str(obj(out["install"])["id"])
	if strings.Contains(string(encoded(e().Admin("install_list", D{}, admin))), digest(token)) {
		t.Fatal("install_list shows the token's digest")
	}
	if err := attempt(func() { e().Admin("install_create", D{"name": "server5", "disk_serial": "OTHER"}, admin) }); err == nil {
		t.Fatal("a second unfinished install with the same name was made")
	}

	for _, c := range []struct {
		token, body string
		code        int
	}{
		{"", installReportBody(1, "starting"), 401},
		{"cit_wrong", installReportBody(1, "starting"), 401},
		{token, installReportBody(9, "starting"), 400},
		{token, installReportBody(1, "exploded"), 400},
		{token, "{", 400},
		{token, installReportBody(1, "starting"), 204},
		{token, installReportBody(3, "installing"), 204},
	} {
		if got := postReport(app, c.token, c.body); got != c.code {
			t.Fatalf("report %q with %q: %d, want %d", c.body, c.token, got, c.code)
		}
	}
	got := obj(e().Admin("install_get", D{"install_id": id}, admin)["install"])
	if got["state"] != "installing" || integer(got["step"]) != 3 || integer(got["reports"]) != 2 || len(arr(got["history"])) != 2 || got["token_sha256"] != nil {
		t.Fatalf("install %s", encoded(got))
	}
	listed := e().Admin("install_list", D{"state": "unfinished"}, admin)
	if integer(listed["unfinished"]) != 1 {
		t.Fatalf("list %s", encoded(listed))
	}

	if code := postReport(app, token, installReportBody(8, "done")); code != 204 {
		t.Fatalf("done: %d", code)
	}
	if code := postReport(app, token, installReportBody(8, "done")); code != 401 {
		t.Fatalf("a token reported after done: %d", code)
	}
	if listed := e().Admin("install_list", D{"state": "unfinished"}, admin); len(dicts(listed["installs"])) != 0 {
		t.Fatalf("a done install is unfinished: %s", encoded(listed))
	}
	if all := e().Admin("install_list", D{}, admin); len(dicts(all["installs"])) != 1 {
		t.Fatalf("a done install is not listed: %s", encoded(all))
	}
	// The name is free again once the install is done.
	e().Admin("install_create", D{"name": "server5", "disk_serial": "ZK30MJVP", "dry_run": false}, admin)
	if err := attempt(func() { e().Admin("install_get", D{"install_id": "ins_missing"}, admin) }); err == nil {
		t.Fatal("install_get found a missing install")
	}
}

// One token gets installReportsPerMinute reports a minute, then 429.
func TestInstallReportsAreLimited(t *testing.T) {
	app, _ := noMachinesApp(t)
	// Pin the minute, so the reports never cross into the next one (#2028).
	minute := time.Unix(1_800_000_000, 0)
	app.installLimit.now = func() time.Time { return minute }
	out := app.Platform.execution(context.Background()).Admin("install_create", D{"name": "x", "disk_serial": "S"}, person("carol", true))
	token := str(obj(out["agent_config"])["report_token"])
	for i := 0; i < installReportsPerMinute; i++ {
		if code := postReport(app, token, installReportBody(2, "installing")); code != 204 {
			t.Fatalf("report %d: %d", i, code)
		}
	}
	if code := postReport(app, token, installReportBody(2, "installing")); code != 429 {
		t.Fatalf("report past the limit: %d", code)
	}
	if code := postReport(app, "cit_other", installReportBody(2, "installing")); code != 401 {
		t.Fatalf("another token was limited too: %d", code)
	}
	// A made-up token of the wrong shape is refused before it is counted.
	before := len(app.installLimit.counts)
	if code := postReport(app, "garbage", installReportBody(2, "installing")); code != 401 || len(app.installLimit.counts) != before {
		t.Fatalf("a token of the wrong shape: %d, %d keys", code, len(app.installLimit.counts))
	}
	// Made-up tokens from one address stop at its own limit, before they
	// fill the keys a real install's token needs (review of 2026-12-07).
	limited := 0
	for i := 0; i < installReportsPerAddress; i++ {
		if postReport(app, fmt.Sprintf("cit_madeup%04d", i), installReportBody(2, "installing")) == 429 {
			limited++
		}
	}
	if limited == 0 || len(app.installLimit.counts) > installReportsPerAddress+2 {
		t.Fatalf("one address: %d limited, %d keys", limited, len(app.installLimit.counts))
	}
	// One minute counts a bounded number of keys.
	l := installLimiter{now: app.installLimit.now}
	for i := 0; i < installLimiterKeys; i++ {
		l.allow(str(i))
	}
	if l.allow("one more") || !l.allow("0") {
		t.Fatal("the limiter grew past its keys, or forgot a known one")
	}
	// The next minute counts afresh.
	minute = minute.Add(time.Minute)
	if !l.allow("one more") {
		t.Fatal("the next minute kept the last one's keys")
	}
}

// A report token stops working 7 days after install_create, failed or not.
func TestAnInstallTokenExpires(t *testing.T) {
	app, _ := noMachinesApp(t)
	e := app.Platform.execution(context.Background())
	out := e.Admin("install_create", D{"name": "x", "disk_serial": "S"}, person("carol", true))
	token := str(obj(out["agent_config"])["report_token"])
	if code := postReport(app, token, installReportBody(2, "failed")); code != 204 {
		t.Fatalf("first report: %d", code)
	}
	id := str(obj(out["install"])["id"])
	i := e.S.SiteGet(installKind, id)
	i["created_at"] = now() - installTokenTTL - 1
	e.S.SitePut(installKind, id, i)
	if code := postReport(app, token, installReportBody(2, "failed")); code != 401 {
		t.Fatalf("an expired token: %d", code)
	}
	if e.S.SiteGet(installTokenKind, digest(token)) != nil {
		t.Fatal("the expired token's row stays")
	}
}

// The install tools are admin tools on the main site's /mcp.
func TestInstallToolsOnTheMainSite(t *testing.T) {
	app, _ := noMachinesApp(t)
	callTool(t, app, "install_list")
	var c struct {
		AdminTools []string `json:"admin_tools"`
	}
	must(json.Unmarshal([]byte(contractJSON), &c))
	seen := 0
	for _, name := range c.AdminTools {
		if strings.HasPrefix(name, "install_") {
			seen++
		}
	}
	if seen != 3 {
		t.Fatalf("admin_tools has %d install tools", seen)
	}
}

// The image reports the host contract it checked (#1613): install_get keeps
// the latest checks as preflight, a report without them leaves it, and
// checks out of bounds are refused.
func TestAnInstallReportsItsHostContract(t *testing.T) {
	app, _ := noMachinesApp(t)
	admin := person("carol", true)
	e := func() *Execution { return app.Platform.execution(context.Background()) }
	preview := e().Admin("install_create", D{"name": "lab", "disk_serial": "S1", "dry_run": true}, admin)
	if len(dicts(preview["host_contract"])) != 6 {
		t.Fatalf("host_contract: %s", encoded(preview["host_contract"]))
	}
	out := e().Admin("install_create", D{"name": "lab", "disk_serial": "S1"}, admin)
	token := str(obj(out["agent_config"])["report_token"])
	id := str(obj(out["install"])["id"])
	withChecks := func(state string, checks []D) string {
		return string(encoded(D{"step": 1, "steps": 8, "step_name": "Check this machine", "state": state, "step_progress": 0, "detail": "x", "time": 1, "checks": checks}))
	}
	long := strings.Repeat("x", 301)
	for _, bad := range [][]D{
		{{"check": "Virtualization", "ok": true}},
		{{"check": "disk", "ok": false, "saw": long}},
		{{"check": "disk", "ok": false, "fix": long}},
		make([]D, 13),
	} {
		for i := range bad {
			if bad[i] == nil {
				bad[i] = D{"check": "disk", "ok": true}
			}
		}
		if code := postReport(app, token, withChecks("failed", bad)); code != 400 {
			t.Fatalf("checks %s: %d", encoded(bad), code)
		}
	}
	checks := []D{
		{"check": "virtualization", "ok": false, "saw": "the CPU shows no VT-x or AMD-V", "fix": "Turn on Intel VT-x or AMD-V (SVM) in the firmware setup"},
		{"check": "disk", "ok": true, "saw": "sda, 2 TB disk, serial S1", "fix": ""},
	}
	if code := postReport(app, token, withChecks("failed", checks)); code != 204 {
		t.Fatalf("a report with checks: %d", code)
	}
	// A report from an image before the checks leaves the last ones.
	if code := postReport(app, token, installReportBody(1, "failed")); code != 204 {
		t.Fatalf("a report without checks: %d", code)
	}
	got := obj(obj(e().Admin("install_get", D{"install_id": id}, admin)["install"])["preflight"])
	if got["ok"] != false || integer(got["failed"]) != 1 || len(arr(got["checks"])) != 2 ||
		obj(arr(got["checks"])[0])["fix"] != "Turn on Intel VT-x or AMD-V (SVM) in the firmware setup" {
		t.Fatalf("preflight: %s", encoded(got))
	}
	// The next try, fixed: the latest checks replace the old.
	checks[0] = D{"check": "virtualization", "ok": true, "saw": "/dev/kvm is there", "fix": ""}
	postReport(app, token, withChecks("starting", checks))
	got = obj(obj(e().Admin("install_get", D{"install_id": id}, admin)["install"])["preflight"])
	if got["ok"] != true || integer(got["failed"]) != 0 {
		t.Fatalf("preflight after the fix: %s", encoded(got))
	}
	// The first job's report adds first_job and keeps the host contract
	// (review of 2026-12-09).
	postReport(app, token, withChecks("failed", []D{{"check": "first_job", "ok": false, "saw": "node_list failed", "fix": "Read the carrel journal"}}))
	got = obj(obj(e().Admin("install_get", D{"install_id": id}, admin)["install"])["preflight"])
	names := []string{}
	for _, c := range dicts(got["checks"]) {
		names = append(names, str(c["check"]))
	}
	if strings.Join(names, ",") != "virtualization,disk,first_job" || got["ok"] != false || integer(got["failed"]) != 1 {
		t.Fatalf("preflight after the first job: %s", encoded(got))
	}
	// New names past the bound are dropped, so a token cannot grow the list.
	for k := 0; k < 4; k++ {
		many := []D{}
		for j := 0; j < 12; j++ {
			many = append(many, D{"check": fmt.Sprintf("extra_%c%c", 'a'+k, 'a'+j), "ok": true})
		}
		postReport(app, token, withChecks("failed", many))
	}
	got = obj(obj(e().Admin("install_get", D{"install_id": id}, admin)["install"])["preflight"])
	if n := len(dicts(got["checks"])); n != maxPreflightChecks {
		t.Fatalf("checks kept: %d", n)
	}
}
