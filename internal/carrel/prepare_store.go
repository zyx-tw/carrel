package carrel

import "fmt"

// snapshotSeeded is the site row that marks the snapshot plugin's quota and
// tool rows as written (#663). They are written once, so a call before the
// plugin's first report answers unavailable and a later report's values are
// not undone.
const snapshotSeeded = "snapshot_plugin_objects"

// snapshotPluginQuota and snapshotPluginTools are what the snapshot plugin
// declares (plugins/snapshot Describe; a test holds them equal).
var snapshotPluginQuota = []D{
	{"name": "snapshot_gb", "default_limit": 200.0, "unit": "GiB", "measured": true, "plugin": "snapshot"},
	{"name": "snapshots", "default_limit": 4.0, "unit": "", "measured": false, "plugin": "snapshot"},
}

var snapshotPluginTools = []D{
	{"name": "snapshot_create", "plugin": "snapshot", "member": true, "read_only": false, "kind": "snapshot", "dims": []any{"snapshots", "snapshot_gb"}},
	{"name": "snapshot_delete", "plugin": "snapshot", "member": true, "read_only": false, "kind": "snapshot", "dims": []any{"snapshots", "snapshot_gb"}},
	{"name": "snapshot_list", "plugin": "snapshot", "member": true, "read_only": true, "kind": "snapshot", "dims": []any{"snapshots", "snapshot_gb"}},
	{"name": "snapshot_rollback", "plugin": "snapshot", "member": true, "read_only": false, "kind": "snapshot", "dims": []any{"snapshots", "snapshot_gb"}},
}

// PrepareStore readies the database at each start, before any operation is
// recovered. Releases before v0.22.0 kept snapshots and frozen machines in
// core rows; v0.18.0 to v0.81.1 moved them into plugin records at start.
// This release no longer moves them: a database that still has such rows
// stops the start, and is upgraded through v0.81.1 first.
func PrepareStore(s *Store) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("prepare the database: %v", r)
		}
	}()
	s.Transaction(func(tx *Store) {
		if rows := tx.Rows("SELECT kind FROM objects WHERE kind IN ('snapshots', 'frozen') LIMIT 1"); len(rows) > 0 {
			panic(fmt.Sprintf("the database has %s rows from a release before v0.22.0: start v0.81.1 once to move them, then this release", rows[0]["kind"]))
		}
		if tx.SiteGet("migration", snapshotSeeded) != nil {
			return
		}
		for _, q := range snapshotPluginQuota {
			tx.SitePut(pluginQuotaRows, str(q["name"]), q)
		}
		for _, t := range snapshotPluginTools {
			tx.SitePut(pluginToolRows, str(t["name"]), t)
		}
		tx.SitePut("migration", snapshotSeeded, D{"moved": 0, "at": now()})
	})
	return nil
}
