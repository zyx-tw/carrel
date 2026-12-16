package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

const ownTestAddress = "203.0.112.20"

// ownFixture is alice's active private site whose node reported its own
// address, with public DNS and the address's answer in the test's hands.
type ownFixture struct {
	p     *Platform
	app   *App
	st    site
	alice int
	txt   map[string][]string
	ips   map[string][]string
	probe error
}

func newOwnFixture(t *testing.T) *ownFixture {
	t.Helper()
	p, app, st, alice := entryFixture(t)
	f := &ownFixture{p: p, app: app, st: st, alice: alice, txt: map[string][]string{}, ips: map[string][]string{}}
	p.lookupTXT = func(_ context.Context, name string) ([]string, error) {
		if v := f.txt[strings.TrimSuffix(name, ".")]; v != nil {
			return v, nil
		}
		return nil, errors.New("no such host")
	}
	p.lookupIP = func(_ context.Context, _, name string) ([]netip.Addr, error) {
		out := []netip.Addr{}
		for _, v := range f.ips[strings.TrimSuffix(name, ".")] {
			out = append(out, netip.MustParseAddr(v))
		}
		return out, nil
	}
	p.ownProbe = func(_ context.Context, address, token string) error {
		if address != ownTestAddress || len(token) != 64 {
			return errors.New("asked another address")
		}
		return f.probe
	}
	return f
}

func (f *ownFixture) e() *Execution {
	return &Execution{P: f.p, S: f.p.Store, Ctx: context.Background()}
}

// report is a reconcile reply of the node, and the check that follows it.
func (f *ownFixture) report(own D) {
	e := f.e()
	if o, due := e.recordOwnEntry(f.st, D{"own_entry": own}); due {
		e.proveOwnAddress(f.st, o)
	}
}

func (f *ownFixture) state() ownSite { o, _ := f.e().ownSite(f.st); return o }

func TestAnOwnAddressIsProvenBeforeItServes(t *testing.T) {
	f := newOwnFixture(t)
	ctx, alice := context.Background(), person("alice", false)
	open := D{"machine": "home", "port": 8080, "proto": "tcp", "public_port": 8081, "address": ownTestAddress}
	f.probe = errors.New("no answer")
	f.report(D{"address": ownTestAddress})
	if o := f.state(); o.State != ownUnverified || len(o.Token) != 64 || o.CheckedAt != 0 {
		t.Fatal("before the node serves the proof", o)
	}
	f.report(D{"address": ownTestAddress, "serving": true})
	if o := f.state(); o.State != ownUnverified || o.Reason != "no answer" || o.CheckedAt == 0 {
		t.Fatal(o)
	}
	if out := f.app.Call(ctx, "port_create", open, alice); failure(out)["code"] != "conflict" {
		t.Fatal("published on an unproven address:", string(encoded(out)))
	}
	// Asked once a minute, not at every reconcile.
	f.probe = nil
	f.report(D{"address": ownTestAddress, "serving": true})
	if f.state().State != ownUnverified {
		t.Fatal("asked again at once")
	}
	e := f.e()
	e.proveOwnAddress(f.st, f.state())
	if f.state().State != ownVerified {
		t.Fatal(f.state())
	}
	out := f.app.Call(ctx, "port_create", open, alice)
	if port := opPort(out); port["state"] != "configuring" || port["address"] != ownTestAddress {
		t.Fatal(string(encoded(out)))
	}
	ports := dicts(e.ownEntryState(f.st)["ports"])
	if len(ports) != 1 || integer(ports[0]["public_port"]) != 8081 || ports[0]["ip"] != "10.1.1.90" && ports[0]["ip"] == nil {
		t.Fatal(ports)
	}
	// The node confirms it.
	f.report(D{"address": ownTestAddress, "serving": true, "ports": []any{ports[0]["id"], "made-up"}})
	list := f.app.Call(ctx, "port_list", D{}, alice)
	if got := dicts(list["own_address_ports"]); len(got) != 1 || got[0]["state"] != "ready" || obj(list["own_address"])["state"] != ownVerified {
		t.Fatal(string(encoded(list)))
	}
	if strings.Contains(string(encoded(list)), f.state().Token) {
		t.Fatal("the token is shown")
	}
	// The lab never forwards it.
	if strings.Contains(string(encoded(f.p.Store.Desired()["ports"])), "8081") {
		t.Fatal("the lab's ports hold the site's")
	}
	// A failed recheck stops new ports and keeps what runs.
	f.probe = errors.New("no answer")
	e.proveOwnAddress(f.st, f.state())
	if f.state().State != ownUnreachable || len(dicts(e.ownEntryState(f.st)["ports"])) != 1 {
		t.Fatal(f.state())
	}
	if out := f.app.Call(ctx, "port_create", merge(open, D{"port": 9000, "public_port": 9001}), alice); failure(out)["code"] != "conflict" {
		t.Fatal(string(encoded(out)))
	}
	if out := f.app.Call(ctx, "port_delete", D{"port_id": ports[0]["id"]}, alice); out["ok"] != true {
		t.Fatal(string(encoded(out)))
	}
	if len(dicts(e.ownEntryState(f.st)["ports"])) != 0 {
		t.Fatal("a closed port is still sent")
	}
	// The owner takes the address out of the site file.
	f.report(D{"address": nil})
	if e.ownEntryState(f.st) != nil || f.state().Address != "" {
		t.Fatal("a withdrawn address stays")
	}
}

