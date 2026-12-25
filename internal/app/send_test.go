package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
)

// The rules under test: a run of a train starts one build and one rerun
// restarts it once, whatever interrupts bam (docs/models/README.md).

// graceClock is a fakeClock whose grace for a sent request runs out only when
// the test says so.
type graceClock struct {
	*fakeClock
	once  sync.Once
	grace chan time.Time
}

func holdGrace(svc *Service) *graceClock {
	c := &graceClock{fakeClock: newClock(), grace: make(chan time.Time)}
	svc.Clock = c
	return c
}

func (c *graceClock) After(d time.Duration) <-chan time.Time {
	if d == sendGrace {
		return c.grace
	}
	return c.fakeClock.After(d)
}

func (c *graceClock) runOut() { c.once.Do(func() { close(c.grace) }) }

// stopped is Ctrl-C while Bamboo answers: it queues the build, the interrupt
// arrives, and the answer comes back only if the request is still wanted, as
// net/http does. cutOff, when set, runs in place of an answer in time.
type stopped struct {
	*fake.Provider
	cancel context.CancelFunc
	cutOff func()
}

func (s *stopped) answer(ctx context.Context, b provider.Build, err error) (provider.Build, error) {
	s.cancel()
	if s.cutOff != nil {
		s.cutOff()
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return provider.Build{}, ctx.Err()
	}
	return b, err
}

func (s *stopped) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	b, err := s.Provider.Trigger(ctx, req)
	return s.answer(ctx, b, err)
}

func (s *stopped) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	b, err := s.Provider.RestartBuild(ctx, key)
	return s.answer(ctx, b, err)
}

func triggers(p *fake.Provider, plan string) int {
	n := 0
	for _, r := range p.Triggered {
		if r.PlanKey == plan {
			n++
		}
	}
	return n
}

// release is a train whose two builds succeed, and its plan.
func release(t *testing.T) (*fake.Provider, *Service, SetPlan) {
	t.Helper()
	fp := trainBamboo(map[string]provider.State{"PROJ-BUILD": provider.StateSuccess, "PROJ-PROV12": provider.StateSuccess})
	svc := setService(t, fp)
	svc.Getenv = func(string) string { return "x" }
	p, err := svc.PlanSet(context.Background(), "release", SetOptions{})
	require.NoError(t, err)
	return fp, svc, p
}

func resume(t *testing.T, svc *Service, id string, o SetOptions) []SetEvent {
	t.Helper()
	ch, err := svc.ResumeSet(context.Background(), id, o, SetLockOptions{})
	require.NoError(t, err)
	return drain(ch)
}

func TestStopWhileATriggerIsAnsweredKeepsTheBuild(t *testing.T) {
	fp, svc, p := release(t)
	holdGrace(svc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &InFlight{}
	ctx = WithInFlight(ctx, f)
	svc.P = &stopped{Provider: fp, cancel: cancel}

	id, ch, err := svc.RunSet(ctx, p, SetLockOptions{})
	require.NoError(t, err)
	evs := drain(ch)

	rec, err := svc.Sets.Load(id)
	require.NoError(t, err)
	require.Equal(t, SetInterrupted, rec.Status)
	require.Equal(t, "PROJ-BUILD-1", rec.Stages[0].Runs[0].BuildKey)
	require.Nil(t, rec.Stages[0].Runs[0].TriggerSent)
	require.Contains(t, kinds(evs), "run_triggered:0:publish-specs", "the key is told to the user")
	require.Equal(t, []string{"PROJ-BUILD-1 was queued"}, f.Late())
	f.Wait()
	require.False(t, f.Busy())

	svc.P = fp
	resume(t, svc, id, SetOptions{})
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "PROJ-BUILD was started once")
}

