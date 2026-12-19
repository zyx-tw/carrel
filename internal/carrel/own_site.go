package carrel

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// A private site's own public address and domain (PLAN 8.4.1, #1745). The
// owner declares the address in the node's site file; the node reports it,
// carrel proves it, and the owner's ports and names there are then served by
// the site's own node. Nothing of it reaches a lab node, the lab gateway or
// the lab's DNS.

// ownSiteKind holds each private site's declared address, by site id.
const ownSiteKind = "own_addresses"

// ownPaceKind holds when carrel last asked an address for a site, and last
// hurried a reconcile for it. It outlives the address: a node that names
// another one at every reply must not make the lab send requests to each.
const ownPaceKind = "own_address_pace"

// ownPace reports whether what ("probed" or "kicked") may happen again for
// the site, at most once per ownRetry whatever it declares, and notes it.
func (e *Execution) ownPace(st site, what string) bool {
	r, now := e.S.SiteGet(ownPaceKind, str(st.ID)), time.Now()
	if now.Sub(time.Unix(int64(integer(r[what])), 0)) < ownRetry {
		return false
	}
	e.S.SitePut(ownPaceKind, str(st.ID), merge(r, D{what: now.Unix()}))
	return true
}

// The states of a declared address.
const (
	ownUnverified  = "unverified"
	ownVerified    = "verified"
	ownUnreachable = "unreachable"
)

