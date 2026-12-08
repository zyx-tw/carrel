package carrel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// An organization's site runs on its own domain (PLAN 8.4), so its DNS,
// port 443 and certificate are the organization's to set up. When its box
// does not answer, the main site checks it from outside in 4 steps and
// stops at the first that fails, so the installer's agent learns which
// record or step is missing and how to fix it (#1598).

// orgProbe is how the main site reaches a box from outside: a resolver, a
// dialer and the roots a certificate must chain to. Tests replace it.
type orgProbe struct {
	lookup func(ctx context.Context, host string) ([]string, error)
	dial   func(ctx context.Context, address string) (net.Conn, error)
	roots  *x509.CertPool // nil: the system's roots
	now    func() time.Time
}

func defaultOrgProbe() orgProbe {
	d := &net.Dialer{}
	return orgProbe{
		lookup: net.DefaultResolver.LookupHost,
		dial:   func(ctx context.Context, address string) (net.Conn, error) { return d.DialContext(ctx, "tcp", address) },
		now:    time.Now,
	}
}

// orgCheckStep timeouts: each step is bounded, so a check ends within
// about 15 seconds.
const orgStepTimeout = 4 * time.Second

// orgCheckEvery is how often anyone may run the checks for one
// organization.
var orgCheckEvery = 10 * time.Second

// orgGoLive runs the 4 steps against an origin: dns, port, certificate and
// health. Each step is {check, ok, saw, fix}; fix only when it failed.
func (pr orgProbe) orgGoLive(ctx context.Context, origin string) []D {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return []D{{"check": "dns", "ok": false, "saw": "the origin is not an https address", "fix": "Register the organization again with its https address, such as https://carrel.example.org"}}
	}
	host := u.Hostname()
	var out []D
	step := func(check string, ok bool, saw, fix string) bool {
		d := D{"check": check, "ok": ok, "saw": saw}
		if !ok {
			d["fix"] = fix
		}
		out = append(out, d)
		return ok
	}

	sctx, cancel := context.WithTimeout(ctx, orgStepTimeout)
	addrs, err := pr.lookup(sctx, host)
	cancel()
	if err != nil || len(addrs) == 0 {
		saw := "no A or AAAA record for " + host
		if err != nil && !isNotFound(err) {
			saw = "the lookup of " + host + " failed: " + shortError(err)
		}
		step("dns", false, saw, "Add an A record (or AAAA) for "+host+" that points at the public address that reaches the box's port 443, then wait for the record's TTL")
		return out
	}
	step("dns", true, host+" resolves to "+strings.Join(addrs, ", "), "")

	var conn net.Conn
	for _, a := range addrs {
		sctx, cancel := context.WithTimeout(ctx, orgStepTimeout)
		conn, err = pr.dial(sctx, net.JoinHostPort(a, "443"))
		cancel()
		if err == nil {
			break
		}
	}
	if conn == nil {
		saw := "nothing accepts TCP on port 443 at " + strings.Join(addrs, ", ")
		if err != nil {
			saw += ": " + shortError(err)
		}
		fix := "Forward TCP 443 from that address to the box (the firewall or router in front of it), and check the box is on"
		for _, a := range addrs {
			if ip := net.ParseIP(a); ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) {
				fix = host + " points at a private address (" + a + "), which the internet cannot reach: point the record at the public address that forwards TCP 443 to the box"
				break
			}
		}
		step("port", false, saw, fix)
		return out
	}
	step("port", true, "port 443 accepts TCP at "+conn.RemoteAddr().String(), "")

	tconn := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: pr.roots, Time: pr.now, MinVersion: tls.VersionTLS12})
	sctx, cancel = context.WithTimeout(ctx, orgStepTimeout)
	err = tconn.HandshakeContext(sctx)
	cancel()
	tconn.Close()
	if err != nil {
		saw, fix := certificateProblem(err, host)
		step("certificate", false, saw, fix)
		return out
	}
	leaf := tconn.ConnectionState().PeerCertificates[0]
	step("certificate", true, fmt.Sprintf("valid for %s until %s", host, leaf.NotAfter.UTC().Format("2006-01-02")), "")

	client := &http.Client{CheckRedirect: noRedirect, Timeout: orgStepTimeout, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return pr.dial(ctx, conn.RemoteAddr().String())
		},
		TLSClientConfig: &tls.Config{ServerName: host, RootCAs: pr.roots, Time: pr.now, MinVersion: tls.VersionTLS12},
	}}
	defer client.CloseIdleConnections()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+host+"/healthz", nil)
	req.Header.Set("User-Agent", "carrel-main-site")
	res, err := client.Do(req)
	if err != nil {
		step("health", false, "GET /healthz failed: "+shortError(err), "Check the gateway forwards https://"+host+" to carrel (CT 101 to CT 100) and that carrel runs: on the host, pct exec 100 -- systemctl status carrel")
		return out
	}
	defer res.Body.Close()
	var body struct{ Status, Service, Version string }
	decodeErr := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&body)
	switch {
	case res.StatusCode != 200:
		step("health", false, fmt.Sprintf("GET /healthz answered HTTP %d", res.StatusCode), "The address answers but carrel does not: check carrel runs in CT 100 (pct exec 100 -- systemctl status carrel) and the end of /var/log/carrel-first-boot.log on the host")
	case decodeErr != nil || body.Status != "ok" || body.Service != "carrel":
		step("health", false, "GET /healthz did not answer as carrel", "Another server answers on port 443 of "+host+": point the record or the port forward at the carrel box")
	default:
		version := ""
		if orgVersionPattern.MatchString(body.Version) {
			version = " " + body.Version
		}
		step("health", true, "carrel"+version+" answers", "")
	}
	return out
}

