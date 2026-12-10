package freeze

import "testing"

// A renamed site keeps its freezes (#1688).
func TestFreezesUnderAFormerSiteNameStayTheSites(t *testing.T) {
	s := &server{site: "b09-a", aliases: siteAliases("b09")}
	for notes, want := range map[string]bool{
		"carrel-freeze b09-a key1": true,
		"carrel-freeze b09 key1":   true,
		"carrel-freeze gpu key1":   false,
		"carrel-freeze b09-ab key": false,
	} {
		if s.ownNotes(notes) != want {
			t.Fatalf("%q: %v", notes, !want)
		}
	}
}
