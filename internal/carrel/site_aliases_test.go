package carrel

import (
	"path/filepath"
	"testing"
)

// A rename of the home site (#1688): records, rules and DNS tags under the
// former name stay the home site's.
func TestAFormerNameOfTheHomeSiteIsTheHomeSite(t *testing.T) {
	c := Config{Site: "b09-a", SiteAliases: []string{"b09"}}
	p := &Platform{Config: c}
	if s, ok := p.siteNamed("b09"); !ok || s.Name != "b09-a" {
		t.Fatalf("siteNamed(b09) = %v %v", s.Name, ok)
	}
	if _, ok := p.siteNamed("gpu"); ok {
		t.Fatal("an unknown name was taken")
	}
	if !p.owns("carrel:b09:tenant:7", "tenant", "7") || !p.owns("carrel:b09-a:grant:g1", "grant", "g1") {
		t.Fatal("a tag under the old or new name is not carrel's")
	}
	if p.owns("carrel:gpu:tenant:7", "tenant", "7") || p.owns("carrel:b09:tenant:7", "tenant", "8") {
		t.Fatal("another site's tag or another id was taken")
	}
	if p.dnsOwner("tenant", "7") != "carrel:b09-a:tenant:7" {
		t.Fatal("new tags carry the new name")
	}
	for _, bad := range [][]string{{"B09"}, {"b09-a"}} {
		c := Config{Site: "b09-a", SiteAliases: bad}
		if validSiteAliases(c) == nil {
			t.Fatalf("aliases %v were taken", bad)
		}
	}
}

func TestStoredNamesTakeTheHomeSitesNewName(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	defer s.DB.Close()
	s.Exec("INSERT INTO tenants(subject,slug,quota,status) VALUES('user:a','alice','{}','active')")
	n := integer(s.Tenant("user:a")["n"])
	s.Put("storage_usage", "1", n, D{"site": "b09", "used": 3})
	s.Put("operations", "op1", n, D{"id": "op1", "state": "queued", "site": "b09"})
	s.Put("networks", "net1", n, D{"name": "lan", "site": "gpu"})
	s.SitePut(siteAccessKind, "b09", D{"mode": "open"})
	s.SitePut(SiteQuotaKind, "1/b09", D{"vcpu": 4})
	c := Config{Site: "b09-a", SiteAliases: []string{"b09"}}
	got, err := MigrateSiteAliases(s, c)
	if err != nil || got != 4 {
		t.Fatalf("rewrote %d: %v", got, err)
	}
	if s.Get("storage_usage", "1")["site"] != "b09-a" || s.Get("operations", "op1")["site"] != "b09-a" {
		t.Fatal("a record kept the old name")
	}
	if s.Get("networks", "net1")["site"] != "gpu" {
		t.Fatal("another site's record changed")
	}
	if s.SiteGet(siteAccessKind, "b09") != nil || s.SiteGet(siteAccessKind, "b09-a")["mode"] != "open" {
		t.Fatal("the access rule did not move")
	}
	if s.SiteGet(SiteQuotaKind, "1/b09-a")["vcpu"] != 4.0 {
		t.Fatal("the quota row did not move")
	}
	// Again: nothing left to rewrite.
	if again, err := MigrateSiteAliases(s, c); err != nil || again != 0 {
		t.Fatalf("second run rewrote %d: %v", again, err)
	}
}