// certificateProblem says what was wrong with a box's certificate and how
// to fix it.
func certificateProblem(err error, host string) (saw, fix string) {
	var hostErr x509.HostnameError
	var invalid x509.CertificateInvalidError
	var unknown x509.UnknownAuthorityError
	renew := "Run carrel-setup again on the host with --cloudflare-zone and --cloudflare-token-file for the zone of " + host + ", or with --certificate and --key for a pair that covers it"
	switch {
	case errors.As(err, &hostErr):
		names := hostErr.Certificate.DNSNames
		if len(names) == 0 {
			names = []string{hostErr.Certificate.Subject.CommonName}
		}
		return "the certificate is for " + strings.Join(names, ", ") + ", not " + host, renew
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return "the certificate is expired or not valid yet (until " + invalid.Cert.NotAfter.UTC().Format("2006-01-02") + ")", renew
	case errors.As(err, &unknown):
		return "the certificate does not chain to a public root (self-signed or a lab authority)", "Members' computers will not trust it either: " + renew + " from a public authority"
	default:
		return "the TLS handshake failed: " + shortError(err), "Check the gateway serves TLS for " + host + " on port 443: " + renew
	}
}

func isNotFound(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// shortError keeps an error's last part, without addresses of this side.
func shortError(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	if len(s) > 120 {
		s = s[:120]
	}
	return s
}

// orgCheckRoute is GET /v1/orgs/{name}/check: anyone may run the checks
// now against a registered organization's own origin, never another
// address, at most once in 10 seconds per organization.
func (a *App) orgCheckRoute(mux *http.ServeMux) {
	p := a.Platform
	var mu sync.Mutex
	last := map[string]time.Time{}
	mux.HandleFunc("GET /v1/orgs/{name}/check", func(w http.ResponseWriter, r *http.Request) {
		if !p.Config.orgsOn() {
			jsonResponse(w, 404, D{"ok": false, "error": D{"code": "not_found"}})
			return
		}
		name := r.PathValue("name")
		var org D
		if attempt(func() { org = p.execution(r.Context()).S.SiteGet(orgKind, name) }) != nil {
			jsonResponse(w, 503, D{"ok": false, "error": D{"code": "backend_unavailable"}})
			return
		}
		if org == nil || !orgNamePattern.MatchString(name) {
			jsonResponse(w, 404, D{"ok": false, "error": D{"code": "not_found", "message": "No organization has this name"}})
			return
		}
		mu.Lock()
		busy := time.Since(last[name]) < orgCheckEvery
		if !busy {
			last[name] = time.Now()
		}
		mu.Unlock()
		if busy || !a.orgLimit.allow("check:"+clientIP(r, p.Config.TrustedProxy)) {
			jsonResponse(w, 429, D{"ok": false, "error": D{"code": "rate_limited", "message": "Ask again in 10 seconds"}})
			return
		}
		checks := p.orgProbe.orgGoLive(r.Context(), str(org["origin"]))
		live := true
		for _, c := range checks {
			live = live && boolean(c["ok"])
		}
		// A box the checks cannot reach is not reachable from outside: the
		// network's choice, not a failure (#1609). reporting says whether it
		// reported within 15 minutes all the same.
		state, reporting := "up", false
		if !live {
			state = "unreachable"
			var h D
			_ = attempt(func() { h = p.execution(r.Context()).S.SiteGet(orgHealthKind, name) })
			reporting = reportFresh(h, now())
		}
		w.Header().Set("Cache-Control", "no-store")
		jsonResponse(w, 200, D{"ok": true, "org": name, "origin": org["origin"], "live": live, "state": state, "reporting": reporting, "checks": checks})
	})
}
