package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
	"github.com/stretchr/testify/require"
)

// projectsListed builds the tree of key and reports how many projects it
// listed: a full candidate scan lists them, a shared one does not.
func projectsListed(t *testing.T, svc *Service, key string, shared bool) (string, int) {
	t.Helper()
	var last TreeProgress
	tr, err := svc.BuildTree(context.Background(), key, TreeOptions{Shared: shared, OnProgress: func(p TreeProgress) { last = p }})
	require.NoError(t, err)
	return shape(tr.Root), last.Projects.Total
}

func TestTreesOfOnePlanShareOneScan(t *testing.T) {
	svc := treeService(t, treeFake())
	tree, listed := projectsListed(t, svc, "PROJ-API-142", true)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)", tree)
	require.Equal(t, 2, listed)

	tree, listed = projectsListed(t, svc, "PROJ-API-141", true)
	require.Equal(t, "PROJ-API-141(OPS-DEPLOY-87)", tree)
	require.Zero(t, listed, "another build of the plan starts from the first scan")

	_, listed = projectsListed(t, svc, "PROJ-API-141", false)
	require.Equal(t, 2, listed, "a fresh read scans again")

	svc.Clock.(*fakeClock).After(treeShareAge + 1)
	_, listed = projectsListed(t, svc, "PROJ-API-142", true)
	require.Equal(t, 2, listed, "later the projects are listed again, for plans added since")
}

// scanLimits reads the tree of each key in turn through the index, pause
// apart, and returns what the listings asked for, by limit, for each.
func scanLimits(t *testing.T, svc *Service, fp *flakyProvider, pause time.Duration, keys ...string) []map[int]int {
	t.Helper()
	var out []map[int]int
	for _, k := range keys {
		fp.limits = nil
		_, err := svc.BuildTree(context.Background(), k, TreeOptions{Shared: true})
		require.NoError(t, err)
		n := map[int]int{}
		for _, l := range fp.limits {
			n[l]++
		}
		out = append(out, n)
		svc.Clock.(*fakeClock).After(pause)
	}
	return out
}

// Intent (#82, criterion 1): moving the Builds cursor across builds of one
// plan starts at most one full candidate scan, however long it rests on one.
func TestASlowCursorStartsNoSecondScan(t *testing.T) {
	p := treeFake()
	svc := treeService(t, p)
	fp := &flakyProvider{Provider: p}
	svc.P = fp
	require.Equal(t, []map[int]int{{treeWindow: 4}, {treeRefresh: 4}, {treeRefresh: 4}},
		scanLimits(t, svc, fp, time.Hour, "PROJ-API-142", "PROJ-API-141", "PROJ-API-142"))
}

// cancelsAt ends a read's context when it lists plan's builds.
type cancelsAt struct {
	provider.Provider
	plan   string
	cancel context.CancelFunc
}

func (c cancelsAt) ListBuilds(ctx context.Context, plan string, o provider.ListOptions) ([]provider.Build, error) {
	if plan == c.plan {
		c.cancel()
		return nil, ctx.Err()
	}
	return c.Provider.ListBuilds(ctx, plan, o)
}

// Intent (#82, criterion 1): a cursor that moves on while the first build's
// tree is read cancels that read, not what it found: the next build's read
// scans only the plan the first one did not reach.
func TestACancelledScanIsTakenUpWhereItStopped(t *testing.T) {
	p := treeFake()
	svc := treeService(t, p)
	ctx, cancel := context.WithCancel(context.Background())
	svc.P = cancelsAt{Provider: p, plan: "PROJ-DOCS", cancel: cancel}
	_, err := svc.BuildTree(ctx, "PROJ-API-141", TreeOptions{Shared: true})
	require.ErrorIs(t, err, context.Canceled)
	_, ok := svc.IndexedTree(p.History["PROJ-API"][0])
	require.False(t, ok, "a scan cut short draws nothing: a child may be in the plan it did not reach")

	fp := &flakyProvider{Provider: p}
	svc.P = fp
	require.Equal(t, []map[int]int{{treeWindow: 1, treeRefresh: 3}}, scanLimits(t, svc, fp, 0, "PROJ-API-142"))
	tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)", shape(tr.Root))
}

