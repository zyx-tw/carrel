package carrel

import (
	"path/filepath"
	"strings"
	"testing"
)

// rememberSnapshotPlugin writes the rows a site holds once a node reported
// the snapshot plugin (rememberPluginTools), as every site since #663 does:
// its dimensions and tools are known before any node reports it again.
func rememberSnapshotPlugin(s *Store) {
	pl := snapshotPluginInfo()
	k, _ := pl.Kind("snapshot")
	dims := []any{}
	for _, c := range k.Charges {
		dims = append(dims, c.Dimension)
	}
	for _, q := range pl.Quota {
		s.SitePut(pluginQuotaRows, q.Name, quotaRow(q, pl.Name))
	}
	for _, op := range pl.Operations {
		name := pl.Name + "_" + op.Name
		s.SitePut(pluginToolRows, name, D{"name": name, "plugin": pl.Name, "member": op.Member, "read_only": op.ReadOnly, "kind": op.ObjectKind, "dims": dims})
	}
}

// A new database gets no plugin's rows (#2040); a database that holds them
// keeps them, as written; core snapshot or frozen rows from a release
// before v0.22.0 stop the start.
func TestPrepareStore(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	must(PrepareStore(s))
	if len(s.SiteRows(pluginToolRows)) != 0 || len(s.SiteRows(pluginQuotaRows)) != 0 {
		t.Fatal("a new database got plugin rows")
	}
	// A site seeded by v0.84.0 or earlier: its marker and rows stay.
	s.SitePut("migration", "snapshot_plugin_objects", D{"moved": 0, "at": now()})
	rememberSnapshotPlugin(s)
	s.SitePut(pluginQuotaRows, "snapshots", D{"name": "snapshots", "default_limit": 9.0, "plugin": "snapshot"})
	tools := string(encoded(s.SiteRows(pluginToolRows)))
	must(PrepareStore(s))
	if s.SiteGet(pluginQuotaRows, "snapshots")["default_limit"] != 9.0 || string(encoded(s.SiteRows(pluginToolRows))) != tools || s.SiteGet("migration", "snapshot_plugin_objects") == nil {
		t.Fatal("a later start changed the seeded rows")
	}
	s.Exec("INSERT INTO tenants(subject, slug, quota) VALUES('user:x', 'x', '{}')")
	n := integer(s.Rows("SELECT n FROM tenants WHERE slug='x'")[0]["n"])
	for _, kind := range []string{"snapshots", "frozen"} {
		s.Put(kind, "x", n, D{"id": "x"})
		if err := PrepareStore(s); err == nil || !strings.Contains(err.Error(), "v0.81.1") {
			t.Fatal(kind, err)
		}
		s.Remove(kind, "x")
	}
}
