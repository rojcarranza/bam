package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/provider"
)

// Intent (#82): after a restart a build seen before draws at once, also one
// that was still running; its End says it must be read again.
func TestTreeStoreKeepsTreesAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	origin := "https://bamboo.example.com"
	done := Tree{Root: &TreeNode{PlanKey: "PROJ-BUILD", Build: provider.Build{Key: "PROJ-BUILD-44", State: provider.StateFailed}}, State: provider.StateFailed, End: TreeSettled}

	(&TreeStore{Dir: dir}).Keep(origin, "PROJ-BUILD-44", done, now)
	got, ok := (&TreeStore{Dir: dir}).Get(origin, "PROJ-BUILD-44", now.Add(time.Hour))
	require.True(t, ok)
	require.Equal(t, "PROJ-BUILD-44", got.Root.Build.Key)

	_, ok = (&TreeStore{Dir: dir}).Get("https://bamboo.lab.example", "PROJ-BUILD-44", now)
	require.False(t, ok, "trees are kept per server origin")
	_, ok = (&TreeStore{Dir: dir}).Get(origin, "PROJ-BUILD-44", now.Add(8*24*time.Hour))
	require.False(t, ok, "a tree older than 7 days is dropped")

	running := done
	running.State, running.End = provider.StateRunning, TreeRunning
	s := &TreeStore{Dir: dir}
	s.Keep(origin, "PROJ-BUILD-44", running, now)
	got, ok = (&TreeStore{Dir: dir}).Get(origin, "PROJ-BUILD-44", now)
	require.True(t, ok, "a tree that runs again replaces the finished one")
	require.False(t, got.Settled(), "and is not taken as final")
}

func TestTreeStoreRebuildsACorruptFile(t *testing.T) {
	dir := t.TempDir()
	s := &TreeStore{Dir: dir}
	require.NoError(t, os.WriteFile(s.path("https://bamboo.example.com"), []byte("{not json"), 0o600))
	_, ok := s.Get("https://bamboo.example.com", "PROJ-BUILD-44", time.Now())
	require.False(t, ok)

	done := Tree{Root: &TreeNode{Build: provider.Build{State: provider.StateSuccess}}, State: provider.StateSuccess, End: TreeSettled}
	s.Keep("https://bamboo.example.com", "PROJ-BUILD-44", done, time.Now())
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	require.Len(t, files, 1)
	_, ok = (&TreeStore{Dir: dir}).Get("https://bamboo.example.com", "PROJ-BUILD-44", time.Now())
	require.True(t, ok)
}

func TestTreeStoreDropsTreesFromAnotherServerVersion(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	origin := "https://bamboo.example.com"
	done := Tree{Root: &TreeNode{Build: provider.Build{State: provider.StateSuccess}}, State: provider.StateSuccess, End: TreeSettled}

	s := &TreeStore{Dir: dir}
	s.Server(origin, "9.6.2", now)
	s.Keep(origin, "PROJ-BUILD-44", done, now)

	same := &TreeStore{Dir: dir}
	same.Server(origin, "9.6.2", now)
	_, ok := same.Get(origin, "PROJ-BUILD-44", now)
	require.True(t, ok, "the same server version keeps its trees")

	upgraded := &TreeStore{Dir: dir}
	upgraded.Server(origin, "10.2.0", now)
	_, ok = upgraded.Get(origin, "PROJ-BUILD-44", now)
	require.False(t, ok, "an upgraded server rebuilds the index")
	_, ok = (&TreeStore{Dir: dir}).Get(origin, "PROJ-BUILD-44", now)
	require.False(t, ok, "and the drop reaches disk")
}

func TestTreeStoreDropsAFileOfAnotherFormat(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	origin := "https://bamboo.example.com"
	for _, version := range []string{"1", "99"} {
		s := &TreeStore{Dir: dir}
		file := `{"version":` + version + `,"trees":{"PROJ-BUILD-44":{"saved":"` + now.Format(time.RFC3339) +
			`","tree":{"Root":{"PlanKey":"PROJ-BUILD","Build":{"Key":"PROJ-BUILD-44"}},"State":"success"}}}}`
		require.NoError(t, os.WriteFile(s.path(origin), []byte(file), 0o600))
		_, ok := s.Get(origin, "PROJ-BUILD-44", now)
		require.False(t, ok, "version %s: version 1 does not record how deep a tree was read", version)
	}
}

func TestTreeStoreLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	done := Tree{Root: &TreeNode{Build: provider.Build{State: provider.StateSuccess}}, State: provider.StateSuccess, End: TreeSettled}
	(&TreeStore{Dir: dir}).Keep("https://bamboo.example.com", "PROJ-BUILD-44", done, time.Now())
	(&TreeStore{Dir: dir}).Keep("https://bamboo.example.com", "PROJ-BUILD-45", done, time.Now())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	_, ok := (&TreeStore{Dir: dir}).Get("https://bamboo.example.com", "PROJ-BUILD-45", time.Now())
	require.True(t, ok)
}

