package main

import (
	"runtime"
	"syscall"
	"testing"
	"time"
)

// Intent: a third Ctrl-C, pressed while a pager is still open, does not kill
// bam and leave the pager with the terminal.
func TestAThirdInterruptDoesNotKillBam(t *testing.T) {
	ctx, now, stop := notifyContext()
	defer stop()
	// Aimed at this thread, a signal is handled before the call returns: an
	// unsubscribed one ends the process right there, never after the test.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	interrupt := func() {
		t.Helper()
		if err := syscall.Tgkill(syscall.Getpid(), syscall.Gettid(), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(done <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(what)
		}
	}
	interrupt()
	wait(ctx.Done(), "the first interrupt did not end the context")
	interrupt()
	wait(now, "the second interrupt did not stop the waiting")
	interrupt()
}