func TestAnInterruptedTriggerStopsBeingWaitedFor(t *testing.T) {
	for name, stop := range map[string]func(*graceClock, chan struct{}){
		"after ten seconds":       func(c *graceClock, _ chan struct{}) { c.runOut() },
		"at the second interrupt": func(_ *graceClock, now chan struct{}) { close(now) },
	} {
		t.Run(name, func(t *testing.T) {
			fp, svc, p := release(t)
			clock := holdGrace(svc)
			now := make(chan struct{})
			ctx, cancel := context.WithCancel(WithStopNow(context.Background(), now))
			defer cancel()
			svc.P = &stopped{Provider: fp, cancel: cancel, cutOff: func() { stop(clock, now) }}

			id, ch, err := svc.RunSet(ctx, p, SetLockOptions{})
			require.NoError(t, err)
			drain(ch)

			rec, err := svc.Sets.Load(id)
			require.NoError(t, err)
			require.Equal(t, SetInterrupted, rec.Status)
			require.Empty(t, rec.Stages[0].Runs[0].BuildKey)
			require.NotNil(t, rec.Stages[0].Runs[0].TriggerSent, "resume knows to look for the build")
		})
	}
}

func TestStopWhileBamRunIsAnswered(t *testing.T) {
	t.Run("the build is returned", func(t *testing.T) {
		fp := trainBamboo(map[string]provider.State{"PROJ-BUILD": provider.StateSuccess})
		svc := setService(t, fp)
		holdGrace(svc)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.P = &stopped{Provider: fp, cancel: cancel}
		b, err := svc.Run(ctx, PlanRef{PlanKey: "PROJ-BUILD"}, VarSet{})
		require.NoError(t, err)
		require.Equal(t, "PROJ-BUILD-1", b.Key)
	})
	t.Run("no answer says the build may be running", func(t *testing.T) {
		fp := fakeBamboo()
		svc := setService(t, fp)
		clock := holdGrace(svc)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		svc.P = &stopped{Provider: fp, cancel: cancel, cutOff: clock.runOut}
		_, err := svc.Run(ctx, PlanRef{PlanKey: "PROJ-BUILD"}, VarSet{})
		var unanswered *NoAnswerError
		require.ErrorAs(t, err, &unanswered)
		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, "bam build list PROJ-BUILD", unanswered.Try)
	})
	t.Run("an interrupt before it sends nothing", func(t *testing.T) {
		fp := fakeBamboo()
		svc := setService(t, fp)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := svc.Run(ctx, PlanRef{PlanKey: "PROJ-BUILD"}, VarSet{})
		require.ErrorIs(t, err, context.Canceled)
		require.Empty(t, fp.Triggered)
	})
}

// queued is a Bamboo whose plan lists the builds it was asked to start, and
// which copies the train's record as it stood before the answer: what a power
// loss or a killed bam leaves behind.
type queued struct {
	*fake.Provider
	svc  *Service
	at   time.Time
	left map[string][]byte
}

func (q *queued) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	b, err := q.Provider.Trigger(ctx, req)
	if q.left == nil {
		q.left = map[string][]byte{}
		recs, lerr := q.svc.Sets.all()
		if lerr != nil {
			return b, lerr
		}
		for _, r := range recs {
			path := q.svc.Sets.path(r.ID)
			if q.left[path], lerr = os.ReadFile(path); lerr != nil {
				return b, lerr
			}
		}
		q.History = map[string][]provider.Build{req.PlanKey: {{Key: b.Key, PlanKey: req.PlanKey, State: provider.StateQueued, QueuedAt: q.at}}}
	}
	return b, err
}

