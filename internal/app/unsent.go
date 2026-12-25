package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
)

// NewBuild, as a choice for an unanswered run, starts another build.
const NewBuild = "new"

// sentMargin allows for Bamboo's clock running behind this computer's when
// builds are compared with the time a trigger was sent.
const sentMargin = 5 * time.Minute

// A plan's builds are listed four times deeper, up to sentDeep, until the
// list reaches back to before the trigger.
const (
	sentListing = 25
	sentDeep    = 1600
)

// sentRead is how many of the oldest listed builds are read in full: the list
// carries no queue time.
const sentRead = 25

// UnansweredRun is a run whose trigger was sent and never answered, with the
// builds of its plan that could be the one it started, newest first.
type UnansweredRun struct {
	Name    string
	PlanKey string
	SentAt  time.Time
	Builds  []provider.Build
}

// Sent is when the trigger went out, written like the builds' queued times.
func (r UnansweredRun) Sent() string { return clockTime(r.SentAt) }

// Nearest is the index of the build queued closest to the time the trigger
// was sent, the likeliest to be the run's. It is -1 when one of the builds
// read in full has no queue time: that one could be the run's as well.
func (r UnansweredRun) Nearest() int {
	best, gap := -1, time.Duration(0)
	for i := max(0, len(r.Builds)-sentRead); i < len(r.Builds); i++ {
		at := r.Builds[i].QueuedAt
		if at.IsZero() {
			return -1
		}
		if d := at.Sub(r.SentAt).Abs(); best < 0 || d < gap {
			best, gap = i, d
		}
	}
	return best
}

// WhenText is when b was queued or else started, or "" when Bamboo says
// neither.
func WhenText(b provider.Build) string {
	switch {
	case !b.QueuedAt.IsZero():
		return "queued " + clockTime(b.QueuedAt)
	case !b.StartedAt.IsZero():
		return "started " + clockTime(b.StartedAt)
	}
	return ""
}

func queuedAt(b provider.Build) time.Time {
	if b.QueuedAt.IsZero() {
		return b.StartedAt
	}
	return b.QueuedAt
}

func clockTime(t time.Time) string { return t.Local().Format("Jan 2 15:04:05") }

// UnansweredError stops a resume that cannot tell whether a run already has
// its build. SetOptions.Build answers it.
type UnansweredError struct {
	ID  string
	Run UnansweredRun
}

func (e *UnansweredError) Error() string { return e.Unwrap().Error() }

// Unwrap is the error as every command prints one.
func (e *UnansweredError) Unwrap() error {
	r := e.Run
	var builds []string
	for _, b := range r.Builds {
		state := string(b.State)
		if when := WhenText(b); when != "" {
			state += ", " + when
		}
		builds = append(builds, fmt.Sprintf("%s (%s)", b.Key, state))
	}
	try := fmt.Sprintf("bam set resume %s --build KEY to watch one of these builds, or --build %s to start another", e.ID, NewBuild)
	if i := r.Nearest(); i >= 0 {
		try = fmt.Sprintf("bam set resume %s --build %s to watch the build nearest that time, or --build %s to start another",
			e.ID, r.Builds[i].Key, NewBuild)
	}
	return errs.Usagef("set run %s sent a build of %s and never recorded Bamboo's answer", e.ID, r.PlanKey).
		WithWhy(fmt.Sprintf("bam sent it %s; %s may be %s", r.Sent(), r.Name, strings.Join(builds, ", "))).
		WithTry(try)
}

