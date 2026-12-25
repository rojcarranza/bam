package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/config"
	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
	"github.com/stretchr/testify/require"
)

// Intent: a train that cannot reach Bamboo is never recorded failed for that
// alone. It keeps asking for 10 minutes and then ends interrupted
// (issue #333; run-sets design §4.2).

// cable stands between bam and Bamboo and can be pulled for a while.
type cable struct {
	*fake.Provider
	clock Clock
	// Each cuts one kind of call, from the first such call on, for as long
	// as it lasts.
	gets, triggers, restarts outageFor
	// loseTrigger and loseRestart let the write reach Bamboo and lose its answer.
	loseTrigger, loseRestart bool
	// unrestarted, when set, is how its build reads until a restart is taken.
	unrestarted provider.Build
	// lastsAfter is how long the reads stay cut once a restart is taken.
	lastsAfter time.Duration
}

type outageFor struct {
	lasts time.Duration
	from  time.Time
}

func (o *outageFor) down(now time.Time) bool {
	if o.lasts == 0 {
		return false
	}
	if o.from.IsZero() {
		o.from = now
	}
	return now.Sub(o.from) < o.lasts
}

var (
	unreachable = errs.Bamboof("cannot reach bamboo.example.com")
	notSentErr  = errs.Bamboof("cannot reach bamboo.example.com").Wrap(provider.ErrNotSent)
	noAnswerErr = errs.Bamboof("cannot reach bamboo.example.com").Wrap(provider.ErrNoAnswer)
)

func (c *cable) GetBuild(ctx context.Context, key string) (provider.Build, error) {
	if c.gets.down(c.clock.Now()) {
		return provider.Build{}, unreachable
	}
	if key == c.unrestarted.Key && len(c.Restarted) == 0 {
		return c.unrestarted, nil
	}
	return c.Provider.GetBuild(ctx, key)
}

func (c *cable) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	if c.triggers.down(c.clock.Now()) {
		return provider.Build{}, notSentErr
	}
	b, err := c.Provider.Trigger(ctx, req)
	if c.loseTrigger {
		c.loseTrigger = false
		return provider.Build{}, noAnswerErr
	}
	return b, err
}

func (c *cable) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	if c.restarts.down(c.clock.Now()) {
		return provider.Build{}, notSentErr
	}
	b, err := c.Provider.RestartBuild(ctx, key)
	if c.loseRestart {
		c.loseRestart = false
		return provider.Build{}, noAnswerErr
	}
	return b, err
}

func goodTrain() *fake.Provider {
	return trainBamboo(map[string]provider.State{"PROJ-BUILD": provider.StateSuccess, "PROJ-PROV12": provider.StateSuccess})
}

func cabled(t *testing.T, fp *fake.Provider) (*Service, *cable) {
	t.Helper()
	svc := setService(t, fp)
	c := &cable{Provider: fp, clock: svc.Clock}
	svc.P = c
	return svc, c
}

// requireInterrupted checks that the set ended interrupted after keeping on
// for 10 minutes, saying why and how to go on.
func requireInterrupted(t *testing.T, svc *Service, id string, evs []SetEvent, start time.Time) SetRecord {
	t.Helper()
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	require.Equal(t, SetInterrupted, rec.Status)
	last := evs[len(evs)-1]
	require.Equal(t, SetError, last.Type)
	var e *errs.Error
	require.ErrorAs(t, last.Err, &e)
	require.Equal(t, errs.KindBamboo, e.Kind)
	require.Equal(t, "bam set resume "+id, e.Try)
	waited := svc.Clock.Now().Sub(start)
	require.GreaterOrEqual(t, waited, 10*time.Minute)
	require.Less(t, waited, 11*time.Minute)
	for _, st := range rec.Stages {
		for _, r := range st.Runs {
			require.Empty(t, r.Error, "no run is recorded failed")
		}
	}
	return rec
}

