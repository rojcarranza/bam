package app

import (
	"context"

	"github.com/rojcarranza/bam/internal/errs"
)

// awayError is a Bamboo that stayed out of reach for lostAfter. It says
// nothing about any build.
type awayError struct{ err error }

func (e *awayError) Error() string { return e.err.Error() }

func (e *awayError) Unwrap() error { return e.err }

// keepAsking calls ask until it succeeds, fails in a way again does not
// accept, or ctx ends. A failure it does accept that lasts lostAfter is
// returned as an *awayError.
func (s *Service) keepAsking(ctx context.Context, again func(error) bool, ask func() error) error {
	sess := pollSession{phase: pollLive, clock: s.Clock}
	for {
		err := ask()
		if err == nil || ctx.Err() != nil || !again(err) {
			return err
		}
		if !sess.fail(err) {
			return &awayError{err}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Clock.After(MaxPoll):
		}
	}
}

// outOfReach is why a set stops after Bamboo stayed out of reach.
func (r *setRun) outOfReach(away *awayError) *errs.Error {
	return errs.Bamboof("set %s stopped: Bamboo was out of reach for %d minutes", r.p.Name, int(lostAfter.Minutes())).
		WithWhy(describeErr(away.err)).Wrap(away.err)
}

// answerLost is why a set stops after a write whose outcome is unknown.
func (r *setRun) answerLost(write, maybe string, err error) *errs.Error {
	return errs.Bamboof("set %s stopped: Bamboo's answer to the %s was lost", r.p.Name, write).
		WithWhy(maybe + "; " + describeErr(err)).Wrap(err)
}
