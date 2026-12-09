package carrel

import "testing"

// privateShape is a stored private site as its row reads.
func privateShape() site {
	return site{Kind: siteKindPrivate, siteAttributes: siteAttributesOf(siteKindPrivate)}
}

// Each shape answers the attribute questions as #1648's table says, and a
// stored row's kind still reads as the shape it was (no behaviour change).
func TestSiteShapesAnswerByAttribute(t *testing.T) {
	home := site{siteAttributes: configSiteAttributes(true)}
	second := site{siteAttributes: configSiteAttributes(false)}
	lab := site{Kind: siteKindLab, siteAttributes: siteAttributesOf(siteKindLab)}
	private := privateShape()
	for _, c := range []struct {
		name                                      string
		s                                         site
		owner, star, untrusted, autoEntry, isHome bool
	}{
		{"home config site", home, false, false, false, true, true},
		{"second config site", second, false, false, false, true, false},
		{"stored lab site", lab, false, false, false, true, false},
		{"private site", private, true, true, true, false, false},
		// A site built without attributes (a zero site{}) is a trusted lab
		// site, as one with an empty kind was.
		{"zero site", site{}, false, false, false, true, false},
	} {
		got := []bool{c.s.ownerPlaced(), c.s.onStar(), c.s.untrusted(), c.s.autoEntry(), c.s.Role == roleHome}
		want := []bool{c.owner, c.star, c.untrusted, c.autoEntry, c.isHome}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: ownerPlaced, onStar, untrusted, autoEntry, home = %v, want %v", c.name, got, want)
			}
		}
	}
	// A lab zone (#1648) is placed by its access rule, on the star, trusted:
	// no lab-wide feature is refused, and entry waits for the exit node.
	zone := site{siteAttributes: siteAttributes{Placement: placementAccess, Link: linkStar, Trust: trustTrusted, Role: roleMember}}
	if zone.ownerPlaced() || !zone.onStar() || zone.untrusted() || zone.autoEntry() {
		t.Fatal("a lab zone answers like another shape", zone.siteAttributes)
	}
}
