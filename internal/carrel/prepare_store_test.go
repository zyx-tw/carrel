package carrel

import (
	"path/filepath"
	"strings"
	"testing"
)

// A new database gets the snapshot plugin's rows once; core snapshot or
// frozen rows from a release before v0.22.0 stop the start.
func TestPrepareStore(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	must(PrepareStore(s))
	if s.SiteGet(pluginToolRows, "snapshot_create") == nil || s.SiteGet(pluginQuotaRows, "snapshots") == nil {
		t.Fatal("the snapshot plugin's rows were not written")
	}
	s.SitePut(pluginQuotaRows, "snapshots", D{"name": "snapshots", "default_limit": 9.0, "plugin": "snapshot"})
	must(PrepareStore(s))
	if s.SiteGet(pluginQuotaRows, "snapshots")["default_limit"] != 9.0 {
		t.Fatal("a later start undid the plugin's report")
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
