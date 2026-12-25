package app

import (
	"context"
	"errors"
	"os"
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
	return fp, svc, id
}

func TestResumeAfterAKilledBamAsksWhichBuildIsTheRuns(t *testing.T) {
	fp, svc, id := killedAfterTheTrigger(t)

	_, err := svc.ResumeSet(context.Background(), id, SetOptions{}, SetLockOptions{})
	var ask *UnansweredError
	require.ErrorAs(t, err, &ask)
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	require.Len(t, ask.Runs, 1)
	require.Equal(t, "publish-specs", ask.Runs[0].Name)
	require.Equal(t, "PROJ-BUILD-1", ask.Runs[0].Builds[0].Key)
	require.Contains(t, errTry(err), "--build publish-specs=PROJ-BUILD-1")
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "nothing is started while it is unknown")

	for name, choice := range map[string]map[string]string{
		"another plan's build":   {"publish-specs": "PROJ-PROV12-1"},
		"a run with no question": {"publish-specs": "PROJ-BUILD-1", "provision-lab": NewBuild},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.ResumeSet(context.Background(), id, SetOptions{Builds: choice}, SetLockOptions{})
			require.Equal(t, errs.KindUsage, errs.KindOf(err))
			require.False(t, errors.As(err, &ask))
		})
	}

	evs := resume(t, svc, id, SetOptions{Builds: map[string]string{"publish-specs": "PROJ-BUILD-1"}})
	require.Equal(t, provider.StateSuccess, evs[len(evs)-1].State)
	require.Equal(t, 1, triggers(fp, "PROJ-BUILD"), "PROJ-BUILD was started once")
}

func TestResumeStartsAnotherBuildWhenAskedTo(t *testing.T) {
	fp, svc, id := killedAfterTheTrigger(t)
	resume(t, svc, id, SetOptions{Builds: map[string]string{"publish-specs": NewBuild}})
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

func TestOneRerunRestartsABuildOnceThoughInterrupted(t *testing.T) {
	for name, answered := range map[string]bool{"answered in time": true, "never answered": false} {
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
			if !answered {
				bamboo.cutOff = clock.runOut
			}
			svc.P = bamboo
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