func TestAnOwnAddressCannotBeTheLabsOrPrivate(t *testing.T) {
	f := newOwnFixture(t)
	for _, address := range []string{"140.113.60.184", "10.1.2.3", "127.0.0.1", "169.254.169.254", "192.168.1.1", "198.18.99.20", "::1", "x"} {
		f.report(D{"address": address, "serving": true})
		if o := f.state(); o.Address != "" || f.e().ownEntryState(f.st) != nil {
			t.Fatal(address, o)
		}
	}
	list := f.app.Call(context.Background(), "port_list", D{}, person("alice", false))
	if obj(list["own_address"])["state"] != "refused" {
		t.Fatal(string(encoded(list)))
	}
	// A test site's public network counts only beside a home site in it.
	f.p.Config.PublicAddress = "198.18.99.10"
	if f.p.home().PublicAddress == "198.18.99.10" && f.e().ownAddressUsable("198.18.99.20") != "" {
		t.Fatal("the test site's range was refused")
	}
}

func TestTheHostsPortsAreNeverPublished(t *testing.T) {
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	for _, public := range []int{22, 80, 443, 8006, pairingPort, sitePort, 60001} {
		out := f.app.Call(context.Background(), "port_create", D{"machine": "home", "port": 8080, "proto": "tcp", "public_port": public, "address": ownTestAddress}, person("alice", false))
		if failure(out)["code"] != "invalid" {
			t.Fatal(public, string(encoded(out)))
		}
	}
}