// Intent (#82): the index refreshes a plan with its newest treeRefresh
// builds. A plan that ran more than that since is read across the gap, so
// the child between them is not missed.
func TestAPlanThatRanOnSinceTheScanIsReadAcrossTheGap(t *testing.T) {
	p := treeFake()
	svc := treeService(t, p)
	fp := &flakyProvider{Provider: p}
	svc.P = fp
	scanLimits(t, svc, fp, time.Hour, "PROJ-API-142")

	p.History["PROJ-API"] = append([]provider.Build{tb("PROJ-API-143", "Manual run by jdoe", provider.StateSuccess, 60)}, p.History["PROJ-API"]...)
	docs := []provider.Build{tb("PROJ-DOCS-31", childOf("PROJ-API-143"), provider.StateSuccess, 61)}
	for i := range 6 {
		docs = append([]provider.Build{tb(fmt.Sprintf("PROJ-DOCS-%d", 32+i), "Manual run by jdoe", provider.StateSuccess, 70+i)}, docs...)
	}
	p.History["PROJ-DOCS"] = append(docs, p.History["PROJ-DOCS"]...)

	require.Equal(t, []map[int]int{{treeRefresh: 4, treeWindow: 1}}, scanLimits(t, svc, fp, 0, "PROJ-API-143"))
	tr, err := svc.BuildTree(context.Background(), "PROJ-API-143", TreeOptions{Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-143(PROJ-DOCS-31)", shape(tr.Root))
}

// Intent (#82, criterion 1): the other builds of a plan draw from the index,
// with no request.
func TestAnotherBuildOfAScannedPlanDrawsFromTheIndex(t *testing.T) {
	p := treeFake()
	p.History["PROJ-API"] = append(p.History["PROJ-API"], tb("PROJ-API-140", "Manual run by jdoe", provider.StateSuccess, -90))
	svc := treeService(t, p)
	older := p.History["PROJ-API"][1]
	_, ok := svc.IndexedTree(older)
	require.False(t, ok, "nothing is scanned yet")
	_, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)

	svc.P = nil // a request would panic
	tr, ok := svc.IndexedTree(older)
	require.True(t, ok)
	require.Equal(t, "PROJ-API-141(OPS-DEPLOY-87)", shape(tr.Root))
	require.False(t, tr.Settled(), "it is drawn until the build is read, never kept as final")
	_, ok = svc.IndexedTree(p.History["PROJ-API"][2])
	require.False(t, ok, "PROJ-API-140 has no child by reason, but a script may have started one")
}

// Intent (#82, criteria 1 and 4): an older build needs only the plans whose
// window stops after it started read deeper, and needs that once.
func TestAnOlderBuildReadsDeeperOnlyWhereTheIndexStops(t *testing.T) {
	p := treeFake()
	var docs []provider.Build
	for i := 0; i < treeWindow; i++ { // a full window, between PROJ-API-141 and PROJ-API-142
		docs = append(docs, tb(fmt.Sprintf("PROJ-DOCS-%d", 100-i), "Manual run by jdoe", provider.StateSuccess, -1-i))
	}
	p.History["PROJ-DOCS"] = docs
	svc := treeService(t, p)
	fp := &flakyProvider{Provider: p}
	svc.P = fp
	require.Equal(t, []map[int]int{{treeWindow: 4}, {treeRefresh: 4, 4 * treeWindow: 1}, {treeRefresh: 4}},
		scanLimits(t, svc, fp, time.Hour, "PROJ-API-142", "PROJ-API-141", "PROJ-API-141"))
}

// restarted is svc on p as bam starts again: an empty index, and the trees
// read from disk.
func restarted(t *testing.T, p *fake.Provider, svc *Service) *Service {
	t.Helper()
	next := treeService(t, p)
	next.P, next.Clock, next.Trees = svc.P, svc.Clock, &TreeStore{Dir: svc.Trees.Dir}
	return next
}

// Intent (#82, criterion 4): PROJ-DOCS ran more than a window since
// PROJ-API-142 started, so its first tree reads PROJ-DOCS deeper. That read
// is paid once: after a restart the saved tree supplies the old child, also
// when a plan that cannot be read makes every tree warn.
func TestASavedTreeSparesTheDeepRead(t *testing.T) {
	for _, gone := range []string{"", "OPS-GONE"} {
		p := treeFake()
		p.Plans["OPS"] = append(p.Plans["OPS"], provider.Plan{Key: "OPS-GONE"})
		var docs []provider.Build
		for i := 0; i < 60; i++ {
			docs = append(docs, tb(fmt.Sprintf("PROJ-DOCS-%d", 200-i), "Manual run by jdoe", provider.StateSuccess, 200-i))
		}
		docs = append(docs, tb("PROJ-DOCS-140", childOf("PROJ-API-142"), provider.StateSuccess, 5),
			tb("PROJ-DOCS-139", "Manual run by jdoe", provider.StateSuccess, -5))
		p.History["PROJ-DOCS"] = docs
		svc := treeService(t, p)
		svc.P = &flakyProvider{Provider: p, failBuilds: func(plan string, _ int) bool { return plan == gone }}
		svc.Trees = &TreeStore{Dir: t.TempDir()}
		var warnings []string
		if gone != "" {
			warnings = []string{"OPS-GONE: its builds could not be read: Bamboo answered 503"}
		}
		read := func(shared bool) int {
			var last TreeProgress
			tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: shared, OnProgress: func(p TreeProgress) { last = p }})
			require.NoError(t, err)
			require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-140)", shape(tr.Root))
			require.Equal(t, warnings, tr.Warnings)
			svc.KeepTree("PROJ-API-142", tr)
			return last.Plans.Total
		}

		require.Equal(t, 6, read(true), "five windows and PROJ-DOCS read deeper")
		svc = restarted(t, p, svc)
		require.Equal(t, 5, read(true), "the saved tree supplies PROJ-DOCS-140")
		svc = restarted(t, p, svc)
		require.Equal(t, 5, read(true), "and so does the tree saved from that read")
		require.Equal(t, 6, read(false), "a fresh read reads deeper again")
	}
}

