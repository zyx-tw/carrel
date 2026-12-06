// Package stdlog decides what the Go standard library's own log lines may
// carry into the journal.
//
// slog.SetDefault also points the log package at the new logger, so a line
// the library writes on its own goes wherever carrel's lines go: the journal
// and, for WARN and above, the collector. One of them quotes what a peer
// sent: net/http logs the bytes a server wrote on a connection with no
// request pending. From an issuer those bytes can be a token reply (#1516).
package stdlog

import (
	"fmt"
	"log"
	"log/slog"
	"strings"
)

// unsolicited is in the line of net/http that quotes a peer's bytes.
const unsolicited = "Unsolicited response received on idle HTTP channel"

// SetDefault is slog.SetDefault, with the log package kept from writing a
// peer's bytes through the logger. Call it in place of slog.SetDefault:
// that one points the log package back at the logger every time.
func SetDefault(l *slog.Logger) {
	slog.SetDefault(l)
	// The handler slog starts with writes through the log package itself:
	// a writer that called it from there would wait for the lock it holds.
	if fmt.Sprintf("%T", l.Handler()) == "*slog.defaultHandler" {
		return
	}
	log.SetFlags(0)
	log.SetOutput(writer{l})
}

// writer takes one line of the log package per Write and gives it to the
// logger it was made for.
type writer struct{ to *slog.Logger }

func (w writer) Write(p []byte) (int, error) {
	line := strings.TrimSuffix(string(p), "\n")
	// Anywhere in the line: a prefix or a date the log package was given
	// comes before it.
	if strings.Contains(line, unsolicited) {
		// The event without the bytes: a peer that does this is worth a look.
		w.to.Warn("http_unsolicited_reply", "bytes", "withheld")
		return len(p), nil
	}
	// Any other line is the library's own words, as slog.SetDefault passes them.
	w.to.Info(line)
	return len(p), nil
}