// Another tenant cannot publish on the address, a lab machine cannot use it,
// and neither may name a site that is not theirs.
func TestAnotherTenantCannotUseTheAddress(t *testing.T) {
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	ctx := context.Background()
	if out := f.app.Call(ctx, "port_create", D{"machine": "lab", "port": 80, "proto": "tcp", "public_port": 8080, "address": ownTestAddress}, person("alice", false)); failure(out)["code"] == nil {
		t.Fatal("a lab machine took the address:", string(encoded(out)))
	}
	bob := int(num(find(f.p.Store.Tenants(), func(t D) bool { return t["slug"] == "bob" })["n"]))
	id, err := f.p.Store.PairedSiteAdd(siteKindPrivate, bob, "bob", privatePrefix(2), []NodeConfig{{Name: "pve1"}})
	must(err)
	must(f.p.Store.PairedSiteState(id, siteActive))
	theirs := f.p.privateSites(siteActive)[1]
	f.p.Store.Put("machines", 10290, bob, merge(f.p.Store.Get("machines", "10190"), D{"name": "bobs", "vmid": 10290, "tenant_n": bob, "node": theirs.first().Name, "ip": "10.2.2.90", "host": 90}))
	f.p.Hub.Claim(ctx, theirs.first().Name, "s", 1, nil, 0)
	f.txt["_carrel-owner.example.org"], f.ips["app.example.org"] = []string{"carrel-tenant=bob"}, []string{ownTestAddress}
	for tool, args := range map[string]D{
		"port_create":   {"machine": "bobs", "port": 80, "proto": "tcp", "public_port": 8080, "address": ownTestAddress},
		"domain_create": {"machine": "bobs", "target_port": 80, "name": "app.example.org", "address": ownTestAddress},
	} {
		if out := f.app.Call(ctx, tool, args, person("bob", false)); failure(out)["code"] != "forbidden" {
			t.Fatal(tool, string(encoded(out)))
		}
	}
	// Claiming the address gains nothing: bob's node cannot answer its proof.
	e := f.e()
	if o, _ := e.recordOwnEntry(theirs, D{"own_entry": D{"address": ownTestAddress}}); o.State != ownUnverified {
		t.Fatal(o)
	}
	if e.ownEntryState(theirs)["token"] == e.ownEntryState(f.st)["token"] {
		t.Fatal("both sites hold one token")
	}
}

func TestANameNeedsItsDNSAndLeavesWithDelete(t *testing.T) {
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	ctx, alice := context.Background(), person("alice", false)
	add := D{"machine": "home", "target_port": 8080, "name": "app.example.org", "address": ownTestAddress}
	dry := f.app.Call(ctx, "domain_create", merge(add, D{"dry_run": true}), alice)
	if !strings.Contains(string(encoded(dry)), "carrel-tenant=alice") || len(f.e().ownNames(f.alice)) != 0 {
		t.Fatal("the plan names its records and changes nothing:", string(encoded(dry)))
	}
	for _, c := range []struct {
		txt, ips []string
		code     string
	}{
		{nil, []string{ownTestAddress}, "forbidden"},
		{[]string{"carrel-tenant=bob"}, []string{ownTestAddress}, "forbidden"},
		{[]string{"carrel-tenant=alice"}, nil, "conflict"},
		{[]string{"carrel-tenant=alice"}, []string{"203.0.112.99"}, "conflict"},
		{[]string{"carrel-tenant=alice"}, []string{ownTestAddress, "2001:db8::1"}, "conflict"},
	} {
		f.txt["_carrel-owner.example.org"], f.ips["app.example.org"] = c.txt, c.ips
		if out := f.app.Call(ctx, "domain_create", add, alice); failure(out)["code"] != c.code {
			t.Fatal(c, string(encoded(out)))
		}
	}
	f.ips["app.example.org"] = []string{ownTestAddress}
	out := f.app.Call(ctx, "domain_create", add, alice)
	if out["ok"] != true || obj(obj(obj(out["operation"])["result"])["domain"])["url"] != "https://app.example.org" {
		t.Fatal(string(encoded(out)))
	}
	names := dicts(f.e().ownEntryState(f.st)["names"])
	if len(names) != 1 || names[0]["name"] != "app.example.org" || integer(names[0]["port"]) != 8080 {
		t.Fatal(names)
	}
	// The lab's gateway never hears of it.
	if strings.Contains(string(encoded(f.p.Store.Desired()["domains"])), "app.example.org") {
		t.Fatal("the lab serves the site's name")
	}
	f.report(D{"address": ownTestAddress, "serving": true, "names": []any{"app.example.org"}})
	list := f.app.Call(ctx, "domain_list", D{}, alice)
	if got := dicts(list["own_address_domains"]); len(got) != 1 || got[0]["state"] != "ready" || got[0]["machine"] != "home" {
		t.Fatal(string(encoded(list)))
	}
	if out := f.app.Call(ctx, "domain_delete", D{"domain": "app.example.org"}, alice); out["ok"] != true {
		t.Fatal(string(encoded(out)))
	}
	if len(dicts(f.e().ownEntryState(f.st)["names"])) != 0 {
		t.Fatal("a deleted name is still sent")
	}
}