// killedAfterTheTrigger runs the train and puts its record back to what a bam
// killed before the first answer leaves.
func killedAfterTheTrigger(t *testing.T) (*fake.Provider, *Service, string) {
	t.Helper()
	fp, svc, p := release(t)
	q := &queued{Provider: fp, svc: svc, at: svc.Clock.Now()}
	svc.P = q
	id, ch, err := svc.RunSet(context.Background(), p, SetLockOptions{})
	require.NoError(t, err)
	drain(ch)
	for path, data := range q.left {
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	// The first stage's build only; the rest of that run never happened.
	fp.Triggered = fp.Triggered[:1]
	svc.P = fp
	fp.ListsNoQueueTime = true
	for i := range fp.Sequences["PROJ-BUILD-1"] {
		fp.Sequences["PROJ-BUILD-1"][i].QueuedAt = q.at // reading a build reports it
	}
	return fp, svc, id
}

func TestResumeAfterAKilledBamAsksWhichBuildIsTheRuns(t *testing.T) {
	fp, svc, id := killedAfterTheTrigger(t)

	_, err := svc.ResumeSet(context.Background(), id, SetOptions{}, SetLockOptions{})
	var ask *UnansweredError
	require.ErrorAs(t, err, &ask)
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	require.Equal(t, "publish-specs", ask.Run.Name)
	require.Equal(t, "PROJ-BUILD-1", ask.Run.Builds[0].Key)
	require.Contains(t, errTry(err), "--build PROJ-BUILD-1 to watch")
	require.Contains(t, errTry(err), "bam sent it "+newClock().now.Local().Format("Jan 2 15:04:05"))
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "nothing is started while it is unknown")

	_, err = svc.ResumeSet(context.Background(), id, SetOptions{Build: "PROJ-PROV12-1"}, SetLockOptions{})
	require.Equal(t, errs.KindUsage, errs.KindOf(err), "another plan's build")
	require.False(t, errors.As(err, &ask))

	evs := resume(t, svc, id, SetOptions{Build: "PROJ-BUILD-1"})
	require.Equal(t, provider.StateSuccess, evs[len(evs)-1].State)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "PROJ-BUILD was started once")
}

func TestResumeRefusesABuildNoRunWaitsFor(t *testing.T) {
	_, svc, _ := release(t)
	rec := saveRecord(t, svc, SetRecord{Stages: twoStages("PROJ-BUILD-1")})
	_, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{Build: NewBuild}, SetLockOptions{})
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	require.Contains(t, errTry(err), "leave out --build")
}

// A save that failed can leave a second run unanswered: the first answer is
// kept, and the next resume asks about the other.
func TestResumeAsksAboutASecondUnansweredRunNext(t *testing.T) {
	fp, svc, _ := release(t)
	sent := newClock().now
	stages := twoStages("")
	stages[0].Runs[0].TriggerSent, stages[1].Runs[0].TriggerSent = &sent, &sent
	rec := saveRecord(t, svc, SetRecord{Stages: stages})
	fp.History = map[string][]provider.Build{
		"PROJ-BUILD":  {{Key: "PROJ-BUILD-9", PlanKey: "PROJ-BUILD", State: provider.StateSuccess, QueuedAt: sent}},
		"PROJ-PROV12": {{Key: "PROJ-PROV12-9", PlanKey: "PROJ-PROV12", State: provider.StateSuccess, QueuedAt: sent}},
	}

	_, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{Build: "PROJ-BUILD-9"}, SetLockOptions{})
	var ask *UnansweredError
	require.ErrorAs(t, err, &ask)
	require.Equal(t, "PROJ-PROV12-9", ask.Run.Builds[0].Key)
	got, err := svc.Sets.Load(rec.ID)
	require.NoError(t, err)
	require.Equal(t, "PROJ-BUILD-9", got.Stages[0].Runs[0].BuildKey)
}

// A busy plan has queued many builds since the run's own, which is the one
// nearest the time the trigger went out.
func TestResumeLooksBackToTheTimeTheTriggerWasSent(t *testing.T) {
	fp, svc, _ := release(t)
	sent := newClock().now
	stages := twoStages("")
	stages[0].Runs[0].TriggerSent = &sent
	rec := saveRecord(t, svc, SetRecord{Stages: stages})
	var history []provider.Build
	for n := 160; n > 100; n-- {
		history = append(history, provider.Build{Key: fmt.Sprintf("PROJ-BUILD-%d", n), PlanKey: "PROJ-BUILD",
			State: provider.StateQueued, QueuedAt: sent.Add(time.Duration(n-101) * time.Minute)})
	}
	history = append(history, provider.Build{Key: "PROJ-BUILD-100", PlanKey: "PROJ-BUILD", State: provider.StateSuccess, QueuedAt: sent.Add(-time.Hour)})
	fp.History = map[string][]provider.Build{"PROJ-BUILD": history}
	fp.ListsNoQueueTime = true

	_, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{}, SetLockOptions{})
	var ask *UnansweredError
	require.ErrorAs(t, err, &ask)
	require.Len(t, ask.Run.Builds, 60)
	require.Equal(t, "PROJ-BUILD-101", ask.Run.Builds[ask.Run.Nearest()].Key)
	require.Contains(t, errTry(err), "--build PROJ-BUILD-101 to watch")
	require.Empty(t, fp.Triggered)
}

