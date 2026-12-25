package app

import (
	"context"
	"fmt"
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
// was sent: the likeliest to be the run's. Builds with no time give way to
// timed ones, and among themselves the oldest wins.
func (r UnansweredRun) Nearest() int {
	best, gap := len(r.Builds)-1, time.Duration(-1)
	for i, b := range r.Builds {
		at := queuedAt(b)
		if at.IsZero() {
			continue
		}
		if d := at.Sub(r.SentAt).Abs(); gap < 0 || d < gap {
			best, gap = i, d
		}
	}
	return best
}

// QueuedText is when b was queued, or "" when Bamboo does not say.
func QueuedText(b provider.Build) string {
	if at := queuedAt(b); !at.IsZero() {
		return "queued " + clockTime(at)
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
		if when := QueuedText(b); when != "" {
			state += ", " + when
		}
		builds = append(builds, fmt.Sprintf("%s (%s)", b.Key, state))
	}
	return errs.Usagef("set run %s sent a build of %s and never recorded Bamboo's answer", e.ID, r.PlanKey).
		WithWhy(fmt.Sprintf("bam sent it %s; %s may be %s", r.Sent(), r.Name, strings.Join(builds, ", "))).
		WithTry(fmt.Sprintf("bam set resume %s --build %s to watch the build nearest that time, or --build %s to start another",
			e.ID, r.Builds[r.Nearest()].Key, NewBuild))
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
			return out, nil
		}
	}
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
