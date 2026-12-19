package carrel

import (
	"reflect"
	"testing"
)

func setAttributes(t *testing.T, s *Store, id int, column any) {
	t.Helper()
	if _, err := s.DB.Exec(`UPDATE paired_sites SET attributes=? WHERE id=?`, column, id); err != nil {
		t.Fatal(err)
	}
	s.reloadPairedSites()
}

func storedSite(t *testing.T, s *Store, id int) site {
	t.Helper()
	for _, st := range s.pairedSites() {
		if st.ID == id {
			return st
		}
	}
	t.Fatal("site", id, "missing")
	return site{}
}

// A row's attributes column (schema 8): NULL reads as its kind; a remote lab site
// is a private row with access, star and trusted; anything wider than the
// kind, or not a known shape, reads as the narrowest site instead.
func TestStoredSiteAttributesColumn(t *testing.T) {
	p, _ := fixture(t)
	s := p.Store
	id, err := s.PairedSiteAdd(siteKindPrivate, 1, "zone1", privatePrefix(3), []NodeConfig{{Name: "pve1"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := storedSite(t, s, id); !reflect.DeepEqual(got.siteAttributes, siteAttributesOf(siteKindPrivate)) {
		t.Fatal("NULL column", got.siteAttributes)
	}
	setAttributes(t, s, id, `{"placement":"access","link":"star","trust":"trusted","capabilities":{"gpus":[{"model":"RTX 3080","count":1}]}}`)
	zone := storedSite(t, s, id)
	if zone.ownerPlaced() || !zone.onStar() || zone.untrusted() || zone.autoEntry() || zone.Role != roleMember {
		t.Fatal("remote lab site", zone.siteAttributes)
	}
	if len(zone.Capabilities.GPUs) != 1 || zone.Capabilities.GPUs[0].Model != "RTX 3080" {
		t.Fatal("capabilities", zone.Capabilities)
	}
	narrow := siteAttributesOf(siteKindPrivate)
	for _, bad := range []string{
		`{"placement":"access","link":"evpn","trust":"trusted"}`, // a private row leaves the star
		`{"placement":"access","link":"star","trust":"untrusted"}`,
		`{"placement":"owner","link":"evpn","trust":"trusted"}`,
		`{"placement":"access","link":"star","trust":"trusted","role":"home"}`, // unknown field
		`{"placement":"anyone","link":"star","trust":"trusted"}`,
		`{"placement":"access","link":"star","trust":"trusted","capabilities":{"gpus":[{"model":"x","count":0}]}}`,
		`{"placement":"access","link":"star","trust":"trusted","capabilities":{"gpus":[{"model":"x","count":1,"mode":"shared"}]}}`,
		`{"placement":"owner","link":"star","trust":"trusted"}`, // no shape: the owner's host is untrusted
		`{"placement":"access","link":"star","trust":"trusted"} {}`,
		`not json`,
	} {
		setAttributes(t, s, id, bad)
		if got := storedSite(t, s, id); !reflect.DeepEqual(got.siteAttributes, narrow) {
			t.Fatal("refused attributes read as", got.siteAttributes, bad)
		}
	}
	// A lab row keeps the EVPN: it may add capabilities, not move to the star.
	lab, err := s.PairedSiteAdd(siteKindLab, 1, "lab2", "", []NodeConfig{{Name: "n1", Target: "n1"}})
	if err != nil {
		t.Fatal(err)
	}
	// A refused column on a lab row reads as the lab kind, not as a
	// private site: the kind's shape is the narrowest for its row.
	for _, bad := range []string{`{"placement":"access","link":"star","trust":"trusted"}`, `not json`} {
		setAttributes(t, s, lab, bad)
		if got := storedSite(t, s, lab); !reflect.DeepEqual(got.siteAttributes, siteAttributesOf(siteKindLab)) {
			t.Fatal("a refused lab column read as", got.siteAttributes, bad)
		}
	}
	setAttributes(t, s, lab, `{"placement":"access","link":"evpn","trust":"trusted","capabilities":{"dpus":[{"model":"BlueField-3","count":2}]}}`)
	if got := storedSite(t, s, lab); got.onStar() || got.untrusted() || len(got.Capabilities.DPUs) != 1 {
		t.Fatal("lab row with capabilities", got.siteAttributes)
	}
}