func TestResumeStartsAnotherBuildWhenAskedTo(t *testing.T) {
	fp, svc, id := killedAfterTheTrigger(t)
	resume(t, svc, id, SetOptions{Build: NewBuild})
	require.Equal(t, 2, triggers(fp, "PROJ-BUILD"))
}

// Which of a plan's builds could be the one a killed bam started.
func TestResumeAsksOnlyAboutBuildsThatCouldBeTheRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		build provider.Build
		held  bool // another set run already has it
		asks  bool
	}{
		"queued after the trigger was sent":  {build: provider.Build{QueuedAt: newClock().now.Add(time.Minute)}, asks: true},
		"behind by Bamboo's slow clock":      {build: provider.Build{QueuedAt: newClock().now.Add(-4 * time.Minute)}, asks: true},
		"queued with no time yet":            {build: provider.Build{}, asks: true},
		"queued an hour before":              {build: provider.Build{QueuedAt: newClock().now.Add(-time.Hour)}},
		"started an hour before":             {build: provider.Build{StartedAt: newClock().now.Add(-time.Hour)}},
		"recorded by another run of the set": {build: provider.Build{QueuedAt: newClock().now}, held: true},
	} {
		t.Run(name, func(t *testing.T) {
			fp, svc, _ := release(t)
			tc.build.Key, tc.build.PlanKey, tc.build.State = "PROJ-BUILD-9", "PROJ-BUILD", provider.StateQueued
			fp.History = map[string][]provider.Build{"PROJ-BUILD": {tc.build}}
			if tc.held {
				saveRecord(t, svc, SetRecord{Status: SetSuccessful, Stages: twoStages("PROJ-BUILD-9")})
				svc.Clock.After(time.Second) // so the two records have their own ids
			}
			fp.ListsNoQueueTime = true
			sent := newClock().now
			stages := twoStages("")
			stages[0].Runs[0].TriggerSent = &sent
			rec := saveRecord(t, svc, SetRecord{Stages: stages})

			ch, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{}, SetLockOptions{})
			if tc.asks {
				var ask *UnansweredError
				require.ErrorAs(t, err, &ask)
				require.Empty(t, fp.Triggered)
				return
			}
			require.NoError(t, err)
			drain(ch)
			require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "nothing could be it, so it is started")
		})
	}
}

// lateLock runs a hook the first time a plan is resolved: the window between
// reading the record and taking the lock.
type lateLock struct {
	*fake.Provider
	hook func()
}

func (l *lateLock) ListVariables(ctx context.Context, plan string) ([]provider.Variable, error) {
	if h := l.hook; h != nil {
		l.hook = nil
		h()
	}
	return l.Provider.ListVariables(ctx, plan)
}

func TestResumeRefusesARecordAnotherBamChanged(t *testing.T) {
	fp, svc, _ := release(t)
	rec := saveRecord(t, svc, SetRecord{Stages: twoStages("PROJ-BUILD-1")})
	// The other terminal, on the same Bamboo and the same files.
	other := setService(t, fp)
	other.Sets, other.Getenv, other.Clock = svc.Sets, svc.Getenv, svc.Clock
	svc.P = &lateLock{Provider: fp, hook: func() { resume(t, other, rec.ID, SetOptions{}) }}

	_, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{}, SetLockOptions{})
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	require.Contains(t, errTry(err), "bam set status "+rec.ID)
	require.Equal(t, 1, triggers(fp, "PROJ-PROV12"), "PROJ-PROV12 was started once")
}

