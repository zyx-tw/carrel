package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeDNS keeps the one challenge value Obtain publishes.
type fakeDNS struct {
	mu    sync.Mutex
	value string
}

func (d *fakeDNS) Present(_, _, value string) func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.value = value
	return func() {}
}

func (d *fakeDNS) lookup(context.Context, string) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return []string{d.value}, nil
}

// newACMEServer is a CA for one order. It answers finalize with "processing"
// and, like Pebble v2.10.3, without a Location header.
func newACMEServer(t *testing.T, domain string) *httptest.Server {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true}

	var mu sync.Mutex
	var leaf []byte
	authorized := false
	mux := http.NewServeMux()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", "nonce")
		mu.Lock()
		defer mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	reply := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	order := func(status string) map[string]any {
		return map[string]any{"status": status, "authorizations": []string{server.URL + "/authz"},
			"finalize": server.URL + "/finalize", "certificate": server.URL + "/cert"}
	}
	challenge := func(status string) map[string]any {
		return map[string]any{"type": "dns-01", "url": server.URL + "/challenge", "token": "token", "status": status}
	}

	mux.HandleFunc("/directory", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]any{"newNonce": server.URL + "/nonce",
			"newAccount": server.URL + "/account", "newOrder": server.URL + "/new-order"})
	})
	mux.HandleFunc("/nonce", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/account", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", server.URL+"/account/1")
		reply(w, http.StatusCreated, map[string]any{"status": "valid"})
	})
	mux.HandleFunc("/new-order", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", server.URL+"/order")
		reply(w, http.StatusCreated, order("pending"))
	})
	mux.HandleFunc("/authz", func(w http.ResponseWriter, _ *http.Request) {
		status := "pending"
		if authorized {
			status = "valid"
		}
		reply(w, http.StatusOK, map[string]any{"status": status,
			"identifier": map[string]any{"type": "dns", "value": domain},
			"challenges": []any{challenge(status)}})
	})
	mux.HandleFunc("/challenge", func(w http.ResponseWriter, _ *http.Request) {
		authorized = true
		reply(w, http.StatusOK, challenge("valid"))
	})
	mux.HandleFunc("/order", func(w http.ResponseWriter, _ *http.Request) {
		status := "ready"
		if leaf != nil {
			status = "valid"
		}
		reply(w, http.StatusOK, order(status))
	})
	mux.HandleFunc("/finalize", func(w http.ResponseWriter, r *http.Request) {
		der, err := signCSR(r, ca, caKey)
		if err != nil {
			t.Errorf("finalize: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		leaf = der
		reply(w, http.StatusOK, order("processing"))
	})
	mux.HandleFunc("/cert", func(w http.ResponseWriter, _ *http.Request) {
		_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: leaf})
	})
	return server
}

// signCSR issues the certificate a finalize request asks for.
func signCSR(r *http.Request, ca *x509.Certificate, caKey *ecdsa.PrivateKey) ([]byte, error) {
	var jws struct{ Payload string }
	if err := json.NewDecoder(r.Body).Decode(&jws); err != nil {
		return nil, err
	}
	payload, err := base64.RawURLEncoding.DecodeString(jws.Payload)
	if err != nil {
		return nil, err
	}
	var request struct{ CSR string }
	if err := json.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	der, err := base64.RawURLEncoding.DecodeString(request.CSR)
	if err != nil {
		return nil, err
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, fmt.Errorf("csr: %w", err)
	}
	return x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2), DNSNames: csr.DNSNames,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}, ca, csr.PublicKey, caKey)
}

func TestObtainWithoutLocationOnFinalize(t *testing.T) {
	const domain = "app.example.test"
	server := newACMEServer(t, domain)
	dns := &fakeDNS{}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	fullchain, key, err := Issuer{Directory: server.URL + "/directory", HTTP: server.Client(),
		AccountKey: filepath.Join(t.TempDir(), "account.pem"), DNS: dns, LookupTXT: dns.lookup}.Obtain(ctx, domain)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(fullchain, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := pair.Leaf.VerifyHostname(domain); err != nil {
		t.Fatal(err)
	}
}
