package app

import (
	"context"
	"errors"

	"github.com/rojcarranza/bam/internal/provider"
)

// startStep is what starting one run of a stage led to.
type startStep int

const (
	stepWatch      startStep = iota // the run has a build to watch
	stepEnded                       // the run ended without one: its trigger or restart failed
	stepStopped                     // the set was interrupted
	stepLost                        // bam cannot tell how the run went on; r.lost says why
	stepUnrecorded                  // the record could not be written; set_error is out
)

// start restarts or triggers run j of stage i as needed and returns the
// build key to watch.
func (r *setRun) start(ctx context.Context, i, j int) (string, startStep) {
	rec := &r.rec.Stages[i].Runs[j]
	key := rec.BuildKey
	if rec.Phase() == RunRestartDue {
		if step := r.restartRun(ctx, i, j); step != stepWatch {
			return "", step
		}
	}
	if key != "" {
		return key, stepWatch
	}
	return r.trigger(ctx, i, j)
}

// restartRun has Bamboo restart the recorded build of run j of stage i.
func (r *setRun) restartRun(ctx context.Context, i, j int) startStep {
	run, rec := r.p.Stages[i][j], &r.rec.Stages[i].Runs[j]
	if ctx.Err() != nil {
		return stepStopped
	}
	// Counted and saved first: bam never restarts a build it has not
	// recorded.
	rec.Reruns++
	rec.Restart = false
	if !r.save(ctx, i) {
		return stepUnrecorded
	}
	b, restarted, err := r.s.restart(ctx, rec.BuildKey, func(again func(error) bool, ask func() error) error {
		return r.s.keepAsking(ctx, again, ask)
	})
	if err != nil {
		if ctx.Err() != nil && restarted {
			// Bamboo took the restart before the interrupt: it stays counted
			// and the run is Started, so resume watches the restarted build.
			return stepStopped
		}
		var away *awayError
		gone := errors.As(err, &away)
		if ctx.Err() != nil || (gone && !restarted) {
			// Bamboo never took it: the restart stays due.
			rec.Reruns--
			rec.Restart = true
			_ = r.s.Sets.Save(r.rec)
		}
		switch {
		case ctx.Err() != nil:
			return stepStopped
		case gone:
			r.lost = r.outOfReach(away)
			return stepLost
		case errors.Is(err, provider.ErrNoAnswer):
			// It stays counted, so one rerun restarts the build at most once.
			r.lost = r.answerLost("restart of "+rec.BuildKey, rec.BuildKey+" may be running again", err)
			return stepLost
		}
		rec.State, rec.Error = provider.StateFailed, describeErr(err)
		if !r.save(ctx, i) {
			return stepUnrecorded
		}
		r.send(ctx, SetEvent{Type: SetRunDone, Stage: i, Target: run.Target, Run: run.Name, Build: provider.Build{Key: rec.BuildKey},
			State: provider.StateFailed, Err: err})
		return stepEnded
	}
	if restarted {
		r.send(ctx, SetEvent{Type: SetRunTriggered, Stage: i, Target: run.Target, Run: run.Name, Build: b, Rerun: rec.Reruns})
		return stepWatch
	}
	// Running or succeeded after all: nothing was restarted, so nothing
	// counts; the build is watched as it is.
	rec.Reruns--
	if !r.save(ctx, i) {
		return stepUnrecorded
	}
	return stepWatch
}

// trigger starts a new build for run j of stage i and records its key.
func (r *setRun) trigger(ctx context.Context, i, j int) (string, startStep) {
	run, rec := r.p.Stages[i][j], &r.rec.Stages[i].Runs[j]
	if ctx.Err() != nil {
		return "", stepStopped
	}
	var b provider.Build
	recorded := true
	err := r.s.keepAsking(ctx, notSent, func() (err error) {
		// Saved first: whatever stops bam from here on, resume knows to look
		// for the build before it starts another.
		sent := r.s.Clock.Now().UTC()
		rec.TriggerSent = &sent
		if recorded = r.save(ctx, i); !recorded {
			return nil
		}
		b, err = r.s.Run(ctx, run.Ref, run.Vars)
		if notSent(err) {
			rec.TriggerSent = nil
			_ = r.s.Sets.Save(r.rec)
		}
		return err
	})
	if !recorded {
		return "", stepUnrecorded
	}
	if err != nil {
		var away *awayError
		switch {
		case ctx.Err() != nil:
			return "", stepStopped // interrupted, not a failed trigger
		case errors.As(err, &away):
			r.lost = r.outOfReach(away)
			return "", stepLost
		case errors.Is(err, provider.ErrNoAnswer):
			// TriggerSent stays, so resume looks for the build before it
			// starts one.
			r.lost = r.answerLost("trigger of "+run.Ref.PlanKey, run.Ref.PlanKey+" may be building", err)
			return "", stepLost
		}
		rec.TriggerSent = nil
		rec.State, rec.Error = provider.StateFailed, describeErr(err)
		if !r.save(ctx, i) {
			return "", stepUnrecorded
		}
		r.send(ctx, SetEvent{Type: SetRunDone, Stage: i, Target: run.Target, Run: run.Name, State: provider.StateFailed, Err: err})
		return "", stepEnded
	}
	rec.BuildKey, rec.TriggerSent = b.Key, nil
	if !r.save(ctx, i) {
		return "", stepUnrecorded
	}
	r.send(ctx, SetEvent{Type: SetRunTriggered, Stage: i, Target: run.Target, Run: run.Name, Build: b})
	return b.Key, stepWatch
}
