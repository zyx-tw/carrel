// carrel-entry is a private site's own HTTPS gateway (PLAN 8.4.1, #1745). It
// listens on ports 80 and 443 of the address the site declared, answers the
// control plane's proof there, orders a certificate for each name in its
// file and proxies the name to its machine. Its keys stay on the node.
//
// node-agent.py writes the file and sends SIGHUP when it changed. It runs as
// an unprivileged user (carrel-entry.service).
package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/zyx-tw/carrel/internal/stdlog"
)

// config is /etc/carrel/entry.json.
type config struct {
	Address string `json:"address"`
	Token   string `json:"token"`
	// Names leads each host name to its machine's address and port.
	Names map[string]string `json:"names"`
	// Directory is the ACME directory; empty is Let's Encrypt.
	Directory string `json:"acme_directory"`
	// Device is the tenants' VRF, where the machines are.
	Device string `json:"device"`
}

func load(path string) (*config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c config
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if ip, err := netip.ParseAddr(c.Address); err != nil || !ip.Is4() {
		return nil, errors.New("address must be an IPv4 address")
	}
	if len(c.Token) < 32 {
		return nil, errors.New("token is missing")
	}
	for name, target := range c.Names {
		if _, err := netip.ParseAddrPort(target); err != nil || name != strings.ToLower(name) {
			return nil, fmt.Errorf("invalid target or name for %q", name)
		}
	}
	return &c, nil
}

// proofPath and proof are the control plane's question and the answer it
// expects (internal/carrel/own_site.go ownProof).
const proofPath = "/.well-known/carrel/site/"

func proof(c *config) string {
	sum := sha256.Sum256([]byte(c.Token + "." + c.Address))
	return hex.EncodeToString(sum[:])
}

type entry struct {
	config  atomic.Pointer[config]
	manager *autocert.Manager
	proxy   http.Handler
}

func newEntry(c *config, state string) *entry {
	e := &entry{}
	e.config.Store(c)
	e.manager = &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(state),
		Client: &acme.Client{DirectoryURL: cmp.Or(c.Directory, autocert.DefaultACMEDirectory), UserAgent: "carrel-entry"},
		HostPolicy: func(_ context.Context, host string) error {
			if _, ok := e.config.Load().Names[host]; !ok {
				return errors.New("not a name of this site")
			}
			return nil
		},
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if c.Device != "" {
		dialer.Control = func(_, _ string, raw syscall.RawConn) error {
			var failed error
			if err := raw.Control(func(fd uintptr) {
				failed = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, c.Device)
			}); err != nil {
				return err
			}
			return failed
		}
	}
	e.proxy = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: r.In.Context().Value(targetKey{}).(string)})
			r.Out.Host = r.In.Host
			r.SetXForwarded()
		},
		// No proxy from the environment: a target is one of the machines.
		Transport:     &http.Transport{DialContext: dialer.DialContext, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second},
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Warn("target_failed", "error", err)
			http.Error(w, "The machine does not answer", http.StatusBadGateway)
		},
	}
	return e
}

type targetKey struct{}

// host is a Host header's name, lower case and without a port.
func host(raw string) string {
	if h, _, err := net.SplitHostPort(raw); err == nil {
		raw = h
	}
	return strings.ToLower(strings.TrimSuffix(raw, "."))
}

// plain serves port 80: the proof, the certificate authority's questions,
// and a redirect to HTTPS for the names served here.
func (e *entry) plain() http.Handler {
	redirect := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := host(r.Host)
		if _, ok := e.config.Load().Names[name]; !ok {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "https://"+name+r.URL.RequestURI(), http.StatusPermanentRedirect)
	})
	challenges := e.manager.HTTPHandler(redirect)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token, ok := strings.CutPrefix(r.URL.Path, proofPath); ok {
			c := e.config.Load()
			if token != c.Token {
				http.NotFound(w, r)
				return
			}
			fmt.Fprintln(w, proof(c))
			return
		}
		challenges.ServeHTTP(w, r)
	})
}

// secure serves port 443.
func (e *entry) secure(w http.ResponseWriter, r *http.Request) {
	name := host(r.Host)
	target, ok := e.config.Load().Names[name]
	// A connection made for one name cannot ask another.
	if !ok || r.TLS == nil || r.TLS.ServerName != name {
		http.Error(w, "Not a name of this connection", http.StatusMisdirectedRequest)
		return
	}
	e.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), targetKey{}, target)))
}

// prepare gets each name's certificate now, so the first visitor does not
// wait and a renewal is scheduled after a restart.
func (e *entry) prepare() {
	for name := range e.config.Load().Names {
		go func() {
			_, err := e.manager.GetCertificate(&tls.ClientHelloInfo{ServerName: name,
				CipherSuites:      []uint16{tls.TLS_AES_128_GCM_SHA256, tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
				SupportedCurves:   []tls.CurveID{tls.CurveP256},
				SignatureSchemes:  []tls.SignatureScheme{tls.ECDSAWithP256AndSHA256},
				SupportedVersions: []uint16{tls.VersionTLS13}})
			if err != nil {
				slog.Warn("certificate_failed", "name", name, "error", err)
				return
			}
			slog.Info("certificate_ready", "name", name)
		}()
	}
}

func run(path, state string) error {
	// First of all: a HUP with nobody listening ends the program.
	reload := make(chan os.Signal, 1)
	signal.Notify(reload, syscall.SIGHUP)
	c, err := load(path)
	if err != nil {
		return err
	}
	e := newEntry(c, state)
	server := func(h http.Handler) *http.Server {
		return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 64 << 10,
			ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelDebug)}
	}
	http80, err := net.Listen("tcp4", net.JoinHostPort(c.Address, "80"))
	if err != nil {
		return err
	}
	https443, err := net.Listen("tcp4", net.JoinHostPort(c.Address, "443"))
	if err != nil {
		return err
	}
	tlsConfig := e.manager.TLSConfig()
	tlsConfig.MinVersion = tls.VersionTLS12
	failed := make(chan error, 2)
	go func() { failed <- server(e.plain()).Serve(http80) }()
	go func() {
		s := server(http.HandlerFunc(e.secure))
		s.TLSConfig = tlsConfig
		failed <- s.ServeTLS(https443, "", "")
	}()
	slog.Info("entry_started", "address", c.Address, "names", len(c.Names))
	e.prepare()
	for {
		select {
		case err := <-failed:
			return err
		case <-reload:
			next, err := load(path)
			if err != nil {
				slog.Error("reload_failed", "error", err)
				continue
			}
			if next.Address != c.Address || next.Directory != c.Directory || next.Device != c.Device {
				// The listeners and the account belong to the old values.
				return errors.New("the address or the ACME directory changed: starting again")
			}
			e.config.Store(next)
			slog.Info("entry_reloaded", "names", len(next.Names))
			e.prepare()
		}
	}
}

func main() {
	path := flag.String("config", "/etc/carrel/entry.json", "The site's own entry, written by node-agent.py")
	state := flag.String("state", cmp.Or(os.Getenv("STATE_DIRECTORY"), "/var/lib/carrel-entry"), "Where the account and certificates are kept")
	flag.Parse()
	stdlog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(*path, *state); err != nil {
		slog.Error("entry_stopped", "error", err)
		os.Exit(1)
	}
}