// Intent (#82): a build that ran again since its tree was saved may have
// started children the saved tree lacks, so its plans are searched again.
func TestASavedTreeOfABuildRunAgainSparesNothing(t *testing.T) {
	p := treeFake()
	p.History["PROJ-DOCS"] = []provider.Build{tb("PROJ-DOCS-30", childOf("PROJ-API-142"), provider.StateSuccess, 5)}
	svc := treeService(t, p)
	svc.Trees = &TreeStore{Dir: t.TempDir()}
	tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	svc.KeepTree("PROJ-API-142", tr)

	p.History["PROJ-API"][0].FinishedAt = treeEnded.Add(10 * time.Minute)
	docs := append([]provider.Build{tb("PROJ-DOCS-31", childOf("PROJ-API-142"), provider.StateSuccess, 20)}, p.History["PROJ-DOCS"]...)
	for i := range 30 {
		docs = append([]provider.Build{tb(fmt.Sprintf("PROJ-DOCS-%d", 32+i), "Manual run by jdoe", provider.StateSuccess, 30+i)}, docs...)
	}
	p.History["PROJ-DOCS"] = docs
	tr, err = restarted(t, p, svc).BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-31,PROJ-DOCS-30)", shape(tr.Root))
}

// TestAShallowSavedTreeDoesNotStandForADeepRead: the Tree panel saves a
// one-level tree. A full read must still find OPS-SMOKE-51, which ran more
// than a window ago, rather than take the shallow tree as complete.
func TestAShallowSavedTreeDoesNotStandForADeepRead(t *testing.T) {
	p := treeFake()
	p.History["PROJ-DOCS"][0].State = provider.StateSuccess
	var smoke []provider.Build
	for i := 0; i < 60; i++ {
		smoke = append(smoke, tb(fmt.Sprintf("OPS-SMOKE-%d", 200-i), "Manual run by jdoe", provider.StateSuccess, 200-i))
	}
	p.History["OPS-SMOKE"] = append(smoke, p.History["OPS-SMOKE"]...)
	svc := treeService(t, p)
	svc.Trees = &TreeStore{Dir: t.TempDir()}
	ctx := context.Background()

	shallow, err := svc.BuildTree(ctx, "PROJ-API-142", TreeOptions{Depth: 1, Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88,PROJ-DOCS-30)", shape(shallow.Root))
	svc.KeepTree("PROJ-API-142", shallow)

	deep, err := restarted(t, p, svc).BuildTree(ctx, "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)", shape(deep.Root))
}

// gatedPlans holds every ListPlans until release closes.
type gatedPlans struct {
	provider.Provider
	release chan struct{}
}

func (g gatedPlans) ListPlans(ctx context.Context, project string) ([]provider.Plan, error) {
	<-g.release
	return g.Provider.ListPlans(ctx, project)
}

// waiters is how many shared reads wait for plan's full scan.
func waiters(svc *Service, plan string) int {
	svc.scans.mu.Lock()
	defer svc.scans.mu.Unlock()
	if f, ok := svc.scans.inflight[plan]; ok {
		return f.waiters
	}
	return 0
}

func TestASharedReadWaitsForTheScanInFlight(t *testing.T) {
	svc := treeService(t, treeFake())
	gate := gatedPlans{Provider: svc.P, release: make(chan struct{})}
	svc.P = gate
	type result struct {
		tree   string
		listed int
	}
	first, second := make(chan result, 1), make(chan result, 1)
	read := func(key string, out chan<- result) {
		var last TreeProgress
		tr, err := svc.BuildTree(context.Background(), key, TreeOptions{Shared: true, OnProgress: func(p TreeProgress) { last = p }})
		if err != nil {
			out <- result{tree: err.Error()}
			return
		}
		out <- result{shape(tr.Root), last.Projects.Total}
	}
	go read("PROJ-API-142", first)
	require.Eventually(t, func() bool {
		svc.scans.mu.Lock()
		defer svc.scans.mu.Unlock()
		return svc.scans.inflight["PROJ-API"] != nil
	}, 5*time.Second, time.Millisecond)
	go read("PROJ-API-141", second)
	require.Eventually(t, func() bool { return waiters(svc, "PROJ-API") == 1 }, 5*time.Second, time.Millisecond)
	close(gate.release)

	require.Equal(t, result{"PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)", 2}, <-first)
	require.Equal(t, result{"PROJ-API-141(OPS-DEPLOY-87)", 0}, <-second, "the second read starts from the first one's scan")
}

func TestAWaitingReadEndsWithItsContext(t *testing.T) {
	svc := treeService(t, treeFake())
	_, release, err := svc.awaitScan(context.Background(), provider.Build{PlanKey: "PROJ-API"})
	require.NoError(t, err)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = svc.BuildTree(ctx, "PROJ-API-141", TreeOptions{Shared: true})
	require.ErrorIs(t, err, context.Canceled)
}

// Intent (#82, criterion 6): r reads every plan and every build again, and
// the next build of the plan starts from what it found.
func TestAFreshReadReadsEverythingAgainAndLendsIt(t *testing.T) {
	p := treeFake()
	p.History["PROJ-DOCS"] = []provider.Build{tb("PROJ-DOCS-30", childOf("PROJ-API-142"), provider.StateSuccess, 5)}
	svc := treeService(t, p)
	svc.Trees = &TreeStore{Dir: t.TempDir()}
	fp := &flakyProvider{Provider: p}
	svc.P = fp
	read := func(o TreeOptions) (Tree, map[string]int, []int) {
		fp.limits, fp.getCalls = nil, nil
		tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", o)
		require.NoError(t, err)
		svc.KeepTree("PROJ-API-142", tr)
		return tr, fp.getCalls, fp.limits
	}
	read(TreeOptions{Shared: true})
	_, gets, limits := read(TreeOptions{Shared: true, Fresh: true})
	require.Equal(t, []int{treeWindow, treeWindow, treeWindow, treeWindow}, limits)
	require.Equal(t, map[string]int{"PROJ-API-142": 1, "OPS-DEPLOY-88": 1, "OPS-SMOKE-51": 1, "PROJ-DOCS-30": 1}, gets)
	_, _, limits = read(TreeOptions{Shared: true})
	require.Equal(t, []int{treeRefresh, treeRefresh, treeRefresh, treeRefresh}, limits)
}

// noProject fails to list one project's plans.
type noProject struct {
	provider.Provider
	project string
}

func (n noProject) ListPlans(ctx context.Context, project string) ([]provider.Plan, error) {
	if project == n.project {
		return nil, errs.Bamboof("Bamboo answered 503")
	}
	return n.Provider.ListPlans(ctx, project)
}

// Intent (#82, criterion 5): a refresh that cannot list a project keeps the
// children already found in it, and says what it could not read.
func TestAProjectThatCannotBeListedAgainKeepsItsPlans(t *testing.T) {
	p := treeFake()
	svc := treeService(t, p)
	_, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
	require.NoError(t, err)
	svc.Clock.(*fakeClock).After(treeShareAge + 1)
	svc.P = noProject{Provider: p, project: "OPS"}
	for range 2 { // the second read starts from the first one's listing
		tr, err := svc.BuildTree(context.Background(), "PROJ-API-142", TreeOptions{Shared: true})
		require.NoError(t, err)
		require.Equal(t, "PROJ-API-142(OPS-DEPLOY-88(OPS-SMOKE-51),PROJ-DOCS-30)", shape(tr.Root))
		require.Equal(t, []string{"project OPS: its plans could not be listed: Bamboo answered 503"}, tr.Warnings)
	}
}

// Intent (#82, criterion 4): the tree screen's watch adds to the index while
// a panel's read of an older build does; the deep read must survive the
// watch's next listing.
func TestTwoReadsSideBySideKeepEachOthersWork(t *testing.T) {
	p := treeFake()
	var docs []provider.Build
	for i := range treeWindow { // a full window, all after PROJ-API-141
		docs = append(docs, tb(fmt.Sprintf("PROJ-DOCS-%d", 100-i), "Manual run by jdoe", provider.StateSuccess, -1-i))
	}
	p.History["PROJ-DOCS"] = docs
	svc := treeService(t, p)
	fp := &flakyProvider{Provider: p}
	svc.P = fp
	ctx := context.Background()
	_, watch, err := svc.buildTree(ctx, "PROJ-API-142", TreeOptions{Shared: true}, nil, nil)
	require.NoError(t, err)
	scanLimits(t, svc, fp, 0, "PROJ-API-141")
	_, _, err = svc.buildTree(ctx, "PROJ-API-142", TreeOptions{Shared: true, Rescan: true}, nil, watch)
	require.NoError(t, err)

	require.Equal(t, []map[int]int{{treeRefresh: 4}}, scanLimits(t, svc, fp, 0, "PROJ-API-141"))
}
