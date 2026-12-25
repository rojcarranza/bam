package app

import (
	"context"
	"errors"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
)

// restartPoll and restartWait bound how long Restart waits for Bamboo to
// requeue a restarted build.
const (
	restartPoll = 2 * time.Second
	restartWait = 2 * time.Minute
)

// Restart asks Bamboo to run a finished build's failed jobs again and waits
// until Bamboo has requeued it: until then the build still reads as its old
// result, and a Watch started on it would end at once. A build that is still
// running, or that succeeded, is not restarted (Bamboo would refuse, and
// there is nothing to retry): restarted is false and the caller just watches
// it. It is not a trigger, so the repository's last build is left alone.
func (s *Service) Restart(ctx context.Context, key string) (b provider.Build, restarted bool, err error) {
	return s.restart(ctx, key, func(_ func(error) bool, ask func() error) error { return ask() })
}

// patience runs one request of a restart, again while it fails in a way again
// accepts: a single build's asks once, a set run's is keepAsking.
type patience func(again func(error) bool, ask func() error) error

func (s *Service) restart(ctx context.Context, key string, patient patience) (b provider.Build, restarted bool, err error) {
	if err := ctx.Err(); err != nil {
		return provider.Build{}, false, err
	}
	read := func() (b provider.Build, err error) {
		err = patient(transientErr, func() (err error) {
			b, err = s.P.GetBuild(ctx, key)
			return err
		})
		return b, err
	}
	before, err := read()
	if err != nil {
		return provider.Build{}, false, err
	}
	if !before.State.Finished() || before.State == provider.StateSuccess {
		return before, false, nil
	}
	if err := patient(notSent, func() error { return s.sendRestart(ctx, key) }); err != nil {
		var unanswered *NoAnswerError
		// An unanswered restart may have happened: saying it did keeps one
		// rerun from restarting the build twice.
		return provider.Build{}, errors.As(err, &unanswered), err
	}
	for waited := time.Duration(0); ; waited += restartPoll {
		b, err := read()
		if err != nil {
			// The restart request went out: restarted stays true beside the error.
			return provider.Build{}, true, err
		}
		if !b.State.Finished() || !b.FinishedAt.Equal(before.FinishedAt) {
			return b, true, nil
		}
		if waited >= restartWait {
			return provider.Build{}, false, errs.Bamboof("Bamboo did not restart %s", key).
				WithWhy("the build still shows its earlier result").WithTry("bam open " + key)
		}
		select {
		case <-ctx.Done():
			return provider.Build{}, true, ctx.Err()
		case <-s.Clock.After(restartPoll):
		}
	}
}

// CannotRestart reports whether the provider is known to refuse restarts, so
// hints that suggest a rerun would only fail.
func (s *Service) CannotRestart(ctx context.Context) bool {
	rc, ok := s.P.(provider.RestartChecker)
	return ok && rc.CannotRestart(ctx)
}

// CannotStop reports whether the provider is known to refuse stopping builds.
func (s *Service) CannotStop(ctx context.Context) bool {
	sc, ok := s.P.(provider.StopChecker)
	return ok && sc.CannotStop(ctx)
}

// RefusesRestart is CannotRestart for a command about to restart: a refusal
// learned before is held against the server's version first, as the restart
// itself would, so an upgraded server is not refused on an old answer.
func (s *Service) RefusesRestart(ctx context.Context) bool {
	if !s.CannotRestart(ctx) {
		return false
	}
	_, _ = s.P.ServerInfo(ctx)
	return s.CannotRestart(ctx)
}

// RefusesStop is RefusesRestart for stopping a build.
func (s *Service) RefusesStop(ctx context.Context) bool {
	if !s.CannotStop(ctx) {
		return false
	}
	_, _ = s.P.ServerInfo(ctx)
	return s.CannotStop(ctx)
}

// sendRestart sends the restart, which an interrupt no longer cuts off.
func (s *Service) sendRestart(ctx context.Context, key string) error {
	f := InFlightOf(ctx)
	f.add()
	defer f.done()
	if ctx.Err() != nil {
		return errNotSent
	}
	send, done := s.sendContext(ctx)
	defer done()
	if _, err := s.P.RestartBuild(send, key); err != nil {
		if notSent(err) || send.Err() == nil {
			return err
		}
		e := &NoAnswerError{What: "the restart of " + key + " was sent to Bamboo, which had not answered when bam stopped",
			Try: "bam build show " + key}
		f.note("%s; see %s", e.What, e.Try)
		return e
	}
	if ctx.Err() != nil {
		f.note("%s was restarted", key)
	}
	return nil
}
