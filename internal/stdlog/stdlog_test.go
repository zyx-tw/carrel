package stdlog

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a buffer the transport's goroutine and the test share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func capture(t *testing.T) *syncBuffer {
	t.Helper()
	logs := syncBuffer{}
	old, flags, out := slog.Default(), log.Flags(), log.Writer()
	t.Cleanup(func() {
		slog.SetDefault(old)
		log.SetFlags(flags)
		log.SetOutput(out)
	})
	SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	return &logs
}

func TestALineOfTheLibraryKeepsItsWords(t *testing.T) {
	logs := capture(t)
	log.Printf("http: superfluous response.WriteHeader call from %s", "somewhere")
	if line := logs.String(); !strings.Contains(line, "level=INFO") || !strings.Contains(line, "superfluous response.WriteHeader call from somewhere") {
		t.Fatal(line)
	}
}

// The logger slog starts with writes through the log package: it is left as
// it is, and a line of the library still comes out.
func TestTheStartingLoggerIsLeftAlone(t *testing.T) {
	flags, out := log.Flags(), log.Writer()
	t.Cleanup(func() {
		log.SetFlags(flags)
		log.SetOutput(out)
	})
	var lines syncBuffer
	log.SetOutput(&lines)
	SetDefault(slog.Default())
	done := make(chan struct{})
	go func() {
		log.Print("a line of the library")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the log package waits for itself")
	}
	if !strings.Contains(lines.String(), "a line of the library") {
		t.Fatal(lines.String())
	}
}

func TestTheLineThatQuotesAPeerCarriesNoByteOfIt(t *testing.T) {
	logs := capture(t)
	log.Printf("Unsolicited response received on idle HTTP channel starting with %q; err=%v", "HTTP/1.1 200 OK\r\n\r\n{\"access_token\":\"leaked\"}", nil)
	line := logs.String()
	if strings.Contains(line, "leaked") || strings.Contains(line, "access_token") {
		t.Fatal("the peer's bytes are in the log", line)
	}
	if !strings.Contains(line, "level=WARN") || !strings.Contains(line, "http_unsolicited_reply") {
		t.Fatal("the event is not in the log", line)
	}
}

// A prefix someone gave the log package does not bring the bytes back.
func TestThePrefixOfTheLogPackageDoesNotBringTheBytesBack(t *testing.T) {
	logs := capture(t)
	prefix := log.Prefix()
	t.Cleanup(func() { log.SetPrefix(prefix) })
	log.SetPrefix("dependency: ")
	log.Printf("Unsolicited response received on idle HTTP channel starting with %q; err=%v", "leaked", nil)
	if line := logs.String(); strings.Contains(line, "leaked") || !strings.Contains(line, "http_unsolicited_reply") {
		t.Fatal(line)
	}
}

// The real path: a server that writes a second reply nobody asked for, on a
// connection net/http keeps for the next request.
func TestAPeerThatWritesWithNoRequestPending(t *testing.T) {
	logs := capture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Read(make([]byte, 4096))
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"))
		time.Sleep(50 * time.Millisecond)
		_, _ = conn.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 6\r\n\r\nleaked"))
		time.Sleep(time.Second)
	}()
	client := &http.Client{Transport: &http.Transport{}}
	reply, err := client.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, reply.Body)
	_ = reply.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "http_unsolicited_reply") {
		if time.Now().After(deadline) {
			t.Fatal("net/http did not log the unsolicited reply", logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if line := logs.String(); strings.Contains(line, "leaked") {
		t.Fatal("the peer's bytes are in the log", line)
	}
}