func resumeAll(t *testing.T, svc *Service, id string, o SetOptions) SetRecord {
	t.Helper()
	ch, err := svc.ResumeSet(context.Background(), id, o, SetLockOptions{})
	require.NoError(t, err)
	drain(ch)
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	return rec
}

func TestTrainOutlivesAnOutageShorterThanTenMinutes(t *testing.T) {
	for _, lasts := range []time.Duration{4 * time.Second, 9 * time.Minute} {
		t.Run(lasts.String(), func(t *testing.T) {
			fp := goodTrain()
			svc, c := cabled(t, fp)
			c.gets.lasts = lasts
			id, _ := runSet(t, svc)
			rec, err := svc.Sets.Load(id)
			require.NoError(t, err)
			require.Equal(t, SetSuccessful, rec.Status)
			require.Equal(t, 1, triggers(fp, "PROJ-BUILD"))
			require.Equal(t, 1, triggers(fp, "PROJ-PROV12"))
		})
	}
}

// The 10 minutes are of one outage: an answer in between starts them over.
func TestTrainCountsEachOutageOnItsOwn(t *testing.T) {
	clock := newClock()
	sess := pollSession{phase: pollLive, clock: clock}
	require.True(t, sess.fail(unreachable))
	clock.After(6 * time.Minute)
	require.True(t, sess.fail(unreachable))
	sess.ok()
	require.True(t, sess.fail(unreachable))
	clock.After(6 * time.Minute)
	require.True(t, sess.fail(unreachable), "12 minutes, but two outages")
	clock.After(5 * time.Minute)
	require.False(t, sess.fail(unreachable))
}

func TestTrainIsInterruptedWhenBambooStaysOutOfReach(t *testing.T) {
	fp := goodTrain()
	svc, c := cabled(t, fp)
	c.gets.lasts = time.Hour
	start := svc.Clock.Now()
	id, evs := runSet(t, svc)
	rec := requireInterrupted(t, svc, id, evs, start)
	require.Empty(t, rec.Stages[0].Runs[0].State)
	require.Equal(t, 0, triggers(fp, "PROJ-PROV12"))

	svc.P = fp
	require.Equal(t, SetSuccessful, resumeAll(t, svc, id, SetOptions{}).Status)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"))
}

func TestTrainSendsATriggerAgainOnlyWhenItNeverLeft(t *testing.T) {
	fp := goodTrain()
	svc, c := cabled(t, fp)
	c.triggers.lasts = time.Minute
	id, _ := runSet(t, svc)
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	require.Equal(t, SetSuccessful, rec.Status)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"))
}

func TestTrainIsInterruptedWhenATriggerCannotBeSent(t *testing.T) {
	fp := goodTrain()
	svc, c := cabled(t, fp)
	c.triggers.lasts = time.Hour
	start := svc.Clock.Now()
	id, evs := runSet(t, svc)
	rec := requireInterrupted(t, svc, id, evs, start)
	require.Nil(t, rec.Stages[0].Runs[0].TriggerSent, "nothing was sent, so resume has nothing to ask about")

	svc.P = fp
	require.Equal(t, SetSuccessful, resumeAll(t, svc, id, SetOptions{}).Status)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"))
}

// The replay of BAM's run-sets rule "a run of a train starts one build": the
// answer to a trigger is lost without any interrupt.
func TestTrainDoesNotRecordALostTriggerAnswerAsAFailedTrigger(t *testing.T) {
	fp := goodTrain()
	svc, c := cabled(t, fp)
	c.loseTrigger = true
	id, evs := runSet(t, svc)
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	require.Equal(t, SetInterrupted, rec.Status)
	run := rec.Stages[0].Runs[0]
	require.Empty(t, run.Error)
	require.NotNil(t, run.TriggerSent)
	last := evs[len(evs)-1]
	require.Equal(t, SetError, last.Type)
	require.ErrorContains(t, last.Err, "PROJ-BUILD may be building")

	_, err = svc.RerunSet(context.Background(), id, SetOptions{}, SetLockOptions{})
	require.Error(t, err, "rerun --failed has nothing to start again")

	fp.History["PROJ-BUILD"] = []provider.Build{{Key: "PROJ-BUILD-1", State: provider.StateRunning, QueuedAt: svc.Clock.Now()}}
	_, err = svc.ResumeSet(context.Background(), id, SetOptions{}, SetLockOptions{})
	var asked *UnansweredError
	require.ErrorAs(t, err, &asked)
	require.Equal(t, SetSuccessful, resumeAll(t, svc, id, SetOptions{Build: "PROJ-BUILD-1"}).Status)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"))
}

