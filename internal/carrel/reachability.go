package carrel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

// A port or a domain is checked from outside once it is set up (#1600):
// carrel connects to the public address itself and says reachable, pending
// or unreachable, with what it saw and how to fix it. A route that the nodes
// are still applying gets a few tries before the check gives up.

// reachTries and reachGap bound one check: about 15 seconds.
var (
	reachTries = 5
	reachGap   = 3 * time.Second
	reachDial  = 3 * time.Second
	// reachRoots is nil, the system's roots, except in tests.
	reachRoots *x509.CertPool
)

// attemptReach runs the platform's check for the port or domain an
// operation set up. A panic or a missing grant is not_checked.
func attemptReach(p *Platform, op D) (out D) {
	out = D{"state": "not_checked"}
	result := obj(op["result"])
	kind, g := "", D(nil)
	if v := obj(result["port"]); len(v) > 0 {
		kind, g = "port", v
	} else if v := obj(result["domain"]); len(v) > 0 {
		kind, g = "domain", v
	}
	if g == nil {
		return out
	}
	_ = attemptLogged("reachability", func() {
		ctx, cancel := context.WithTimeout(p.ctx, time.Duration(reachTries)*(reachGap+5*time.Second))
		defer cancel()
		if boolean(g["own_address"]) || strings.HasPrefix(str(g["id"]), "own-") {
			out = reachOwn(ctx, p, kind, integer(op["tenant_n"]), g)
			return
		}
		out = p.reach(ctx, kind, g)
	})
	return out
}

// defaultReach connects to a new port or domain the way a client outside
// would.
func defaultReach(ctx context.Context, kind string, g D) D {
	if kind == "port" {
		return reachPort(ctx, publicHost, integer(g["public_port"]), str(g["proto"]), integer(g["port"]))
	}
	return reachDomain(ctx, g)
}

// reachOwn connects to an entry on a site's own address (#1745), once the
// site's node has confirmed it, and only to the address carrel verified: an
// entry carrel merely recorded names any host, and the name's DNS could lead
// anywhere by now.
func reachOwn(ctx context.Context, p *Platform, kind string, n int, g D) D {
	e := p.execution(ctx)
	current := func() D {
		if kind == "port" {
			for _, x := range e.ownEntries(n) {
				if x.ID == str(g["id"]) && x.Served {
					return e.publicOwnEntry(x, n)
				}
			}
			return nil
		}
		for _, x := range e.ownNames(n) {
			if x.Name == str(g["name"]) {
				return e.publicOwnName(x)
			}
		}
		return nil
	}
	now := current()
	if now == nil {
		return D{"state": "not_checked", "saw": "carrel only records this entry: it opens nothing there"}
	}
	for i := 0; now["state"] != "ready"; i++ {
		if i == reachTries || !sleep(ctx, reachGap) {
			return D{"state": "pending", "saw": "the site's node has not confirmed it yet", "fix": "Nothing to fix while the site is online: port_list and domain_list show ready once its node serves it"}
		}
		if now = current(); now == nil {
			return D{"state": "not_checked", "saw": "the entry was removed"}
		}
	}
	address := str(now["address"])
	if kind == "port" {
		return reachPort(ctx, address, integer(now["public_port"]), str(now["proto"]), integer(now["port"]))
	}
	name := str(now["name"])
	var err error
	for range reachTries {
		dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: reachDial}, Config: &tls.Config{ServerName: name, MinVersion: tls.VersionTLS12}}
		var c net.Conn
		if c, err = dialer.DialContext(ctx, "tcp4", net.JoinHostPort(address, "443")); err == nil {
			conn := c.(*tls.Conn)
			until := conn.ConnectionState().PeerCertificates[0].NotAfter
			conn.Close()
			return D{"state": "reachable", "saw": fmt.Sprintf("%s:443 serves a valid certificate for %s until %s", address, name, until.UTC().Format(time.DateOnly))}
		}
		if !sleep(ctx, reachGap) {
			break
		}
	}
	return D{"state": "unreachable", "saw": "no valid certificate for " + name + " at " + address + ":443 yet (" + shortError(err) + ")",
		"fix": "Open TCP ports 80 and 443 to the node at that address; the node orders the certificate again by itself. Its log is journalctl -u carrel-entry"}
}

