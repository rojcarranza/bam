//go:build !windows

package main

import (
	"syscall"
	"testing"
	"time"
)

// A closed terminal sends SIGHUP; bam must treat it like Ctrl-C so a running
// set records itself interrupted.
func TestHangupEndsTheContext(t *testing.T) {
	ctx, _, stop := notifyContext()
	defer stop()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGHUP did not end the context")
	}
}

// Intent: a second Ctrl-C stops waiting for Bamboo at once.
func TestSecondInterruptStopsTheWaiting(t *testing.T) {
	ctx, now, stop := notifyContext()
	defer stop()
	interrupt := func() {
		t.Helper()
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
	}
	interrupt()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the first interrupt did not end the context")
	}
	select {
	case <-now:
		t.Fatal("one interrupt already stopped the waiting")
	default:
	}
	interrupt()
	select {
	case <-now:
	case <-time.After(5 * time.Second):
		t.Fatal("the second interrupt did not stop the waiting")
	}
	// A third one, with a pager still open, must not kill bam: the signal
	// is handled before kill returns, so getting past it is the check.
	interrupt()
}