func TestTrainEndsAtOnceOnWhatAskingAgainCannotFix(t *testing.T) {
	for name, fail := range map[string]error{
		"refused token": errs.Authf("401 from bamboo.example.com"),
		"missing build": errs.Bamboof("build PROJ-BUILD-1 not found").Wrap(errs.ErrNotFound),
	} {
		t.Run(name, func(t *testing.T) {
			fp := goodTrain()
			fp.GetErrs = map[string][]error{"PROJ-BUILD-1": {fail}}
			svc := setService(t, fp)
			start := svc.Clock.Now()
			id, _ := runSet(t, svc)
			rec, err := svc.Sets.Load(id)
			require.NoError(t, err)
			require.Equal(t, SetFailed, rec.Status)
			require.NotEmpty(t, rec.Stages[0].Runs[0].Error)
			require.Less(t, svc.Clock.Now().Sub(start), time.Minute)
		})
	}
}

// dueClock holds back the timer of the given length until the clock, moved by
// every other wait, gets there.
type dueClock struct {
	*fakeClock
	held time.Duration
	at   time.Time
	fire chan time.Time
}

func (c *dueClock) After(d time.Duration) <-chan time.Time {
	if d == c.held {
		c.at = c.Now().Add(d)
		return c.fire
	}
	ch := c.fakeClock.After(d)
	if now := c.Now(); !c.at.IsZero() && !now.Before(c.at) {
		c.at = time.Time{}
		c.fire <- now
	}
	return ch
}

func TestTrainPresetTimeoutFailsItsRunWhileBambooIsOutOfReach(t *testing.T) {
	fp := goodTrain()
	svc, c := cabled(t, fp)
	c.gets.lasts = time.Hour
	clock := &dueClock{fakeClock: newClock(), held: time.Minute, fire: make(chan time.Time, 1)}
	svc.Clock, c.clock = clock, clock
	target := svc.Config().Project.Targets["publish-specs"]
	target.Timeout = config.Duration(time.Minute)
	svc.Config().Project.Targets["publish-specs"] = target
	id, _ := runSet(t, svc)
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	require.Equal(t, SetFailed, rec.Status)
	require.Contains(t, rec.Stages[0].Runs[0].Error, "publish-specs timed out after 1m0s")
}

// failedTrain is a record whose first build failed, and a Bamboo on which a
// restart of it succeeds.
func failedTrain(t *testing.T) (*Service, *cable, *fake.Provider, SetRecord) {
	t.Helper()
	fp := trainBamboo(map[string]provider.State{"PROJ-PROV12": provider.StateSuccess})
	old, end := time.Date(2026, 9, 12, 11, 0, 0, 0, time.UTC), time.Date(2026, 9, 12, 12, 30, 0, 0, time.UTC)
	failed := provider.Build{Key: "PROJ-BUILD-1", State: provider.StateFailed, FinishedAt: old}
	fp.Sequences["PROJ-BUILD-1"] = []provider.Build{
		{Key: "PROJ-BUILD-1", State: provider.StateRunning},
		{Key: "PROJ-BUILD-1", State: provider.StateSuccess, FinishedAt: end}}
	svc, c := cabled(t, fp)
	c.unrestarted = failed
	svc.Getenv = func(string) string { return "x" }
	stages := twoStages("PROJ-BUILD-1")
	stages[0].Runs[0].State = provider.StateFailed
	rec := saveRecord(t, svc, SetRecord{Status: SetFailed, Stages: stages})
	return svc, c, fp, rec
}

