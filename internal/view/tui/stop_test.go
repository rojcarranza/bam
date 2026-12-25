package tui

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
)

// switchingWithARunningBuild is the plan screen after the user agreed to
// switch server while a train runs: the switch happens once the returned
// message arrives.
func switchingWithARunningBuild(t *testing.T) (m Model, done tea.Msg) {
	t.Helper()
	m = planOnBuilds(t)
	run := sampleBuild()
	run.State = provider.StateRunning
	m.detail = &run
	builds := threeBuilds()
	for i := range builds {
		builds[i].State = provider.StateRunning
	}
	m.builds.setItems(builds)
	ch := make(chan app.SetEvent)
	m.train = trainState{set: "release", ch: ch, board: app.NewSetBoard(app.SetPlan{}), cancel: func() {}, gen: 1}
	next, _ := m.switchServer("other")
	m, wait := send(next.(Model), mkKey("y"))
	require.NotNil(t, wait)
	close(ch) // the train has written its record
	return m, wait()
}

// Intent: close an open question when a delayed server switch happens.
func TestADelayedSwitchClosesAQuestionAboutTheOldServer(t *testing.T) {
	m, done := switchingWithARunningBuild(t)
	m, _ = send(m, mkKey("C"))
	require.Equal(t, overlayConfirm, m.overlay, "asked while the switch waits")

	m, _ = send(m, done)
	require.Equal(t, overlayNone, m.overlay)
	require.Equal(t, "other", m.server)
}

func TestADelayedSwitchClosesARunFormOfTheOldServer(t *testing.T) {
	m, done := switchingWithARunningBuild(t)
	m.screen = screenForm

	m, _ = send(m, done)
	require.NotEqual(t, screenForm, m.screen)
	require.Equal(t, "other", m.server)
}

func TestADelayedSwitchClosesATrainPromptOfTheOldServer(t *testing.T) {
	m, done := switchingWithARunningBuild(t)
	m.screen = screenSetVars

	m, _ = send(m, done)
	require.NotEqual(t, screenSetVars, m.screen)
	require.Equal(t, "other", m.server)
}

// slowTrigger is a Bamboo that answers a trigger only when told to, or never
// if the request is given up.
type slowTrigger struct {
	*fake.Provider
	asked, answer, gaveUp chan struct{}
}

func (s *slowTrigger) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	close(s.asked)
	select {
	case <-s.answer:
		return s.Provider.Trigger(context.WithoutCancel(ctx), req)
	case <-ctx.Done():
		close(s.gaveUp)
		return provider.Build{}, ctx.Err()
	}
}

// sending is a UI with a run on its way to Bamboo.
func sending(t *testing.T) (Model, *slowTrigger) {
	t.Helper()
	m := planOnBuilds(t)
	bamboo := &slowTrigger{Provider: m.svc.P.(*fake.Provider),
		asked: make(chan struct{}), answer: make(chan struct{}), gaveUp: make(chan struct{})}
	m.svc.P = bamboo
	base, life, release := newLifetime(context.Background())
	t.Cleanup(release)
	m.ctx, m.life = base, life
	run := runCmd(m.baseCtx(), m.svc, app.PlanRef{PlanKey: "PROJ-PROV12"}, app.VarSet{}, 1)
	go run()
	within(t, bamboo.asked, "the run was not sent")
	return m, bamboo
}

func within[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal(what)
		panic("unreachable")
	}
}

// Intent: Ctrl-C lets a trigger already sent finish, in the terminal UI too.
func TestQuitWaitsForARunAlreadySent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, bamboo := sending(t)

		m, cmd := send(m, mkKey("ctrl+c"))
		require.True(t, m.leaving)
		require.Contains(t, m.status, "waiting up to 10s")
		ended := make(chan tea.Msg, 1)
		go func() { ended <- cmd() }()
		synctest.Wait() // until quitting is blocked or done
		require.Empty(t, ended, "quit did not wait for Bamboo's answer")

		close(bamboo.answer)
		require.IsType(t, tea.QuitMsg{}, within(t, ended, "the answer did not end the UI"))
		require.Equal(t, []string{"PROJ-PROV12-9 was queued"}, m.life.flight.Late())
	})
}

// Intent: a second Ctrl-C stops at once.
func TestASecondQuitGivesUpOnTheAnswer(t *testing.T) {
	m, bamboo := sending(t)
	m, _ = send(m, mkKey("ctrl+c"))

	_, cmd := send(m, mkKey("ctrl+c"))
	require.IsType(t, tea.QuitMsg{}, cmd())
	within(t, bamboo.gaveUp, "the request was not cut off")
	m.life.flight.Wait()
}

// Intent: resume in the terminal UI asks which build an unanswered trigger
// started, and starts no other.
func TestResumeAsksWhichBuildAnUnansweredTriggerStarted(t *testing.T) {
	m := trainModel(t)
	f := m.svc.P.(*fake.Provider)
	sent := goldenNow.Add(-time.Minute)
	f.History = map[string][]provider.Build{"PROJ-BUILD": {{Key: "PROJ-BUILD-50", PlanKey: "PROJ-BUILD", State: provider.StateRunning, QueuedAt: sent.Add(2 * time.Second)}}}
	rec := app.SetRecord{Version: 1, ID: "release-20260912T120000Z", Set: "release", Origin: labOrigin, Repo: m.svc.Config().RepoRoot,
		StartedAt: sent, Status: app.SetInterrupted, VarNames: []string{},
		Stages: []app.StageRecord{{Runs: []app.RunRecord{{Target: "build", PlanKey: "PROJ-BUILD", TriggerSent: &sent}}}}}
	require.NoError(t, m.svc.Sets.Save(rec))
	f.ListsNoQueueTime = true
	for i := range f.Sequences["PROJ-BUILD-50"] {
		f.Sequences["PROJ-BUILD-50"][i].QueuedAt = sent.Add(2 * time.Second) // reading a build reports it
	}
	m.setView.rec = &rec

	m, cmd := send(m, mkKey("U"))
	if m.screen == screenSetVars && cmd == nil {
		m, cmd = send(m, tea.KeyMsg{Type: tea.KeyCtrlR})
	}
	m = pump(t, m, cmd)
	require.Equal(t, overlayUnsent, m.overlay)
	view := m.View()
	require.Contains(t, view, "Which build is build?")
	require.Contains(t, view, "PROJ-BUILD-50")
	require.Contains(t, view, "Start another build")
	require.Contains(t, view, sent.Local().Format("Jan 2 15:04:05"))

	m, cmd = send(m, mkKey("enter"))
	m = pump(t, m, cmd)
	require.Contains(t, m.status, "release succeeded")
	require.Empty(t, f.Triggered, "the chosen build is watched and nothing is started")
}

// With no build queued at a known time there is none to suggest, and Enter
// must not adopt one.
func TestResumeWithNoSuggestionWaitsForAChoice(t *testing.T) {
	m := trainModel(t)
	m = m.askUnsent(&app.UnansweredError{ID: "release-20260912T120000Z", Run: app.UnansweredRun{Name: "build", PlanKey: "PROJ-BUILD",
		SentAt: goldenNow, Builds: []provider.Build{{Key: "PROJ-BUILD-50", State: provider.StateQueued}}}})

	m, cmd := send(m, mkKey("enter"))
	require.Nil(t, cmd)
	require.Equal(t, overlayUnsent, m.overlay)
}