// ownSite is a site's declared address and its proof. Ports and Names are
// what the node said it serves at its last reconcile.
type ownSite struct {
	Address   string   `json:"address"`
	Token     string   `json:"token"`
	State     string   `json:"state"`
	Reason    string   `json:"reason,omitempty"`
	CheckedAt int64    `json:"checked_at,omitempty"`
	Ports     []string `json:"ports,omitempty"`
	Names     []string `json:"names,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func (e *Execution) ownSite(st site) (ownSite, bool) {
	r := e.S.SiteGet(ownSiteKind, str(st.ID))
	if str(r["address"]) == "" {
		return ownSite{}, false
	}
	var o ownSite
	must(json.Unmarshal(encoded(r), &o))
	return o, true
}

func (e *Execution) putOwnSite(st site, o ownSite) {
	e.S.SitePut(ownSiteKind, str(st.ID), decode(string(encoded(o))))
}

// ownSiteOf is the active private site of tenant n and its declared address.
func (e *Execution) ownSiteOf(n int) (site, ownSite, bool) {
	for _, st := range e.P.privateSites(siteActive) {
		if st.Owner == n {
			o, ok := e.ownSite(st)
			return st, o, ok
		}
	}
	return site{}, ownSite{}, false
}

// ownNeverPorts are the host's own ports, which a published port must never
// take: the address is often the one the owner manages the host on.
// node-agent.py (OWN_NEVER_PORTS) refuses the same ones.
var ownNeverPorts = []int{22, 25, 53, 80, 111, 443, 3128, 8006, pairingPort, sitePort}

// pairingPort is the public pairing listener (node-agent.py PAIRING_PORT).
const pairingPort = 8444

// ownPortReserved reports whether public is one of the host's own ports: the
// list above, or Proxmox's migration range.
func ownPortReserved(public int) bool {
	return slices.Contains(ownNeverPorts, public) || public >= 60000 && public <= 60050
}

// benchmarkNet is the range a test site uses as its public network
// (a nested test site): an own address there counts only beside a home site
// that is in it too.
var benchmarkNet = netip.MustParsePrefix("198.18.0.0/15")

// ownAddressUsable says why an address a site declared is refused, or "".
func (e *Execution) ownAddressUsable(raw string) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil || !ip.Is4() {
		return "own_address must be an IPv4 address"
	}
	for _, s := range e.P.configSites() {
		if s.PublicAddress == ip.String() {
			return "This is the lab's public address"
		}
	}
	if e.inPublicPool(ip) {
		return "This address is in the lab's public pool"
	}
	home, _ := netip.ParseAddr(e.P.home().PublicAddress)
	if !publicAddr(ip) && !(benchmarkNet.Contains(ip) && home.IsValid() && benchmarkNet.Contains(home)) {
		return "This address is not reachable from the internet"
	}
	return ""
}

// recordOwnEntry keeps what a private site's reconcile reply says of its own
// address. The reply is untrusted: an address is kept only when it may be a
// site's own, and the lists only name what carrel sent. It returns the site's
// record and whether a check is due.
func (e *Execution) recordOwnEntry(st site, reply any) (ownSite, bool) {
	if !st.ownerPlaced() {
		return ownSite{}, false
	}
	report := obj(obj(reply)["own_entry"])
	if len(report) == 0 {
		// An older node program, or a pass that broke off: no news.
		return ownSite{}, false
	}
	address := str(report["address"])
	old, had := e.ownSite(st)
	if address == "" {
		if why := str(report["error"]); why != "" && had {
			// A site file it cannot read is not a withdrawal.
			old.Error = why[:min(len(why), 300)]
			e.putOwnSite(st, old)
			return ownSite{}, false
		}
		if had || e.S.SiteGet(ownSiteKind, str(st.ID)) != nil {
			e.S.SiteRemove(ownSiteKind, str(st.ID))
			slog.Info("own_address_gone", "site", st.Name)
		}
		return ownSite{}, false
	}
	if why := e.ownAddressUsable(address); why != "" {
		slog.Warn("own_address_refused", "site", st.Name, "reason", why)
		if !had || old.Reason != why {
			// No address is kept, so nothing is ever dialed for it.
			e.S.SitePut(ownSiteKind, str(st.ID), D{"refused": why})
		}
		return ownSite{}, false
	}
	o := old
	if !had || old.Address != address {
		o = ownSite{Address: address, Token: randomID() + randomID(), State: ownUnverified, Reason: "Waiting for the node to answer at the address"}
		// The next pass sends the token; do not wait 5 minutes for it.
		if e.ownPace(st, "kicked") {
			defer e.P.kickMaintenance()
		}
	}
	o.Error = ""
	if why := str(report["error"]); why != "" {
		o.Error = why[:min(len(why), 300)]
	}
	o.Ports, o.Names = []string{}, []string{}
	for _, x := range e.ownEntries(st.Owner) {
		if x.Served && contains(report["ports"], x.ID) {
			o.Ports = append(o.Ports, x.ID)
		}
	}
	for _, x := range e.ownNames(st.Owner) {
		if contains(report["names"], x.Name) {
			o.Names = append(o.Names, x.Name)
		}
	}
	e.putOwnSite(st, o)
	return o, boolean(report["serving"]) && o.due(time.Now()) && e.ownPace(st, "probed")
}

// ownRecheck is how often a verified address is asked again, ownRetry how
// soon one that failed is.
const (
	ownRecheck = time.Hour
	ownRetry   = time.Minute
)

func (o ownSite) due(now time.Time) bool {
	wait := ownRetry
	if o.State == ownVerified {
		wait = ownRecheck
	}
	return now.Sub(time.Unix(o.CheckedAt, 0)) >= wait
}

// ownProof is what the node answers for a token at its address: a server
// that only echoes the path cannot give it. cmd/carrel-entry computes the same.
func ownProof(token, address string) string {
	sum := sha256.Sum256([]byte(token + "." + address))
	return hex.EncodeToString(sum[:])
}

// ownProofPath is where the node answers it.
const ownProofPath = "/.well-known/carrel/site/"

// probeOwnAddress asks the address for its proof: port 80 only, no proxy, no
// redirect, a small answer.
func probeOwnAddress(ctx context.Context, address, token string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", net.JoinHostPort(address, "80"))
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+ownProofPath+token, nil)
	if err != nil {
		return errors.New("the address could not be asked")
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("no answer on TCP port 80 of the address")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != ownProof(token, address) {
		return errors.New("port 80 of the address is answered by something other than this site's node")
	}
	return nil
}

// proveOwnAddress proves a site's address and keeps the result. It runs off
// the writer, after a reconcile the site answered.
func (e *Execution) proveOwnAddress(st site, o ownSite) {
	probe := e.P.ownProbe
	if probe == nil {
		probe = probeOwnAddress
	}
	err := probe(e.Ctx, o.Address, o.Token)
	now, ok := e.ownSite(st)
	active := slices.ContainsFunc(e.P.privateSites(siteActive), func(v site) bool { return v.ID == st.ID })
	if !ok || !active || now.Token != o.Token {
		return // revoked, or another address since
	}
	before := now.State
	now.CheckedAt, now.Reason = time.Now().Unix(), ""
	switch {
	case err == nil:
		now.State = ownVerified
	case before == ownUnverified:
		now.Reason = err.Error()
	default:
		// What is published stays: the owner's line may be down.
		now.State, now.Reason = ownUnreachable, err.Error()
	}
	e.putOwnSite(st, now)
	if now.State != before {
		slog.Info("own_address_checked", "site", st.Name, "address", now.Address, "state", now.State, "reason", now.Reason)
	}
}

// ownEntryState is the own_entry part of a private site's state: its address,
// the proof's token and what the owner published there. nil when the site
// declared none or its owner is suspended.
func (e *Execution) ownEntryState(st site) D {
	if !st.ownerPlaced() || !e.ownerActive(st) {
		return nil
	}
	o, ok := e.ownSite(st)
	if !ok {
		return nil
	}
	here := map[int]D{}
	for _, m := range e.S.Objects("machines", st.Owner) {
		if st.admits(m) {
			here[integer(m["vmid"])] = m
		}
	}
	ports, names := []D{}, []D{}
	for _, x := range e.ownEntries(st.Owner) {
		if m := here[x.VMID]; x.Served && m != nil && x.Address == o.Address {
			ports = append(ports, D{"id": x.ID, "vmid": x.VMID, "ip": m["ip"], "port": x.Port, "proto": x.Proto, "public_port": x.PublicPort})
		}
	}
	for _, x := range e.ownNames(st.Owner) {
		if m := here[x.VMID]; m != nil && x.Address == o.Address {
			names = append(names, D{"name": x.Name, "vmid": x.VMID, "ip": m["ip"], "port": x.TargetPort})
		}
	}
	return D{"address": o.Address, "token": o.Token, "ports": ports, "names": names}
}

// requireOwnAddress is the tenant's own verified address, for a publication
// at raw on machine m. served is false when raw is no site's declared
// address: port_create then only records it.
func (e *Execution) requireOwnAddress(n int, m D, raw string) (served bool) {
	st, o, ok := e.ownSiteOf(n)
	if !ok || o.Address != raw {
		for _, other := range e.P.privateSites(siteActive) {
			if x, has := e.ownSite(other); has && other.Owner != n && x.Address == raw && x.State != ownUnverified {
				fail("forbidden", "This address belongs to another site", D{"recovery": "revise_request"})
			}
		}
		return false
	}
	if !st.admits(m) {
		fail("invalid", "The machine is not on the site that has this address", D{"site": st.Name, "recovery": "revise_request"})
	}
	if o.State != ownVerified {
		details := D{"address": o.Address, "state": o.State, "recovery": "resolve_prerequisite"}
		if o.Reason == "" {
			fail("conflict", "The site's address is not verified: it has not been checked yet. Open TCP port 80 to the node at that address; carrel asks again every few minutes", details)
		}
		failSaying("conflict", "", "The site's address is not verified: {reason}. Open TCP port 80 to the node at that address; carrel asks again every few minutes", D{"reason": o.Reason}, details)
	}
	return true
}

// publicOwnSite is the tenant's site address as port_list and domain_list
// show it, or nil. The token is never shown.
func (e *Execution) publicOwnSite(n int) D {
	for _, st := range e.P.privateSites(siteActive) {
		if st.Owner != n {
			continue
		}
		if why := str(e.S.SiteGet(ownSiteKind, str(st.ID))["refused"]); why != "" {
			return D{"site": st.Name, "state": "refused", "reason": why}
		}
		o, ok := e.ownSite(st)
		if !ok {
			return nil
		}
		out := D{"site": st.Name, "address": o.Address, "state": o.State}
		if o.CheckedAt != 0 {
			out["checked_at"] = o.CheckedAt
		}
		if o.Reason != "" {
			out["reason"] = o.Reason
		}
		if o.Error != "" {
			out["node_error"] = o.Error
		}
		return out
	}
	return nil
}

// forgetOwnSite drops a revoked site's address and everything published on
// it. The node clears its part when its agent next asks (revokedAgent).
func (e *Execution) forgetOwnSite(st site) int {
	if !st.ownerPlaced() {
		return 0
	}
	gone := 0
	if o, ok := e.ownSite(st); ok {
		for _, x := range e.ownEntries(st.Owner) {
			if x.Served && x.Address == o.Address {
				e.S.Remove(ownEntryKind, x.ID)
				gone++
			}
		}
		for _, x := range e.ownNames(st.Owner) {
			e.S.Remove(ownNameKind, x.ID)
			gone++
		}
	}
	e.S.SiteRemove(ownSiteKind, str(st.ID))
	e.S.SiteRemove(ownPaceKind, str(st.ID))
	return gone
}

// revokedAgent reports whether a refused request comes from the agent of a
// revoked private site: it holds the key of the certificate carrel issued
// for that site and node, expired or not. Only then may the node drop what
// it serves. An unknown site, a held restore or a bad certificate says
// nothing, so a lost database never takes a site down.
func (p *Platform) revokedAgent(r *http.Request, node string) bool {
	ca := p.privateSiteCA()
	if ca == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 || p.restoreHeld() {
		return false
	}
	leaf := r.TLS.PeerCertificates[0]
	// As of its issue: a node that was off for weeks holds an expired one.
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: ca.pool, CurrentTime: leaf.NotBefore.Add(time.Minute), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil || len(leaf.URIs) != 1 {
		return false
	}
	id, raw, ok := privateCertSite(leaf.URIs[0])
	if !ok || pairedNodeName(id, raw) != node {
		return false
	}
	st, ok := privateSiteOf(p.Store.queryPairedSites(), id)
	if !ok || st.State != siteRevoked {
		return false
	}
	key := pairingPin(leaf.RawSubjectPublicKeyInfo)
	for _, q := range p.Store.ObjectsContext(r.Context(), "requests", st.Owner) {
		if pairingRequest(q) && integer(q["site_id"]) == id && secureEqual(str(q["key_sha256"]), key) {
			return true
		}
	}
	return false
}

// ownName is a name under the owner's own domain, served by the site's node.
type ownName struct {
	Address    string `json:"address"`
	CreatedAt  int64  `json:"created_at"`
	ID         string `json:"id"`
	Name       string `json:"name"`
	TargetPort int    `json:"target_port"`
	TenantN    int    `json:"tenant_n"`
	VMID       int    `json:"vmid"`
}

const ownNameKind = "own_names"

// ownNameLimit bounds a tenant's names on its own address.
const ownNameLimit = 64

func (e *Execution) ownNames(n int) []ownName { return rowsOf[ownName](e.S, ownNameKind, n) }

// ownNameArgs checks a domain_create with address, short of DNS.
func (e *Execution) ownNameArgs(a, t D) (D, string) {
	if a["name"] == nil || a["machine"] == nil || a["target_port"] == nil || a["sub"] != nil || a["vip"] != nil || a["service"] != nil {
		fail("invalid", "With address, give name, machine and target_port alone", D{"recovery": "revise_request"})
	}
	name := strings.ToLower(strings.TrimSuffix(str(a["name"]), "."))
	if !hostnamePattern.MatchString(name) || len(name) > 253 {
		fail("invalid", "A name on your own address is one exact host name", D{"recovery": "revise_request"})
	}
	zones := []string{specialZone}
	for _, z := range e.zones() {
		zones = append(zones, z.Name)
	}
	for _, z := range zones {
		if z != "" && (under(name, z) || under(z, name)) {
			failSaying("invalid", "", "Names in {zone} go through the lab: use request_create with kind domain", D{"zone": z}, D{"recovery": "revise_request"})
		}
	}
	if e.platformName(name) {
		fail("invalid", "This name belongs to the platform", D{"recovery": "revise_request"})
	}
	m := e.Machine(t, a["machine"])
	if !e.requireOwnAddress(integer(t["n"]), m, str(a["address"])) {
		fail("invalid", "address must be the own address of your private site (own_address in its site file); port_list shows it", D{"recovery": "revise_request"})
	}
	return m, name
}

// ownNameRecords are the DNS records a name needs, as a plan or a refusal
// shows them.
func ownNameRecords(name, address string, t D) D {
	return D{"a": D{"name": name, "type": "A", "value": address},
		"txt": D{"name": ownerRecordPrefix + name, "type": "TXT", "value": ownerRecordValue(t),
			"note": "or at " + ownerRecordPrefix + "<a parent domain>, once for every name under it"}}
}

// checkOwnNameDNS looks the name up in public DNS: the owner's TXT record at
// the name or a parent of it, and an A record that leads to the address
// alone. It runs outside the writer, since the owner's servers may be slow.
func (e *Execution) checkOwnNameDNS(name, address string, t D) {
	ctx, cancel := context.WithTimeout(e.Ctx, 20*time.Second)
	defer cancel()
	txt, ips := e.P.lookupTXT, e.P.lookupIP
	if txt == nil {
		txt = net.DefaultResolver.LookupTXT
	}
	if ips == nil {
		ips = net.DefaultResolver.LookupNetIP
	}
	records := ownNameRecords(name, address, t)
	owned := false
	for at := name; strings.Contains(at, "."); _, at, _ = strings.Cut(at, ".") {
		if found, err := txt(ctx, ownerRecordPrefix+at+"."); err == nil && slices.Contains(found, ownerRecordValue(t)) {
			owned = true
			break
		}
	}
	if !owned {
		fail("forbidden", "The domain is not proven yours: add the TXT record, wait for DNS to serve it, then try again", D{"records": records, "recovery": "resolve_prerequisite"})
	}
	found, err := ips(ctx, "ip", name+".")
	if err != nil || len(found) == 0 {
		fail("conflict", "The name does not resolve yet: add the A record, then try again", D{"records": records, "recovery": "resolve_prerequisite"})
	}
	for _, ip := range found {
		// An AAAA record too: the certificate authority would ask there.
		if ip.Unmap().String() != address {
			failSaying("conflict", "", "The name also resolves to {other}: it must lead to {address} alone", D{"other": ip.Unmap(), "address": address}, D{"records": records, "recovery": "resolve_prerequisite"})
		}
	}
}

// ownNameAdd publishes a name on the site's own address. The queued
// operation checks DNS between its two passes (PreparePublication).
func (e *Execution) ownNameAdd(a, t D) D {
	m, name := e.ownNameArgs(a, t)
	n, vmid, port, address := integer(t["n"]), integer(m["vmid"]), integer(a["target_port"]), str(a["address"])
	row := ownName{ID: "own-" + name, TenantN: n, VMID: vmid, Name: name, Address: address, TargetPort: port, CreatedAt: time.Now().Unix()}
	names := e.ownNames(n)
	for _, x := range names {
		if x.Name != name {
			continue
		}
		if x.VMID != vmid || x.TargetPort != port {
			fail("conflict", "This name already leads to another target; remove it with domain_delete first", D{"recovery": "resolve_prerequisite"})
		}
		row.CreatedAt = x.CreatedAt
	}
	if len(names) >= ownNameLimit {
		failSaying("quota_exceeded", "", "At most {max} names on your own address", D{"max": ownNameLimit}, D{"recovery": "resolve_prerequisite"})
	}
	dry := boolean(a["dry_run"])
	if dry || e.Op != nil && !e.publicationPrepared {
		out := e.publicOwnName(row)
		out["state"] = "planned"
		return D{"domain": out, "dns_records": ownNameRecords(name, address, t), "dry_run": dry, "quota_after": e.Quota(t, "")}
	}
	e.Put(ownNameKind, row.ID, n, row)
	e.Reconcile()
	return D{"domain": e.publicOwnName(row), "dry_run": false, "quota_after": e.Quota(t, "")}
}

// ownNameRemove removes a name on the site's own address, when a names one.
func (e *Execution) ownNameRemove(a, t D) (D, bool) {
	for _, x := range e.ownNames(integer(t["n"])) {
		if x.Name != strings.ToLower(str(a["domain"])) {
			continue
		}
		dry := boolean(a["dry_run"])
		if !dry {
			e.S.Remove(ownNameKind, x.ID)
			e.Reconcile()
		}
		out := e.publicOwnName(x)
		out["state"] = "deleted"
		return D{"domain": out, "dry_run": dry, "quota_after": e.Quota(t, "")}, true
	}
	return nil, false
}

// publicOwnName is a name as domain_list shows it. ready means the node
// serves it; its certificate comes within seconds of that.
func (e *Execution) publicOwnName(x ownName) D {
	out := D{"name": x.Name, "address": x.Address, "target_port": x.TargetPort, "url": "https://" + x.Name, "own_address": true, "state": "configuring"}
	if _, o, ok := e.ownSiteOf(x.TenantN); ok && slices.Contains(o.Names, x.Name) {
		out["state"] = "ready"
	}
	for _, m := range e.S.Objects("machines", x.TenantN) {
		if integer(m["vmid"]) == x.VMID {
			out["machine"] = m["name"]
		}
	}
	return out
}

func (e *Execution) publicOwnNames(n int) []D {
	out := []D{}
	for _, x := range e.ownNames(n) {
		out = append(out, e.publicOwnName(x))
	}
	return out
}
