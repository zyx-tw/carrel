package carrel

import "regexp"

// Automatic upgrades (#1567, #1568). The host of a box runs `carrel upgrade
// apply --auto` (scripts/carrel-cli.py) from a timer: one release at a time,
// each checked against its SHA256SUMS and installed by that release's own
// deploy-go.py, which rolls back on a failed health check. The setting and
// the last result live here, so an admin sees and changes them from the admin
// page or MCP, and the host reads them through the control socket.
//
// With no row the setting is off: a site turns it on itself. The ISO's first
// boot does (first-boot.sh); a site deployed by hand stays off.
const (
	upgradeKind = "settings"
	upgradeID   = "upgrade"
	// The default window, in the host's local time.
	upgradeWindow = "03:00-05:00"
)

var upgradeWindowPattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$`)

func (e *Execution) upgradeGet() D {
	s := e.S.SiteGet(upgradeKind, upgradeID)
	window := str(s["window"])
	if window == "" {
		window = upgradeWindow
	}
	// host is false on a site with no nodes, such as the main site: no host
	// there runs the timer, so the admin page offers no switch.
	out := D{"running": Build(), "host": !e.P.Config.NoMachines, "auto": boolean(s["auto"]), "window": window}
	if last := obj(s["last"]); len(last) > 0 {
		out["last"] = merge(last, D{"at": eventTime(last["at"])})
	}
	if s["changed_at"] != nil {
		out["changed_by"], out["changed_at"] = s["changed_by"], eventTime(s["changed_at"])
	}
	return out
}

// upgradeUpdate changes what it is given: auto and window from an admin, and
// report from the host's upgrade run.
func (e *Execution) upgradeUpdate(a, w D) D {
	if window, ok := a["window"]; ok && (!upgradeWindowPattern.MatchString(str(window)) || str(window)[:5] == str(window)[6:]) {
		fail("invalid", "window is HH:MM-HH:MM in the host's local time, such as 03:00-05:00", D{"recovery": "revise_request"})
	}
	e.Transaction(func(tx *Execution) {
		s := tx.S.SiteGet(upgradeKind, upgradeID)
		if s == nil {
			s = D{}
		}
		if _, ok := a["auto"]; ok {
			s["auto"] = boolean(a["auto"])
		}
		if _, ok := a["window"]; ok {
			s["window"] = str(a["window"])
		}
		if _, ok := a["auto"]; ok || a["window"] != nil {
			s["changed_by"], s["changed_at"] = str(w["username"]), now()
		}
		if report := obj(a["report"]); len(report) > 0 {
			s["last"] = merge(pick(report, "result", "from", "to", "latest", "detail"), D{"at": now()})
		}
		tx.S.SitePut(upgradeKind, upgradeID, s)
	})
	return e.upgradeGet()
}
