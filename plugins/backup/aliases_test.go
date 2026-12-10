package backup

import (
	"slices"
	"testing"
)

// A renamed site keeps its backups (#1688): the note prefix under a former
// name of the site is still the machine's.
func TestBackupsUnderAFormerSiteNameStayTheSites(t *testing.T) {
	s := &server{site: "b09-a", aliases: siteAliases(" b09, ,old ")}
	got := s.prefixes("carrel-backup b09-a alloc1 ")
	want := []string{"carrel-backup b09-a alloc1 ", "carrel-backup b09 alloc1 ", "carrel-backup old alloc1 "}
	if !slices.Equal(got, want) {
		t.Fatalf("prefixes: %q", got)
	}
	if got := (&server{site: "b09"}).prefixes("carrel-backup b09 a "); len(got) != 1 {
		t.Fatalf("no aliases: %q", got)
	}
}
