package carrel

import "fmt"

// MigrateSiteAliases rewrites the site names stored under a former name of
// the home site (config site_aliases, #1688) to the home site's name: the
// site a record, an operation or a usage sample names, and the access rule
// and quota rows keyed by the name. It runs at every start and changes
// nothing once the names are rewritten. Audit rows keep the names they had.
func MigrateSiteAliases(s *Store, c Config) (rewritten int, err error) {
	if len(c.SiteAliases) == 0 {
		return 0, nil
	}
	defer func() {
		if r := recover(); r != nil {
			rewritten, err = 0, fmt.Errorf("site alias migration: %v", r)
		}
	}()
	home := c.HomeSite()
	s.Transaction(func(tx *Store) {
		for _, alias := range c.SiteAliases {
			rows := tx.Rows("SELECT kind, id FROM objects WHERE json_extract(data, '$.site') = ?", alias)
			tx.Exec("UPDATE objects SET data = json_set(data, '$.site', ?) WHERE json_extract(data, '$.site') = ?", home, alias)
			rewritten += len(rows)
			if access := tx.SiteGet(siteAccessKind, alias); access != nil && tx.SiteGet(siteAccessKind, home) == nil {
				tx.SitePut(siteAccessKind, home, access)
				tx.Exec("DELETE FROM site WHERE kind = ? AND id = ?", siteAccessKind, alias)
				rewritten++
			}
			for _, q := range tx.Rows("SELECT id FROM site WHERE kind = ? AND id LIKE ?", SiteQuotaKind, "%/"+alias) {
				id := str(q["id"])
				tx.Exec("UPDATE site SET id = ? WHERE kind = ? AND id = ?", id[:len(id)-len(alias)]+home, SiteQuotaKind, id)
				rewritten++
			}
		}
	})
	return rewritten, nil
}
