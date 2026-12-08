package carrel

import (
	"context"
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
