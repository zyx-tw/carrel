package main

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"
)

// 192.0.2.1 is a documentation address (RFC 5737): no host running this has it.
const missing = "192.0.2.1:0"

func TestListenWhenUpGivesUpOnAnAddressThatNeverComes(t *testing.T) {
	start := time.Now()
	_, err := listenWhenUp(context.Background(), missing, 50*time.Millisecond, 10*time.Millisecond)
	if !errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.Fatalf("got %v, want EADDRNOTAVAIL", err)
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("it did not wait for the address")
	}
}

func TestListenWhenUpStopsWaitingWhenCarrelStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := listenWhenUp(ctx, missing, time.Hour, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestListenWhenUpReturnsAnyOtherErrorAtOnce(t *testing.T) {
	ln, err := listenWhenUp(context.Background(), "127.0.0.1:0", time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var taken net.Listener
	if taken, err = listenWhenUp(context.Background(), ln.Addr().String(), time.Hour, time.Hour); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("got %v, %v, want EADDRINUSE", taken, err)
	}
}
