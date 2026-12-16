package main

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testEntry(t *testing.T, names map[string]string) *entry {
	t.Helper()
	return newEntry(&config{Address: "198.18.99.20", Token: token, Names: names}, t.TempDir())
}

func TestTheProofAnswersItsTokenOnly(t *testing.T) {
	h := testEntry(t, nil).plain()
	ask := func(path string) (int, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://198.18.99.20"+path, nil))
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	// The same value as TestOwnProofMatchesTheEntry in internal/carrel.
	if code, body := ask(proofPath + token); code != 200 || body != "535b05600bfbae0d5f44dcc367ab8119618fed2cb1600ee045b403b0e2817460" {
		t.Fatal(code, body)
	}
	for _, path := range []string{proofPath, proofPath + "other", "/", "/.well-known/acme-challenge/x"} {
		if code, _ := ask(path); code == 200 {
			t.Fatal(path, "answered")
		}
	}
}

func TestPlainHTTPRedirectsServedNamesOnly(t *testing.T) {
	h := testEntry(t, map[string]string{"app.example.org": "10.1.2.10:80"}).plain()
	for name, want := range map[string]int{"app.example.org": 308, "APP.example.org:80": 308, "other.example.org": 404} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/a?b=c", nil)
		r.Host = name
		h.ServeHTTP(w, r)
		if w.Code != want || want == 308 && w.Header().Get("Location") != "https://app.example.org/a?b=c" {
			t.Fatal(name, w.Code, w.Header())
		}
	}
}

func TestANameReachesItsMachineAndNoOther(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Host+" "+r.Header.Get("X-Forwarded-For")+" "+r.Header.Get("X-Forwarded-Proto"))
	}))
	defer target.Close()
	e := testEntry(t, map[string]string{"app.example.org": strings.TrimPrefix(target.URL, "http://"), "b.example.org": "10.1.2.11:80"})
	ask := func(host, sni string) (int, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Host, r.RemoteAddr, r.TLS = host, "203.0.113.9:1234", &tls.ConnectionState{ServerName: sni}
		r.Header.Set("X-Forwarded-For", "1.2.3.4")
		e.secure(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := ask("app.example.org", "app.example.org"); code != 200 || body != "app.example.org 203.0.113.9 https" {
		t.Fatal(code, body)
	}
	for _, c := range [][2]string{{"b.example.org", "app.example.org"}, {"other.example.org", "other.example.org"}} {
		if code, _ := ask(c[0], c[1]); code != http.StatusMisdirectedRequest {
			t.Fatal(c, code)
		}
	}
}

func TestABadFileIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "entry.json")
	for _, text := range []string{`{`, `{"address":"::1","token":"` + token + `"}`, `{"address":"198.18.99.20","token":"x"}`,
		`{"address":"198.18.99.20","token":"` + token + `","names":{"a.example.org":"localhost:80"}}`} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := load(path); err == nil {
			t.Fatal("accepted", text)
		}
	}
}
