package main

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary is carrel itself when a test starts it with this set.
const asCarrel = "CARREL_TEST_RUN_MAIN"

func TestMain(m *testing.M) {
	if os.Getenv(asCarrel) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// carrelSite is a site in a directory of its own. The returned channel gets a
// value when a health check asks the issuer whether sign-in works.
func carrelSite(t *testing.T) (dir string, checked chan struct{}) {
	t.Helper()
	checked = make(chan struct{}, 1)
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() == "carrel-health" {
			select {
			case checked <- struct{}{}:
			default:
			}
		}
	}))
	t.Cleanup(issuer.Close)
	dir = t.TempDir()
	// No node answers: ssh reads this file and finds nothing listening.
	ssh := filepath.Join(dir, "ssh_config")
	if err := os.WriteFile(ssh, []byte("Host *\n  HostName 127.0.0.1\n  Port 1\n  BatchMode yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuer.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(dir, "ca.pem"), ca, 0o600); err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(map[string]any{
		"origin": "https://carrel.lab.invalid", "domain": "lab.invalid", "issuer": issuer.URL,
		"oidc":     map[string]any{"admin_groups": []string{"admin"}, "member_groups": []string{"member"}},
		"database": filepath.Join(dir, "carrel.db"), "ssh_config": ssh, "site": "lab", "public_address": "192.0.2.10", "no_gateway": true,
		"nodes": []map[string]any{{"name": "pve1", "target": "pve1"}},
	})
	if err := os.WriteFile(filepath.Join(dir, "config.json"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, checked
}

func carrelCommand(dir string, stderr *bytes.Buffer, args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], append([]string{"-config", filepath.Join(dir, "config.json")}, args...)...)
	cmd.Env = append(os.Environ(), asCarrel+"=1", "SSL_CERT_FILE="+filepath.Join(dir, "ca.pem"))
	cmd.Stderr = stderr
	return cmd
}

// A backup has no connection to the node agents, so a health check in it
// finds every node down and logs an error for each (#1844).
func TestABackupRunStartsNoHealthCheck(t *testing.T) {
	dir, checked := carrelSite(t)
	socket, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	// The serving process of this test: it holds the answer, so a check the
	// run started has the time to show.
	early := false
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-checked:
			early = true
		case <-time.After(2 * time.Second):
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"file":"control.tar.gz"}}`))
	})}
	go func() { _ = server.Serve(socket) }()
	t.Cleanup(func() { _ = server.Close() })

	var stderr bytes.Buffer
	if err := carrelCommand(dir, &stderr, "-backup").Run(); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	if !strings.Contains(stderr.String(), `"backup_complete"`) {
		t.Fatalf("no backup_complete\n%s", &stderr)
	}
	if early || strings.Contains(stderr.String(), "adapter_failed") {
		t.Fatalf("the backup run started the health checks\n%s", &stderr)
	}
}

func TestTheServingProcessStartsTheHealthChecks(t *testing.T) {
	dir, checked := carrelSite(t)
	var stderr bytes.Buffer
	cmd := carrelCommand(dir, &stderr, "-listen", "127.0.0.1:0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-checked:
	case err := <-done:
		t.Fatalf("carrel stopped before a health check: %v\n%s", err, &stderr)
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("no health check\n%s", &stderr)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("stopping: %v\n%s", err, &stderr)
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("carrel did not stop\n%s", &stderr)
	}
}
