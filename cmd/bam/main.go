package main

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/cli"
)

// notifyContext ends when bam is interrupted, terminated or its terminal
// closes (hangup), so a running set records itself interrupted and releases
// its lock instead of staying "running" forever. now closes on a second
// interrupt or termination: stop waiting for Bamboo. A third one kills bam.
func notifyContext() (ctx context.Context, now <-chan struct{}, stop context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	again, done := make(chan struct{}), make(chan struct{})
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		select {
		case <-signals:
			cancel()
		case <-done:
			return
		}
		for {
			select {
			case s := <-signals:
				// A closing terminal can hang up on top of the interrupt the
				// user already sent; that is not a second request.
				if s == syscall.SIGHUP {
					continue
				}
				signal.Stop(signals)
				close(again)
				return
			case <-done:
				return
			}
		}
	}()
	var once sync.Once
	return ctx, again, func() {
		once.Do(func() {
			signal.Stop(signals)
			close(done)
			cancel()
		})
	}
}

func main() {
	ctx, now, stop := notifyContext()
	code := cli.Execute(app.WithStopNow(ctx, now), os.Args[1:], cli.SystemEnv())
	stop()
	os.Exit(code)
}
