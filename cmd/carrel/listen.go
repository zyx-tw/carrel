package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"syscall"
	"time"
)

// addressWait is how long listenWhenUp waits for an address the host does not
// have yet, and addressRetry how often it looks.
const (
	addressWait  = time.Minute
	addressRetry = time.Second
)

// listenWhenUp listens on addr. At boot carrel can start before its container
// has the address, so that one error is waited out (#1760); any other, and an
// address still missing after wait, is returned.
func listenWhenUp(ctx context.Context, addr string, wait, retry time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(wait)
	for waiting := false; ; waiting = true {
		ln, err := net.Listen("tcp", addr)
		if !errors.Is(err, syscall.EADDRNOTAVAIL) || time.Now().After(deadline) {
			return ln, err
		}
		if !waiting {
			slog.Warn("listener_waits_for_address", "address", addr)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(retry):
		}
	}
}
