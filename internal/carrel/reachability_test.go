package carrel

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A new port is checked from outside before the caller hears it succeeded,
// and the result says reachable or why not (#1600).
func TestANewPortSaysWhetherItIsReachable(t *testing.T) {
	p, _, _ := freezeSite(t)
	asked := D{}
	p.reach = func(_ context.Context, kind string, g D) D {
		asked = D{"kind": kind, "public_port": g["public_port"], "port": g["port"]}
		return D{"state": "unreachable", "saw": "nothing listens on port 8080 of the machine", "fix": "Start a server"}
	}
	r := member(p, "port_create", D{"machine": "box", "port": 8080, "proto": "tcp", "wait_seconds": 20})
	reach := obj(obj(obj(r["operation"])["result"])["reachability"])
	if r["ok"] != true || reach["state"] != "unreachable" || asked["kind"] != "port" || num(asked["port"]) != 8080 || asked["public_port"] == nil {
		t.Fatalf("port_create: %s asked %s", encoded(r), encoded(asked))
	}
}

// The checks themselves, against real sockets.
func TestReachabilityNamesTheProblem(t *testing.T) {
	gap, tries := reachGap, reachTries
	reachGap, reachTries = 10*time.Millisecond, 2
	t.Cleanup(func() { reachGap, reachTries = gap, tries })
	ctx := context.Background()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	port := ln.Addr().(*net.TCPAddr).Port
	if r := reachPort(ctx, "127.0.0.1", port, "tcp", 8080); r["state"] != "reachable" {
		t.Fatalf("open port: %s", encoded(r))
	}
	ln.Close()
	if r := reachPort(ctx, "127.0.0.1", port, "tcp", 8080); r["state"] != "unreachable" || !strings.Contains(str(r["saw"]), "nothing listens on port 8080") {
		t.Fatalf("closed port: %s", encoded(r))
	}
	if r := reachPort(ctx, "127.0.0.1", port, "udp", 53); r["state"] != "not_checked" {
		t.Fatalf("udp: %s", encoded(r))
	}

	if r := reachDomain(ctx, D{"name": "web.alice.example", "url": "https://web.alice.example", "state": "pending", "ready_at": now() + 60}); r["state"] != "pending" || !strings.Contains(str(r["saw"]), "queued") {
		t.Fatalf("queued certificate: %s", encoded(r))
	}
	if r := reachDomain(ctx, D{"name": "*.alice.example", "state": "ready"}); r["state"] != "not_checked" {
		t.Fatalf("wildcard: %s", encoded(r))
	}
	status := 502
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	defer srv.Close()
	// The test server's certificate is its own: the check reports it.
	if r := reachDomain(ctx, D{"name": "127.0.0.1", "url": srv.URL, "state": "ready", "target_port": 8080}); r["state"] != "unreachable" || !strings.Contains(str(r["saw"]), "certificate") {
		t.Fatalf("own certificate: %s", encoded(r))
	}
}

// The gateway's own 404, from before it loaded the new route, is no answer of
// the machine: the check tries again, and never calls it reachable (#1786).
func TestReachabilityDoesNotTakeTheGatewaysOwn404(t *testing.T) {
	gap, tries := reachGap, reachTries
	reachGap, reachTries = 10*time.Millisecond, 3
	t.Cleanup(func() { reachGap, reachTries, reachRoots = gap, tries, nil })

	unrouted, then, calls := 0, 0, 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls <= unrouted {
			w.Header().Set(noRouteHeader, "1")
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(then)
	}))
	defer srv.Close()
	reachRoots = x509.NewCertPool()
	reachRoots.AddCert(srv.Certificate())

	for _, c := range []struct {
		unrouted, then int
		state, saw     string
	}{
		{1, 200, "reachable", "HTTP 200"},
		{1, 502, "unreachable", "HTTP 502"},
		{9, 200, "pending", "no route"},
		// A 404 of the program on the machine is an answer.
		{0, 404, "reachable", "HTTP 404"},
	} {
		unrouted, then, calls = c.unrouted, c.then, 0
		r := reachDomain(context.Background(), D{"name": "127.0.0.1", "url": srv.URL, "state": "ready", "target_port": 8080})
		if r["state"] != c.state || !strings.Contains(str(r["saw"]), c.saw) {
			t.Fatalf("%d unrouted then %d: %s", c.unrouted, c.then, encoded(r))
		}
	}
}
