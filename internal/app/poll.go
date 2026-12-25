package app

import (
	"errors"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
)

// pollTries is how many failed polls in a row end a watch; one dropped
// connection no longer does.
const pollTries = 3

// lostAfter is how long a set run keeps asking a Bamboo it cannot reach before
// it ends interrupted: long enough for a sleeping laptop or a network switch.
const lostAfter = 10 * time.Minute

// pollPhase is where a pollSession stands.
type pollPhase int

const (
	pollFirst    pollPhase = iota // no poll has succeeded yet
	pollLive                      // the last poll succeeded
	pollRetrying                  // the last poll failed; asking again
	pollEnded                     // watching is over
)

// pollSession is the one rule every polling watch (a build, a log follow, a
// set run's build, a tree) uses for a failed poll: the first poll of a
// session not started live, an error
// that retrying cannot fix (a mistyped key, a bad config, a refused token)
// or pollTries failures in a row end it; any other failure is retried.
// A patient session counts time in place of tries: it ends after lostAfter of
// failures in a row.
type pollSession struct {
	phase pollPhase
	fails int
	clock Clock     // set on a patient session
	since time.Time // a patient session's first failure in a row
}

// livePoll starts a session for a watch whose caller has already read the
// build, so its first poll is no first contact and a failed one is retried.
func livePoll() pollSession {
	return pollSession{phase: pollLive}
}

// ok records a successful poll.
func (p *pollSession) ok() {
	if p.phase != pollEnded {
		p.phase, p.fails, p.since = pollLive, 0, time.Time{}
	}
}

// fail records a failed poll and reports whether to poll again.
func (p *pollSession) fail(err error) bool {
	if p.phase == pollEnded {
		return false
	}
	p.fails++
	spent := p.fails >= pollTries
	if p.clock != nil {
		now := p.clock.Now()
		if p.since.IsZero() {
			p.since = now
		}
		spent = now.Sub(p.since) >= lostAfter
	}
	if p.phase == pollFirst || permanentPollErr(err) || spent {
		p.phase = pollEnded
		return false
	}
	p.phase = pollRetrying
	return true
}

// transientErr reports whether asking again could help: the failure is not one
// that stays however often it is asked.
func transientErr(err error) bool { return !permanentPollErr(err) }

// permanentPollErr reports whether retrying a poll cannot help.
func permanentPollErr(err error) bool {
	switch errs.KindOf(err) {
	case errs.KindConfig, errs.KindAuth, errs.KindUsage:
		return true
	}
	return errors.Is(err, errs.ErrNotFound)
}
