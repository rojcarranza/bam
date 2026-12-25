package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rojcarranza/bam/internal/provider"
)

// sendGrace is how long a trigger or restart already sent may still take to
// answer after an interrupt. Cutting it at once would leave a build running
// that bam never learned the key of.
const sendGrace = 10 * time.Second

// InFlight counts the triggers, restarts and set runs a program still has to
// wait for before it exits, and keeps what was learned after an interrupt.
// A nil InFlight counts nothing.
type InFlight struct {
	// OnWait, when set, is called as an interrupted request starts its grace.
	OnWait func()

	mu   sync.Mutex
	idle *sync.Cond
	n    int
	late []string
}

func (f *InFlight) add() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
}

func (f *InFlight) done() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n == 0 && f.idle != nil {
		f.idle.Broadcast()
	}
}

// Busy reports whether anything is still to be waited for.
func (f *InFlight) Busy() bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n > 0
}

// Wait returns once nothing is in flight.
func (f *InFlight) Wait() {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.idle == nil {
		f.idle = sync.NewCond(&f.mu)
	}
	for f.n > 0 {
		f.idle.Wait()
	}
}

func (f *InFlight) note(format string, args ...any) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.late = append(f.late, fmt.Sprintf(format, args...))
}

// Late is what Bamboo answered after an interrupt, for a program that can no
// longer show it where the user asked for it.
func (f *InFlight) Late() []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.late...)
}

type inFlightKey struct{}
type stopNowKey struct{}

// WithInFlight has every trigger, restart and set run under ctx counted in f.
func WithInFlight(ctx context.Context, f *InFlight) context.Context {
	return context.WithValue(ctx, inFlightKey{}, f)
}

// InFlightOf is the InFlight of ctx; nil when it has none.
func InFlightOf(ctx context.Context) *InFlight {
	f, _ := ctx.Value(inFlightKey{}).(*InFlight)
	return f
}

// WithStopNow ends the grace of requests under ctx once now is closed: the
// user's second Ctrl-C.
func WithStopNow(ctx context.Context, now <-chan struct{}) context.Context {
	return context.WithValue(ctx, stopNowKey{}, now)
}

// sendContext is the context a trigger or restart is sent on. It outlives the
// end of ctx by sendGrace, or until the second interrupt. done releases it and
// must be called once the answer is in.
func (s *Service) sendContext(ctx context.Context) (send context.Context, done func()) {
	// Waiting out a rate limit ends with ctx: nothing has been accepted then,
	// and an interrupted command sends nothing again.
	send, cancel := context.WithCancel(provider.WithRetryUntil(context.WithoutCancel(ctx), ctx))
	answered, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		select {
		case <-answered:
			return
		case <-ctx.Done():
		}
		select {
		case <-answered:
			return
		default:
		}
		if f := InFlightOf(ctx); f != nil && f.OnWait != nil {
			f.OnWait()
		}
		select {
		case <-answered:
		case <-StopNowOf(ctx):
			cancel()
		case <-s.Clock.After(sendGrace):
			cancel()
		}
	}()
	return send, func() {
		close(answered)
		<-exited
		cancel()
	}
}

// NoAnswerError says bam sent a trigger or restart and was stopped before
// Bamboo answered, so it may or may not have happened. It reads as an
// interrupt to errors.Is.
type NoAnswerError struct {
	What string
	Try  string
}

func (e *NoAnswerError) Error() string { return e.What }

func (e *NoAnswerError) Unwrap() error { return context.Canceled }

// errNotSent is an interrupt that came before the request went out.
var errNotSent = fmt.Errorf("%w: %w", provider.ErrNotSent, context.Canceled)

func notSent(err error) bool { return errors.Is(err, provider.ErrNotSent) }

// StopNowOf is the channel WithStopNow put in ctx; nil when there is none.
func StopNowOf(ctx context.Context) <-chan struct{} {
	now, _ := ctx.Value(stopNowKey{}).(<-chan struct{})
	return now
}
