package tui

import (
	"context"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
)

// listings records how many builds each listing asked for.
type listings struct {
	provider.Provider
	mu     sync.Mutex
	limits []int
}

func (l *listings) ListBuilds(ctx context.Context, plan string, o provider.ListOptions) ([]provider.Build, error) {
	l.mu.Lock()
	l.limits = append(l.limits, o.Limit)
	l.mu.Unlock()
	return l.Provider.ListBuilds(ctx, plan, o)
}

// since is what was asked for since the last call.
func (l *listings) since() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.limits
	l.limits = nil
	return out
}

// settlePanel delivers the Tree panel's read out of cmd.
func settlePanel(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for _, msg := range runBatch(cmd) {
		if tp, ok := msg.(treePreviewMsg); ok {
			m, _ = send(m, tp)
		}
	}
	require.True(t, m.plan.tree.have && !m.plan.tree.refreshing)
	return m
}

// planWithRunningTree is the plan screen on PROJ-BUILD-44, whose child
// PROJ-PROV-7 still runs, with its tree read.
func planWithRunningTree(t *testing.T) (Model, *fake.Provider) {
	t.Helper()
	m, f := treeTUIModel(t)
	f.History["PROJ-PROV"][0].State = provider.StateRunning
	m.svc.Trees = &app.TreeStore{Dir: t.TempDir()}
	m.screen, m.focus = screenHome, focusPlans
	require.True(t, m.plans.selectFirst(func(p provider.Plan) bool { return p.Key == "PROJ-BUILD" }))
	m, _ = send(m, mkKey("enter"))
	m, cmd := m.showBuild(sampleBuild())
	m = settlePanel(t, m, cmd)
	require.NotContains(t, m.trees, "PROJ-BUILD-44", "a tree that still runs is read again on each visit")
	return m, f
}

func requireSeenTree(t *testing.T, m Model) {
	t.Helper()
	require.NotContains(t, m.View(), "reading the tree…")
	require.Contains(t, m.View(), "triggered · refreshing…")
	rows := m.treePreviewRows()
	require.Len(t, rows, 1)
	require.Equal(t, "PROJ-PROV-7", rows[0].Build.Key)
}

// Intent (#82, criteria 2 and 3): a tree seen before draws at once, marked,
// while it is read again. A tree that still runs used to be forgotten.
func TestARunningTreeSeenBeforeDrawsAtOnce(t *testing.T) {
	t.Run("back from Home", func(t *testing.T) {
		m, _ := planWithRunningTree(t)
		next, _ := m.goHome()
		m, _ = send(next.(Model), mkKey("enter"))
		m, cmd := m.showBuild(sampleBuild())
		requireSeenTree(t, m)
		m = settlePanel(t, m, cmd)
		require.NotContains(t, m.View(), "triggered · refreshing…")
	})
	t.Run("esc off the tree screen", func(t *testing.T) {
		m, _ := planWithRunningTree(t)
		m, _ = send(m, mkKey("t"))
		require.True(t, m.buildTree.have, "the tree screen draws what the panel read")
		m, _ = send(m, mkKey("esc"))
		require.Equal(t, screenPlan, m.screen)
		require.NotContains(t, m.View(), "reading the tree…")
		require.Len(t, m.treePreviewRows(), 1)
	})
	t.Run("after a restart", func(t *testing.T) {
		old, f := planWithRunningTree(t)
		m, _ := treeTUIModel(t)
		m.svc.P = f
		m.svc.Trees = &app.TreeStore{Dir: old.svc.Trees.Dir}
		m.screen, m.plan.key = screenPlan, "PROJ-BUILD"
		m, cmd := m.showBuild(sampleBuild())
		requireSeenTree(t, m)
		m = settlePanel(t, m, cmd)
		require.NotContains(t, m.View(), "triggered · refreshing…")
	})
}

// Intent (#82, criterion 1): the Builds cursor on a build whose own tree was
// never read draws it from what the first build's scan found.
func TestTheTreePanelDrawsANeighbourFromTheIndex(t *testing.T) {
	m, f := treeTUIModel(t)
	older := threeBuilds()[1] // PROJ-BUILD-43
	older.StartedAt = sampleBuild().StartedAt.Add(-1)
	f.History["PROJ-BUILD"] = append(f.History["PROJ-BUILD"], older)
	child := f.History["PROJ-PROV"][0]
	child.Key, child.Number, child.Reason = "PROJ-PROV-6", 6, "Child of PROJ-BUILD-43"
	f.History["PROJ-PROV"] = append(f.History["PROJ-PROV"], child)
	m.screen, m.plan.key = screenPlan, "PROJ-BUILD"
	m, cmd := m.showBuild(sampleBuild())
	m = settlePanel(t, m, cmd)

	m, _ = m.showBuild(older)
	require.NotContains(t, m.View(), "reading the tree…")
	require.Contains(t, m.View(), "triggered · refreshing…")
	rows := m.treePreviewRows()
	require.Len(t, rows, 1)
	require.Equal(t, "PROJ-PROV-6", rows[0].Build.Key)
}

// stoppedClock never reaches a watch's next poll, so a watch reads once.
type stoppedClock struct{ instantClock }

func (stoppedClock) After(time.Duration) <-chan time.Time { return nil }

// treeRead delivers the tree screen's watch from cmd until its next tree.
func treeRead(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	for m.buildTree.refreshing {
		require.NotNil(t, cmd)
		m, cmd = send(m, cmd())
	}
	return m
}

// Intent (#82, criterion 6): r on the panel and on the tree screen reads a
// full window of every plan again, where a visit reads only the newest five.
func TestRReadsTheWholeTreeAgain(t *testing.T) {
	m, _ := planWithRunningTree(t)
	p := &listings{Provider: m.svc.P}
	m.svc.P, m.svc.Clock = p, stoppedClock{}

	m, cmd := m.loadTreePreview("PROJ-BUILD-44", false)
	m = settlePanel(t, m, cmd)
	require.Equal(t, []int{5, 5}, p.since(), "a visit")

	m.focus = focusTree
	m, cmd = send(m, mkKey("r"))
	m = settlePanel(t, m, cmd)
	require.Equal(t, []int{25, 25}, p.since(), "r on the panel")

	m, cmd = send(m, mkKey("t"))
	m = treeRead(t, m, cmd)
	require.Equal(t, []int{5, 5}, p.since(), "opening the tree screen")
	m, cmd = send(m, mkKey("r"))
	treeRead(t, m, cmd)
	require.Equal(t, []int{25, 25}, p.since(), "r on the tree screen")
}