// Intent (BAM-53 machine 5, defect 2): a tree saved before Bamboo queued its
// children is never taken as complete: a later read finds the late child.
func TestATreeReadJustAfterItsBuildEndedIsNotFinal(t *testing.T) {
	p := treeFake()
	p.History["PROJ-DOCS"][0].State = provider.StateSuccess
	svc := treeService(t, p)
	svc.Trees = &TreeStore{Dir: t.TempDir()}
	now := svc.Clock.Now()
	for _, plan := range []string{"PROJ-API", "PROJ-DOCS", "OPS-DEPLOY", "OPS-SMOKE"} {
		for i := range p.History[plan] {
			p.History[plan][i].FinishedAt = now.Add(-10 * time.Second)
		}
	}
	ctx := context.Background()

	tr, err := svc.BuildTree(ctx, "PROJ-API-142", TreeOptions{})
	require.NoError(t, err)
	svc.KeepTree("PROJ-API-142", tr)
	saved, _ := svc.CachedTree("PROJ-API-142")
	require.False(t, saved.Settled(), "its last build ended 10s ago: Bamboo may still queue a child")

	late := tb("OPS-SMOKE-52", childOf("PROJ-API-142"), provider.StateSuccess, 10)
	p.History["OPS-SMOKE"] = append([]provider.Build{late}, p.History["OPS-SMOKE"]...)
	svc.Clock.(*fakeClock).After(treeQuiet)
	tr, err = svc.BuildTree(ctx, "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),OPS-SMOKE-52,PROJ-DOCS-30)", shape(tr.Root))
	svc.KeepTree("PROJ-API-142", tr)
	saved, _ = svc.CachedTree("PROJ-API-142")
	require.True(t, saved.Settled(), "final once a quiet minute has passed")
}

// Intent (BAM-53 machine 5): every reader asks the one End; a tree saved
// before End existed counts as ended and is read again.
func TestATreeSavedWithoutAnEndIsReadAgain(t *testing.T) {
	dir := t.TempDir()
	s := &TreeStore{Dir: dir}
	old := Tree{Root: &TreeNode{Build: provider.Build{Key: "PROJ-API-142", State: provider.StateSuccess}}, State: provider.StateSuccess}
	require.False(t, old.Settled())
	s.Keep("https://bamboo.example.com", "PROJ-API-142", old, time.Now())
	got, ok := (&TreeStore{Dir: dir}).Get("https://bamboo.example.com", "PROJ-API-142", time.Now())
	require.True(t, ok)
	require.False(t, got.Settled())
}

// Intent (#82, a missing or corrupt index file is never an error): a file
// that names a build without its tree draws nothing.
func TestTreeStoreDropsATreeWithNoRoot(t *testing.T) {
	s := &TreeStore{Dir: t.TempDir()}
	now := time.Now()
	file := `{"version":2,"trees":{"PROJ-BUILD-44":{"saved":"` + now.Format(time.RFC3339) + `","tree":{"End":"settled"}}}}`
	require.NoError(t, os.WriteFile(s.path("https://bamboo.example.com"), []byte(file), 0o600))
	_, ok := s.Get("https://bamboo.example.com", "PROJ-BUILD-44", now)
	require.False(t, ok)
}

// Intent (#82, an older build's deep read happens once): the Tree panel
// reads one level, and that must not cost the full tree already saved.
func TestAOneLevelReadKeepsTheSavedFullTree(t *testing.T) {
	p := treeFake()
	p.History["PROJ-DOCS"][0] = tb("PROJ-DOCS-30", childOf("PROJ-API-142"), provider.StateSuccess, 5)
	svc := treeService(t, p)
	svc.Trees = &TreeStore{Dir: t.TempDir()}
	read := func(depth int) Tree {
		tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Depth: depth})
		require.NoError(t, err)
		return svc.KeepTree("PROJ-API-142", tr)
	}
	const full = "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)"
	require.Equal(t, full, shape(read(0).Root))
	require.Equal(t, full, shape(read(1).Root), "the one-level read found the same children")
	saved, _ := svc.CachedTree("PROJ-API-142")
	require.Equal(t, full, shape(saved.Root))

	p.History["OPS-DEPLOY"][0].State = provider.StateFailed // a rerun of the child
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88,PROJ-DOCS-30)", shape(read(1).Root), "a child that changed replaces the saved tree")
}

func TestTreeEndFollowsTheLastBuildToEnd(t *testing.T) {
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	tree := func(root, child provider.State, ago time.Duration) Tree {
		r := &TreeNode{Build: provider.Build{State: root, FinishedAt: now.Add(-time.Hour)}}
		r.Children = []*TreeNode{{Build: provider.Build{State: child, FinishedAt: now.Add(-ago)}}}
		return Tree{Root: r, State: TreeState(r)}
	}
	require.Equal(t, TreeRunning, settle(tree(provider.StateSuccess, provider.StateRunning, 0), now, false))
	require.Equal(t, TreeEnded, settle(tree(provider.StateSuccess, provider.StateSuccess, 30*time.Second), now, false))
	require.Equal(t, TreeEnded, settle(tree(provider.StateSuccess, provider.StateSuccess, time.Hour), now, true), "a restarted build's parent is not known yet")
	require.Equal(t, TreeSettled, settle(tree(provider.StateSuccess, provider.StateFailed, treeQuiet), now, false))
}