// settleUnanswered gives a run whose trigger went unanswered its build before
// rec runs on: the chosen one, or none to start it, which needs no choice
// when the plan has no build that could be it.
func (s *Service) settleUnanswered(ctx context.Context, rec *SetRecord, choice string) error {
	taken, err := s.recordedKeys(*rec)
	if err != nil {
		return err
	}
	chosen := false
	for i := range rec.Stages {
		for j := range rec.Stages[i].Runs {
			run := &rec.Stages[i].Runs[j]
			if run.TriggerSent == nil || run.BuildKey != "" || run.Phase().Settled() {
				continue
			}
			switch choice {
			case NewBuild:
				run.TriggerSent = nil
			case "":
				builds, err := s.buildsSince(ctx, run.PlanKey, *run.TriggerSent, taken)
				if err != nil {
					return err
				}
				if len(builds) == 0 {
					run.TriggerSent = nil
					continue
				}
				// Only a save that failed leaves a second run unanswered. Keep
				// the choice just made, so the next resume asks about this one.
				if chosen {
					if err := s.Sets.Save(*rec); err != nil {
						return recordErr(err)
					}
				}
				return &UnansweredError{ID: rec.ID, Run: UnansweredRun{Name: run.RunName(), PlanKey: run.PlanKey, SentAt: *run.TriggerSent, Builds: builds}}
			default:
				if err := s.checkChosen(ctx, run.PlanKey, choice, taken); err != nil {
					return err
				}
				run.BuildKey, run.TriggerSent = choice, nil
				taken[choice] = true
			}
			choice, chosen = "", true
		}
	}
	if choice != "" {
		return errs.Usagef("set run %s has no unanswered run", rec.ID).WithTry("leave out --build")
	}
	return nil
}

// recordedKeys are the builds set runs already hold, rec's included.
func (s *Service) recordedKeys(rec SetRecord) (map[string]bool, error) {
	all, err := s.Sets.all()
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, r := range append(all, rec) {
		if r.Origin != rec.Origin {
			continue
		}
		for _, st := range r.Stages {
			for _, run := range st.Runs {
				if run.BuildKey != "" {
					keys[run.BuildKey] = true
				}
			}
		}
	}
	return keys, nil
}

// buildsSince lists plan's builds that may have been started at sent or later
// and no set run holds. A queued build can carry no time at all, so only one
// known to be older ends the search.
func (s *Service) buildsSince(ctx context.Context, plan string, sent time.Time, taken map[string]bool) ([]provider.Build, error) {
	for limit := sentListing; ; limit *= 4 {
		builds, err := s.P.ListBuilds(ctx, plan, provider.ListOptions{Limit: limit, Unfinished: true})
		if err != nil {
			return nil, err
		}
		var out []provider.Build
		reached := len(builds) < limit
		for _, b := range builds {
			if at := queuedAt(b); !at.IsZero() && at.Before(sent.Add(-sentMargin)) {
				reached = true
				break
			}
			if !taken[b.Key] {
				out = append(out, b)
			}
		}
		if reached || limit >= sentDeep {
			return s.readOldest(ctx, out, sent)
		}
	}
}

// readOldest reads the oldest listed builds in full and leaves out those that
// turn out to have been queued before the trigger, reading newer ones until as
// many as Nearest looks at have been read.
func (s *Service) readOldest(ctx context.Context, listed []provider.Build, sent time.Time) ([]provider.Build, error) {
	var kept []provider.Build // newest first
	n := len(listed)
	for n > 0 && len(kept) < sentRead {
		batch := listed[max(0, n-(sentRead-len(kept))):n]
		n -= len(batch)
		reads := s.readBuilds(ctx, batch)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var read []provider.Build
		for _, b := range batch {
			if r := reads[b.Key]; r.err == nil {
				b = r.b
			}
			if !b.QueuedAt.IsZero() && b.QueuedAt.Before(sent.Add(-sentMargin)) {
				continue
			}
			read = append(read, b)
		}
		kept = append(read, kept...)
	}
	return append(slices.Clone(listed[:n]), kept...), nil
}

func (s *Service) checkChosen(ctx context.Context, plan, key string, taken map[string]bool) error {
	if !strings.HasPrefix(key, plan+"-") {
		return errs.Usagef("%s is not a build of %s", key, plan).WithTry("bam build list " + plan)
	}
	if taken[key] {
		return errs.Usagef("%s already belongs to a set run", key).WithTry("bam build list " + plan)
	}
	_, err := s.P.GetBuild(ctx, key)
	return err
}
