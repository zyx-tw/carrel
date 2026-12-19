package main

// A remote lab site's image fetcher (#1941): the agent tells the control plane the
// zone's fetch container is in place, so iso_import and image_import may
// use it. The control plane trusts this from a remote lab site only; a private
// site's agent is its owner's program, and its word is never used.

import (
	"encoding/json"
	"os"
	"strings"
)

const (
	defaultSiteFile  = "/etc/carrel/site.json"
	defaultFetchConf = "/etc/pve/lxc/103.conf"
	// fetchCapability is what the claim says when the fetcher is ready.
	fetchCapability = "fetch"
)

// fetchReady is whether the site file sets fetch and CT 103 is carrel's
// fetch container: the one bootstrap-platform.py --zone-fetch made.
func fetchReady(siteFile, ctConf string) bool {
	raw, err := os.ReadFile(siteFile)
	if err != nil {
		return false
	}
	var site struct {
		Fetch bool `json:"fetch"`
	}
	if json.Unmarshal(raw, &site) != nil || !site.Fetch {
		return false
	}
	conf, err := os.ReadFile(ctConf)
	if err != nil {
		return false
	}
	text := "\n" + string(conf)
	return strings.Contains(text, "\nhostname: carrel-fetch\n") && strings.Contains(text, "carrel-infra")
}

// capabilities are what the agent says it can do in a claim.
func (a *agent) capabilities() []string {
	out := []string{"stream"}
	if fetchReady(or(a.siteFile, defaultSiteFile), or(a.fetchConf, defaultFetchConf)) {
		out = append(out, fetchCapability)
	}
	return out
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