func rerun(t *testing.T, svc *Service, id string) (SetRecord, []SetEvent) {
	t.Helper()
	ch, err := svc.RerunSet(context.Background(), id, SetOptions{}, SetLockOptions{})
	require.NoError(t, err)
	evs := drain(ch)
	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	return rec, evs
}

func TestTrainRestartsOnceAcrossAnOutage(t *testing.T) {
	svc, c, fp, rec := failedTrain(t)
	c.restarts.lasts = time.Minute
	got, _ := rerun(t, svc, rec.ID)
	require.Equal(t, SetSuccessful, got.Status)
	require.Equal(t, []string{"PROJ-BUILD-1"}, fp.Restarted)
	require.Equal(t, 1, got.Stages[0].Runs[0].Reruns)
}

func TestTrainKeepsARestartDueWhenItCannotBeSent(t *testing.T) {
	for name, pull := range map[string]func(*cable){
		"reading the build": func(c *cable) { c.gets.lasts = time.Hour },
		"sending":           func(c *cable) { c.restarts.lasts = time.Hour },
	} {
		t.Run(name, func(t *testing.T) {
			svc, c, fp, rec := failedTrain(t)
			pull(c)
			start := svc.Clock.Now()
			_, evs := rerun(t, svc, rec.ID)
			got := requireInterrupted(t, svc, rec.ID, evs, start)
			require.True(t, got.Stages[0].Runs[0].Restart)
			require.Zero(t, got.Stages[0].Runs[0].Reruns)
			require.Empty(t, fp.Restarted)

			c.gets.lasts, c.restarts.lasts = 0, 0
			require.Equal(t, SetSuccessful, resumeAll(t, svc, rec.ID, SetOptions{}).Status)
			require.Equal(t, []string{"PROJ-BUILD-1"}, fp.Restarted)
		})
	}
}

func TestTrainCountsARestartWhoseAnswerWasLost(t *testing.T) {
	svc, c, fp, rec := failedTrain(t)
	c.loseRestart = true
	got, evs := rerun(t, svc, rec.ID)
	require.Equal(t, SetInterrupted, got.Status)
	require.Empty(t, got.Stages[0].Runs[0].Error)
	require.Equal(t, 1, got.Stages[0].Runs[0].Reruns)
	require.ErrorContains(t, evs[len(evs)-1].Err, "PROJ-BUILD-1")

	require.Equal(t, SetSuccessful, resumeAll(t, svc, rec.ID, SetOptions{}).Status)
	require.Equal(t, []string{"PROJ-BUILD-1"}, fp.Restarted)
}

// afterRestart pulls the cable once the restart has been taken.
type afterRestart struct{ *cable }

func (a afterRestart) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	b, err := a.cable.RestartBuild(ctx, key)
	a.gets.lasts = a.lastsAfter
	return b, err
}

func TestTrainWaitsOutAnOutageAfterARestartWasTaken(t *testing.T) {
	for _, lasts := range []time.Duration{time.Minute, time.Hour} {
		t.Run(fmt.Sprint(lasts), func(t *testing.T) {
			svc, c, fp, rec := failedTrain(t)
			c.lastsAfter = lasts
			svc.P = afterRestart{c}
			start := svc.Clock.Now()
			got, evs := rerun(t, svc, rec.ID)
			require.Equal(t, []string{"PROJ-BUILD-1"}, fp.Restarted)
			require.Equal(t, 1, got.Stages[0].Runs[0].Reruns)
			if lasts < 10*time.Minute {
				require.Equal(t, SetSuccessful, got.Status)
				return
			}
			requireInterrupted(t, svc, rec.ID, evs, start)
		})
	}
}