// readsCtx is a Bamboo whose reads fail once the caller has given up, as
// net/http's do.
type readsCtx struct{ stopped }

func (r *readsCtx) GetBuild(ctx context.Context, key string) (provider.Build, error) {
	if err := ctx.Err(); err != nil {
		return provider.Build{}, err
	}
	return r.Provider.GetBuild(ctx, key)
}

// brokeInGrace is Ctrl-C while a restart is out, then a connection that
// breaks before the grace for its answer is over.
type brokeInGrace struct{ stopped }

func (b *brokeInGrace) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	_, _ = b.Provider.RestartBuild(ctx, key)
	b.cancel()
	return provider.Build{}, noAnswerErr
}

func TestOneRerunRestartsABuildOnceThoughInterrupted(t *testing.T) {
	for _, name := range []string{"answered in time", "never answered", "connection broke in the grace"} {
		t.Run(name, func(t *testing.T) {
			fp := trainBamboo(nil)
			restartable(fp, "PROJ-PROV12-1", provider.StateFailed)
			svc := setService(t, fp)
			svc.Getenv = func(string) string { return "x" }
			clock := holdGrace(svc)
			rec := saveRecord(t, svc, SetRecord{Status: SetFailed, Stages: failedRecord()})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			bamboo := &readsCtx{stopped{Provider: fp, cancel: cancel}}
			if name == "never answered" {
				bamboo.cutOff = clock.runOut
			}
			svc.P = bamboo
			if name == "connection broke in the grace" {
				svc.P = &brokeInGrace{stopped{Provider: fp, cancel: cancel}}
			}
			ch, err := svc.RerunSet(ctx, rec.ID, SetOptions{}, SetLockOptions{})
			require.NoError(t, err)
			drain(ch)

			// The restarted build fails again before anybody resumes.
			fp.Sequences["PROJ-PROV12-1"] = []provider.Build{{Key: "PROJ-PROV12-1", State: provider.StateFailed}}
			svc.P = fp
			resume(t, svc, rec.ID, SetOptions{})
			require.Len(t, fp.Restarted, 1)
		})
	}
}

// unsentRestart is a restart still behind its server version read when the
// grace runs out, which the provider then does not send.
type unsentRestart struct{ stopped }

func (u *unsentRestart) RestartBuild(ctx context.Context, _ string) (provider.Build, error) {
	u.cancel()
	u.cutOff()
	<-ctx.Done()
	return provider.Build{}, fmt.Errorf("%w: %w", provider.ErrNotSent, ctx.Err())
}

