package carrel

import "fmt"

// PrepareStore readies the database at each start, before any operation is
// recovered. Releases before v0.22.0 kept snapshots and frozen machines in
// core rows; v0.18.0 to v0.81.1 moved them into plugin records at start.
// This release no longer moves them: a database that still has such rows
// stops the start, and is upgraded through v0.81.1 first.
//
// Up to v0.84 it also wrote one plugin's quota and tool rows on a new
// database (#663). It no longer does: those rows come from the plugins'
// own reports (rememberPluginTools), and a database that holds them keeps
// them (#2040).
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
	})
	return nil
}
