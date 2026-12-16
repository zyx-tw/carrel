package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A revoked site's node clears its own address; any other refusal leaves it
// serving (#1745).
func TestOnlyARevokedSiteClearsItsAddress(t *testing.T) {
	dir := t.TempDir()
	code := "forbidden"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"` + code + `","message":"Invalid agent token"}}`))
	}))
	defer server.Close()
	seen := filepath.Join(dir, "seen")
	program := filepath.Join(dir, "node-agent")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ncat >> "+seen+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	a := &agent{cfg: config{Control: server.URL, Node: "s1-pve1", NodeAgent: program}, client: server.Client(), held: map[string]bool{}}
	if _, err := a.claim(context.Background(), false); !errors.Is(err, errClaimRefused) || errors.Is(err, errSiteRevoked) {
		t.Fatal(err)
	}
	code = "site_revoked"
	if _, err := a.claim(context.Background(), false); !errors.Is(err, errClaimRefused) || !errors.Is(err, errSiteRevoked) {
		t.Fatal(err)
	}
	if !a.clearOwnEntry(context.Background()) {
		t.Fatal("the clear failed")
	}
	if raw, _ := os.ReadFile(seen); strings.TrimSpace(string(raw)) != `{"op":"own_entry_clear"}` {
		t.Fatal(string(raw))
	}
}