func TestALabNameIsNotAnOwnName(t *testing.T) {
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	for _, name := range []string{"carrel.test", "app.alice.winlab.tw", "*.example.org", "localhost"} {
		out := f.app.Call(context.Background(), "domain_create", D{"machine": "home", "target_port": 80, "name": name, "address": ownTestAddress}, person("alice", false))
		if failure(out)["code"] != "invalid" {
			t.Fatal(name, string(encoded(out)))
		}
	}
}

// What was published leaves with its machine, its owner's access and its site.
func TestOwnEntriesEndWithTheMachineAndTheSite(t *testing.T) {
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	ctx, alice := context.Background(), person("alice", false)
	f.txt["_carrel-owner.app.example.org"], f.ips["app.example.org"] = []string{"carrel-tenant=alice"}, []string{ownTestAddress}
	open := func() {
		for tool, args := range map[string]D{
			"port_create":   {"machine": "home", "port": 80, "proto": "tcp", "public_port": 8080, "address": ownTestAddress},
			"domain_create": {"machine": "home", "target_port": 80, "name": "app.example.org", "address": ownTestAddress},
		} {
			if out := f.app.Call(ctx, tool, args, alice); out["ok"] != true {
				t.Fatal(string(encoded(out)))
			}
		}
	}
	open()
	home := f.p.Store.Get("machines", "10190")
	f.p.execution(ctx).Transaction(func(tx *Execution) { tx.forgetMachine(f.alice, home) })
	if e := f.e(); len(e.ownEntries(f.alice))+len(e.ownNames(f.alice)) != 0 {
		t.Fatal("the entries outlived their machine")
	}
	open()
	e := f.e()
	out := e.RevokeSite(D{"site": f.st.Name, "confirm": f.st.Name})
	if integer(out["own_entries_removed"]) != 2 || len(e.ownEntries(f.alice))+len(e.ownNames(f.alice)) != 0 || f.state().Address != "" {
		t.Fatal(out)
	}
	// A check that ends after the revoke writes nothing back.
	e.proveOwnAddress(f.st, ownSite{Address: ownTestAddress, Token: strings.Repeat("a", 64)})
	if f.state().Address != "" {
		t.Fatal("the revoked site's address came back")
	}
}

func TestOwnProofMatchesTheEntry(t *testing.T) {
	// The same value as TestTheProofAnswersItsTokenOnly in cmd/carrel-entry.
	if got := ownProof(strings.Repeat("0123456789abcdef", 4), "198.18.99.20"); got != "535b05600bfbae0d5f44dcc367ab8119618fed2cb1600ee045b403b0e2817460" {
		t.Fatal(got)
	}
}

func TestOwnNeverPortsCoverTheHost(t *testing.T) {
	for _, port := range []int{22, 80, 443, 8006, 8444, 31300} {
		if !slices.Contains(ownNeverPorts, port) {
			t.Fatal(port)
		}
	}
}

// Only the agent of a revoked site, with the key it was paired with, hears
// site_revoked: every other refusal leaves a node serving what it serves.
func TestOnlyARevokedSitesAgentIsToldSo(t *testing.T) {
	p, _ := fixture(t)
	withPairing(t, p)
	withPrivateCA(t, p)
	srv, client := pairingServer(t, p, unlimited())
	token, key, node := pairedAgent(t, p, client, srv.URL)
	code, got := fetchCert(t, client, srv.URL, token, key)
	if code != 200 {
		t.Fatal(code, got)
	}
	leaf := leafOf(t, str(got["certificate"]))
	h := p.pairingHandler(unlimited())
	ask := func(node string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, claimRequest(node, leaf))
		var out struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out.Error.Code
	}
	if code, _ := ask(node); code != http.StatusOK {
		t.Fatal("the paired agent was refused", code)
	}
	st := p.privateSites(siteActive)[0]
	must(p.Store.PairedSiteState(st.ID, siteRevoked))
	if code, why := ask(node); code != 403 || why != "site_revoked" {
		t.Fatal(code, why)
	}
	if code, why := ask("s9-other"); code != 403 || why != "forbidden" {
		t.Fatal(code, why)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, claimRequest(node, nil))
	if strings.Contains(w.Body.String(), "site_revoked") {
		t.Fatal("told without a certificate")
	}
}