func TestARestartNeverSentIsNotCounted(t *testing.T) {
	fp := trainBamboo(nil)
	restartable(fp, "PROJ-PROV12-1", provider.StateFailed)
	svc := setService(t, fp)
	clock := holdGrace(svc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.P = &unsentRestart{stopped{Provider: fp, cancel: cancel, cutOff: clock.runOut}}

	_, restarted, err := svc.Restart(ctx, "PROJ-PROV12-1")
	require.False(t, restarted)
	var unanswered *NoAnswerError
	require.False(t, errors.As(err, &unanswered), "it was not sent")
	require.ErrorIs(t, err, context.Canceled)
}

// Bamboo lists a queued build with no time and another with only when it
// started; reading each tells which was queued when the trigger went out.
func TestResumeSuggestsByQueueTimeNotStartTime(t *testing.T) {
	sent := newClock().now
	// The run's own build waited for an agent; another, queued well after,
	// started at once.
	listed := []provider.Build{
		{Key: "PROJ-BUILD-9", PlanKey: "PROJ-BUILD", State: provider.StateRunning, StartedAt: sent.Add(3 * time.Minute)},
		{Key: "PROJ-BUILD-8", PlanKey: "PROJ-BUILD", State: provider.StateQueued},
	}
	for name, tc := range map[string]struct {
		queued9, queued8 time.Time // as reading each build reports it
		suggest          string
		builds           int // that may be the run's
	}{
		"both read with a queue time": {queued9: sent.Add(time.Minute), queued8: sent.Add(time.Second), suggest: "PROJ-BUILD-8", builds: 2},
		"one still with none":         {queued9: sent.Add(time.Minute), builds: 2},
		"one with only a start time":  {queued8: sent.Add(time.Hour), builds: 2},
		"one queued before it":        {queued9: sent.Add(time.Minute), queued8: sent.Add(-time.Hour), suggest: "PROJ-BUILD-9", builds: 1},
	} {
		t.Run(name, func(t *testing.T) {
			fp, svc, _ := release(t)
			full := slices.Clone(listed)
			full[0].QueuedAt, full[1].QueuedAt = tc.queued9, tc.queued8
			fp.History = map[string][]provider.Build{"PROJ-BUILD": listed}
			fp.Sequences["PROJ-BUILD-9"], fp.Sequences["PROJ-BUILD-8"] = full[:1], full[1:]
			stages := twoStages("")
			stages[0].Runs[0].TriggerSent = &sent
			rec := saveRecord(t, svc, SetRecord{Stages: stages})

			_, err := svc.ResumeSet(context.Background(), rec.ID, SetOptions{}, SetLockOptions{})
			var ask *UnansweredError
			require.ErrorAs(t, err, &ask)
			require.Len(t, ask.Run.Builds, tc.builds)
			require.NotContains(t, errTry(err)+err.Error(), "queued "+listed[0].StartedAt.Local().Format("Jan 2 15:04:05"),
				"a start time is never called a queue time")
			if tc.suggest == "" {
				require.Equal(t, -1, ask.Run.Nearest())
				require.Contains(t, errTry(err), "--build KEY to watch")
				return
			}
			require.Contains(t, errTry(err), "--build "+tc.suggest+" to watch")
		})
	}
}

// The run stops a build of the wrong commit, and says so, though Ctrl-C came
// while Bamboo answered the trigger.
func TestAnIgnoredRevisionIsStillStoppedAfterAnInterrupt(t *testing.T) {
	for name, tc := range map[string]struct {
		cut  bool // the wait runs out before the stop is answered
		says string
	}{
		"stopped":               {says: "PROJ-BUILD-1 was stopped"},
		"the stop not answered": {cut: true, says: "bam build cancel PROJ-BUILD-1"},
	} {
		t.Run(name, func(t *testing.T) {
			fp := trainBamboo(map[string]provider.State{"PROJ-BUILD": provider.StateSuccess})
			svc := setService(t, fp)
			clock := holdGrace(svc)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := &InFlight{}
			bamboo := &ignoresRevision{Provider: fp, cancel: cancel}
			if tc.cut {
				bamboo.cutOff = clock.runOut
			}
			svc.P = bamboo

			_, err := svc.Run(WithInFlight(ctx, f), PlanRef{PlanKey: "PROJ-BUILD", Revision: "abc1234"}, VarSet{})

			require.False(t, errors.Is(err, context.Canceled), "an interrupt is not printed, and this must be")
			require.Contains(t, errTry(err)+err.Error(), tc.says)
			require.Len(t, f.Late(), 1)
			require.Equal(t, []string{"PROJ-BUILD-1"}, bamboo.stops)
		})
	}
}

type ignoresRevision struct {
	*fake.Provider
	cancel context.CancelFunc
	cutOff func()
	stops  []string
}

func (i *ignoresRevision) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	i.cancel()
	b, err := i.Provider.Trigger(ctx, req)
	if err != nil {
		return b, err
	}
	return b, errs.Bamboof("Bamboo ignored the revision").Wrap(errs.ErrUnsupported)
}

func (i *ignoresRevision) StopBuild(ctx context.Context, key string) error {
	i.stops = append(i.stops, key)
	if i.cutOff != nil {
		i.cutOff()
		<-ctx.Done()
	}
	return ctx.Err()
}
