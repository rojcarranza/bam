package app

import (
	"context"
	"fmt"
	"maps"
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

// sentListing is how many of a plan's newest builds are searched.
const sentListing = 50

// UnansweredRun is a run whose trigger was sent and never answered, with the
// builds of its plan that could be the one it started, newest first.
type UnansweredRun struct {
	Name    string
	PlanKey string
	SentAt  time.Time
	Builds  []provider.Build
}

// UnansweredError stops a resume that cannot tell whether a run already has
// its build. SetOptions.Builds answers it.
type UnansweredError struct {
	ID   string
	Runs []UnansweredRun
}

func (e *UnansweredError) Error() string { return e.Unwrap().Error() }

// Unwrap is the error as every command prints one.
func (e *UnansweredError) Unwrap() error {
	var plans, why, try []string
	for _, r := range e.Runs {
		var builds []string
		for _, b := range r.Builds {
			builds = append(builds, fmt.Sprintf("%s (%s)", b.Key, b.State))
		}
		plans = append(plans, r.PlanKey)
		why = append(why, r.Name+" may be "+strings.Join(builds, ", "))
		try = append(try, "--build "+shellWord(r.Name+"="+r.Builds[0].Key))
	}
	return errs.Usagef("set run %s sent a build of %s and never recorded Bamboo's answer", e.ID, strings.Join(plans, ", ")).
		WithWhy(strings.Join(why, "; ")).
		WithTry(fmt.Sprintf("bam set resume %s %s to watch that build, or =%s to start another", e.ID, strings.Join(try, " "), NewBuild))
}

// shellWord quotes s when a shell would read it as more than one plain word.
func shellWord(s string) string {
	if !strings.ContainsAny(s, " []*?{}'\"$&|;<>()\\`!~#") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// settleUnanswered gives every run whose trigger went unanswered its build
// before rec runs on: the chosen one, or none to start it, which needs no
// choice when the plan has no build that could be it.
func (s *Service) settleUnanswered(ctx context.Context, rec *SetRecord, choices map[string]string) error {
	taken, err := s.recordedKeys(*rec)
	if err != nil {
		return err
	}
	unused := maps.Clone(choices)
	ask := &UnansweredError{ID: rec.ID}
	for i := range rec.Stages {
		for j := range rec.Stages[i].Runs {
			run := &rec.Stages[i].Runs[j]
			if run.TriggerSent == nil || run.BuildKey != "" || run.Phase().Settled() {
				continue
			}
			name := run.RunName()
			choice, chosen := choices[name]
			delete(unused, name)
			switch {
			case choice == NewBuild:
				run.TriggerSent = nil
			case chosen:
				if err := s.checkChosen(ctx, run.PlanKey, choice, taken); err != nil {
					return err
				}
				run.BuildKey, run.TriggerSent = choice, nil
				taken[choice] = true
			default:
				builds, err := s.buildsSince(ctx, run.PlanKey, *run.TriggerSent, taken)
				if err != nil {
					return err
				}
				if len(builds) == 0 {
					run.TriggerSent = nil
					continue
				}
				ask.Runs = append(ask.Runs, UnansweredRun{Name: name, PlanKey: run.PlanKey, SentAt: *run.TriggerSent, Builds: builds})
			}
		}
	}
	if len(unused) > 0 {
		names := slices.Sorted(maps.Keys(unused))
		return errs.Usagef("set run %s has no unanswered run %s", rec.ID, strings.Join(names, ", ")).
			WithTry("leave out --build")
	}
	if len(ask.Runs) > 0 {
		return ask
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
	builds, err := s.P.ListBuilds(ctx, plan, provider.ListOptions{Limit: sentListing, Unfinished: true})
	if err != nil {
		return nil, err
	}
	var out []provider.Build
	for _, b := range builds {
		at := b.QueuedAt
		if at.IsZero() {
			at = b.StartedAt
		}
		if !at.IsZero() && at.Before(sent.Add(-sentMargin)) {
			break
		}
		if !taken[b.Key] {
			out = append(out, b)
		}
	}
	return out, nil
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