// The check after a publish waits for the site's node, then asks the
// verified address; an entry carrel only recorded is never dialed (#1745).
func TestReachOwnWaitsForTheNode(t *testing.T) {
	tries, gap := reachTries, reachGap
	reachTries, reachGap = 2, time.Millisecond
	t.Cleanup(func() { reachTries, reachGap = tries, gap })
	f := newOwnFixture(t)
	f.report(D{"address": ownTestAddress, "serving": true})
	ctx, alice := context.Background(), person("alice", false)
	served := opPort(f.app.Call(ctx, "port_create", D{"machine": "home", "port": 80, "proto": "udp", "public_port": 8080, "address": ownTestAddress}, alice))
	recorded := opPort(f.app.Call(ctx, "port_create", D{"machine": "home", "port": 80, "proto": "tcp", "public_port": 8080, "address": "203.0.112.77"}, alice))
	if got := reachOwn(ctx, f.p, "port", f.alice, served); got["state"] != "pending" {
		t.Fatal(got)
	}
	if got := reachOwn(ctx, f.p, "port", f.alice, recorded); got["state"] != "not_checked" {
		t.Fatal(got)
	}
	f.report(D{"address": ownTestAddress, "serving": true, "ports": []any{served["id"]}})
	if got := reachOwn(ctx, f.p, "port", f.alice, served); got["state"] != "not_checked" || !strings.Contains(str(got["saw"]), "UDP") {
		t.Fatal(got)
	}
}

// The test site's own public range is accepted end to end, not only when
// the node reports it.
func TestAPortOpensOnTheTestSitesRange(t *testing.T) {
	f := newOwnFixture(t)
	f.p.Config.PublicAddress = "198.18.99.10"
	f.p.ownProbe = func(context.Context, string, string) error { return nil }
	f.report(D{"address": "198.18.99.20", "serving": true})
	out := f.app.Call(context.Background(), "port_create", D{"machine": "home", "port": 80, "proto": "tcp", "public_port": 8080, "address": "198.18.99.20"}, person("alice", false))
	if opPort(out)["address"] != "198.18.99.20" {
		t.Fatal(string(encoded(out)))
	}
}

// A node that names another address at every reply, or withdraws and names
// it again, does not make the lab send a request for each (PLAN 8.4.1).
func TestAChangingAddressIsAskedOnceAMinute(t *testing.T) {
	f := newOwnFixture(t)
	probes, kicks := 0, 0
	f.p.ownProbe = func(context.Context, string, string) error { probes++; return errors.New("no answer") }
	kicked := func() {
		select {
		case <-f.p.maintainKick:
			kicks++
		default:
		}
	}
	kicked()
	kicks = 0
	for range 10 {
		for _, address := range []any{ownTestAddress, "203.0.112.21", "10.1.2.3", nil} {
			f.report(D{"address": address, "serving": true})
			kicked()
		}
	}
	if probes != 1 || kicks > 1 {
		t.Fatalf("%d probes and %d hurried reconciles", probes, kicks)
	}
	// A minute later the next one is asked.
	f.p.Store.SitePut(ownPaceKind, str(f.st.ID), D{"probed": time.Now().Add(-2 * ownRetry).Unix()})
	f.report(D{"address": ownTestAddress, "serving": true})
	if probes != 2 {
		t.Fatal(probes)
	}
}
