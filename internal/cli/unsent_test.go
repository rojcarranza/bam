package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/bamboo"
)

// unansweredRecord is a train a killed bam left: the first run's trigger was
// sent and PROJ-BUILD shows one build since.
func unansweredRecord(t *testing.T, h *harness) string {
	t.Helper()
	sent := fixedNow.Add(-time.Minute)
	h.fake.History = map[string][]provider.Build{"PROJ-BUILD": {{Key: "PROJ-BUILD-1", PlanKey: "PROJ-BUILD", State: provider.StateRunning, QueuedAt: sent}}}
	h.fake.ListsNoQueueTime = true
	h.fake.Sequences["PROJ-BUILD-1"][0].QueuedAt = sent // reading a build reports it
	id := app.NewSetID("release", sent)
	require.NoError(t, (&app.SetStore{Dir: h.env.Paths.Sets}).Save(app.SetRecord{Version: 1, ID: id, Set: "release", Origin: workOrigin, Repo: h.root,
		StartedAt: sent, Status: app.SetInterrupted, VarNames: []string{},
		Stages: []app.StageRecord{
			{Runs: []app.RunRecord{{Target: "publish-specs", PlanKey: "PROJ-BUILD", TriggerSent: &sent}}},
			{Runs: []app.RunRecord{{Target: "provision-lab", PlanKey: "PROJ-PROV12"}}},
		}}))
	return id
}

func TestSetResumeWithoutATerminalNamesTheBuildsAndExits2(t *testing.T) {
	h := setHarness(t, provider.StateSuccess)
	id := unansweredRecord(t, h)

	require.Equal(t, 2, h.run("set", "resume", id))
	require.Contains(t, h.stderr.String(), "publish-specs may be PROJ-BUILD-1")
	require.Contains(t, h.stderr.String(), "--build PROJ-BUILD-1 to watch")
	require.Contains(t, h.stderr.String(), "--build new to start another")
	require.Empty(t, h.fake.Triggered)

	require.Equal(t, 0, h.run("set", "resume", id, "--build", "PROJ-BUILD-1"), h.stderr.String())
	require.Len(t, h.fake.Triggered, 1, "only the second stage is started")
	require.Equal(t, "PROJ-PROV12", h.fake.Triggered[0].PlanKey)
}

func TestSetResumeOnATerminalAsksWhichBuild(t *testing.T) {
	for name, tc := range map[string]struct {
		answer   string
		code     int
		triggers int
	}{
		"the listed build":  {answer: "1\n", triggers: 1},
		"another build":     {answer: "what\nn\n", triggers: 2},
		"Enter stops there": {answer: "\n", code: 2},
	} {
		t.Run(name, func(t *testing.T) {
			h := setHarness(t, provider.StateSuccess)
			id := unansweredRecord(t, h)
			h.tty, h.stdin = true, tc.answer
			require.Equal(t, tc.code, h.run("set", "resume", id), h.stderr.String())
			require.Contains(t, h.stderr.String(), "Which build is publish-specs?")
			require.Contains(t, h.stderr.String(), "(nearest the time sent)")
			require.Len(t, h.fake.Triggered, tc.triggers)
		})
	}
}

// interruptedBackend is Ctrl-C while Bamboo answers a trigger or a restart.
type interruptedBackend struct {
	fakeBackend
	cancel context.CancelFunc
}

func (b interruptedBackend) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	out, err := b.fakeBackend.Trigger(ctx, req)
	b.cancel()
	if ctx.Err() != nil {
		return provider.Build{}, ctx.Err()
	}
	return out, err
}

func (b interruptedBackend) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	out, err := b.fakeBackend.RestartBuild(ctx, key)
	b.cancel()
	if ctx.Err() != nil {
		return provider.Build{}, ctx.Err()
	}
	return out, err
}

// patientClock never runs out the ten seconds a sent request is given.
type patientClock struct{ instantClock }

func (c *patientClock) After(d time.Duration) <-chan time.Time {
	if d == 10*time.Second {
		return nil
	}
	return c.instantClock.After(d)
}

func interrupted(h *harness) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	h.env.Clock = &patientClock{instantClock{now: fixedNow}}
	h.env.Connect = func(bamboo.Options) (Backend, error) {
		return interruptedBackend{fakeBackend{Provider: h.fake}, cancel}, nil
	}
	return ctx
}

func TestInterruptedTreeRerunSaysWhatRestarted(t *testing.T) {
	h := treeHarness(t, provider.StateFailed)
	ctx := interrupted(h)
	require.Equal(t, 130, h.runCtx(ctx, "build", "tree", "PROJ-BUILD-482", "--rerun-failed", "--yes"), h.stderr.String())
	require.Contains(t, h.stderr.String(), "restarted PROJ-PROV-9")
	require.NotContains(t, h.stderr.String(), "was not restarted")
}

func TestInterruptedRunStillPrintsTheBuild(t *testing.T) {
	for name, args := range map[string][]string{
		"bam run":          {"run", "PROJ-BUILD"},
		"bam run --watch":  {"run", "PROJ-BUILD", "--watch"},
		"bam run --json":   {"run", "PROJ-BUILD", "--json"},
		"bam build rerun":  {"build", "rerun", "PROJ-PROV12-8"},
		"rerun --watch":    {"build", "rerun", "PROJ-PROV12-8", "--watch"},
		"bam rerun --json": {"build", "rerun", "PROJ-PROV12-8", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.fake.TriggerResults = map[string]provider.Build{"PROJ-BUILD": {Key: "PROJ-BUILD-483", PlanKey: "PROJ-BUILD", State: provider.StateQueued}}
			h.fake.Sequences = map[string][]provider.Build{"PROJ-PROV12-8": {
				{Key: "PROJ-PROV12-8", PlanKey: "PROJ-PROV12", State: provider.StateFailed},
				{Key: "PROJ-PROV12-8", PlanKey: "PROJ-PROV12", State: provider.StateFailed},
				{Key: "PROJ-PROV12-8", PlanKey: "PROJ-PROV12", State: provider.StateQueued},
			}}
			ctx := interrupted(h)
			require.Equal(t, 130, h.runCtx(ctx, args...), h.stderr.String())
			want := "PROJ-BUILD-483"
			if strings.Contains(strings.Join(args, " "), "rerun") {
				want = "PROJ-PROV12-8"
			}
			require.Contains(t, h.stdout.String(), want)
		})
	}
}