func reachPort(ctx context.Context, host string, public int, proto string, inner int) D {
	if proto == "udp" {
		return D{"state": "not_checked", "saw": "UDP has no handshake to check from outside"}
	}
	address := net.JoinHostPort(host, fmt.Sprint(public))
	var err error
	for i := 0; i < reachTries; i++ {
		var conn net.Conn
		conn, err = (&net.Dialer{Timeout: reachDial}).DialContext(ctx, "tcp", address)
		if err == nil {
			conn.Close()
			return D{"state": "reachable", "saw": "TCP connects at " + address}
		}
		if !sleep(ctx, reachGap) {
			break
		}
	}
	saw := "TCP to " + address + " failed: " + shortError(err)
	fix := fmt.Sprintf("Start a server that listens on port %d on all addresses (0.0.0.0) of the machine, and check the machine's own firewall allows it", inner)
	if errors.Is(err, syscall.ECONNREFUSED) {
		saw = fmt.Sprintf("nothing listens on port %d of the machine (%s refused)", inner, address)
	} else {
		saw = "no answer at " + address + " (" + shortError(err) + ")"
		fix = fmt.Sprintf("Check the machine is running and its firewall allows TCP %d; if it does, connect again in a minute, since the route may still be applying", inner)
	}
	return D{"state": "unreachable", "saw": saw, "fix": fix}
}

func reachDomain(ctx context.Context, g D) D {
	name := str(g["name"])
	if g["url"] == nil || name == "" {
		return D{"state": "not_checked", "saw": "a wildcard or record name has no single address to open"}
	}
	if g["state"] != "ready" {
		saw := "the certificate for " + name + " is queued"
		if g["ready_at"] != nil {
			saw += ", expected by " + fmt.Sprint(eventTime(g["ready_at"]))
		}
		return D{"state": "pending", "saw": saw, "fix": "Nothing to fix: domain_list shows ready once the certificate is issued, then connect"}
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: noRedirect,
		// A new connection for each try: one kept open could stay with the
		// configuration the gateway had before.
		Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: reachRoots}}}
	defer client.CloseIdleConnections()
	var (
		res      *http.Response
		err      error
		unrouted bool
	)
	for i := 0; i < reachTries; i++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", str(g["url"])+"/", nil)
		req.Header.Set("User-Agent", "carrel-reachability")
		res, err = client.Do(req)
		if err == nil {
			res.Body.Close()
			// The gateway's own 404 says its new configuration is not
			// loaded yet, and nothing about the machine (#1786).
			unrouted = res.StatusCode == http.StatusNotFound && res.Header.Get(noRouteHeader) != ""
			if res.StatusCode < 500 && !unrouted {
				return D{"state": "reachable", "saw": fmt.Sprintf("GET https://%s/ answered HTTP %d", name, res.StatusCode)}
			}
		}
		if !sleep(ctx, reachGap) {
			break
		}
	}
	inner := integer(g["target_port"])
	if err == nil && unrouted {
		return D{"state": "pending", "saw": "the gateway has no route for " + name + " yet", "fix": "Connect again in a minute; if it stays, ask the site's admin to read the gateway's log"}
	}
	if err == nil {
		saw := fmt.Sprintf("GET https://%s/ answered HTTP %d", name, res.StatusCode)
		fix := "The gateway reached the machine, but the server answered with an error: read its log"
		if res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 {
			saw += ": the gateway reached nothing"
			fix = fmt.Sprintf("Start an HTTP server (plain HTTP, not HTTPS) on port %d on all addresses (0.0.0.0) of the machine; the gateway ends TLS for you", inner)
		}
		return D{"state": "unreachable", "saw": saw, "fix": fix}
	}
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	if errors.As(err, &unknown) || errors.As(err, &host) {
		return D{"state": "unreachable", "saw": "the certificate for " + name + " is not valid: " + shortError(err), "fix": "Connect again in a minute; if it stays, ask the site's admin to check the certificate"}
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return D{"state": "unreachable", "saw": name + " does not resolve yet", "fix": "The record is new: connect again in a minute, once DNS has it"}
	}
	return D{"state": "unreachable", "saw": "GET https://" + name + "/ failed: " + shortError(err)}
}

// CheckReachability makes the platform check each new port and domain from
// outside (#1600). The carrel binary turns it on; tests set their own.
func (p *Platform) CheckReachability() { p.reach = defaultReach }
