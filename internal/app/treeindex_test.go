package app

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/fake"
	"github.com/stretchr/testify/require"
)

// indexWalk is a random session on the Builds list of PROJ-API: builds run,
// the cursor visits some, a visit is cut short, bam starts again.
type indexWalk struct {
	t     *testing.T
	r     *rand.Rand
	p     *fake.Provider
	svc   *Service
	roots []string
	kids  map[string][]string // build key → the builds it caused, as Bamboo has them
	log   []string
}

func (w *indexWalk) note(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

// add runs a build of plan, caused by parent unless that is "".
func (w *indexWalk) add(plan, parent string) string {
	reason := "Manual run by jdoe"
	if parent != "" {
		reason = childOf(parent)
	}
	w.svc.Clock.(*fakeClock).After(time.Second)
	now := w.svc.Clock.Now()
	n := len(w.p.History[plan]) + 1
	b := provider.Build{Key: fmt.Sprintf("%s-%d", plan, n), PlanKey: plan, Number: n, State: provider.StateSuccess, Reason: reason, StartedAt: now, FinishedAt: now}
	w.p.History[plan] = append([]provider.Build{b}, w.p.History[plan]...)
	if parent != "" {
		w.kids[parent] = append(w.kids[parent], b.Key)
	}
	return b.Key
}

// noise runs up to a deep read's worth of builds that belong to no tree.
func (w *indexWalk) noise() {
	plan := []string{"PROJ-DOCS", "OPS-DEPLOY", "OPS-SMOKE"}[w.r.IntN(3)]
	n := []int{1, 4, 5, 6, 24, 25, 26, 130}[w.r.IntN(8)]
	for range n {
		w.add(plan, "")
	}
	w.note("%d other builds of %s", n, plan)
}

// run runs a build of PROJ-API and the builds it causes; Bamboo may queue
// them only after a visit saw the finished parent.
func (w *indexWalk) run() {
	root := w.add("PROJ-API", "")
	w.roots = append(w.roots, root)
	w.note("%s runs", root)
	if w.r.IntN(3) == 0 {
		w.visit(root)
	}
	if w.r.IntN(4) > 0 {
		deploy := w.add("OPS-DEPLOY", root)
		if w.r.IntN(2) == 0 {
			w.add("OPS-SMOKE", deploy)
		}
	}
	if w.r.IntN(2) == 0 {
		w.add("PROJ-DOCS", root)
	}
	w.note("%s caused %v", root, w.kids[root])
}

// want is the builds below key as Bamboo has them, depth levels deep.
func (w *indexWalk) want(key string, depth int) []string {
	var out []string
	for _, k := range w.kids[key] {
		out = append(out, k)
		if depth != 1 {
			out = append(out, w.want(k, 0)...)
		}
	}
	slices.Sort(out)
	return out
}

func below(t Tree) []string {
	var out []string
	t.Root.Walk(func(n *TreeNode, depth int) {
		if depth > 0 {
			out = append(out, n.Build.Key)
		}
	})
	slices.Sort(out)
	return out
}

func (w *indexWalk) visit(root string) {
	depth := w.r.IntN(2)
	b, err := w.p.GetBuild(context.Background(), root)
	require.NoError(w.t, err)
	if drawn, ok := w.svc.IndexedTree(b); ok {
		require.Subset(w.t, w.want(root, 1), below(drawn), "the index drew a build %s did not cause: %v", root, w.log)
	}
	if w.r.IntN(4) == 0 {
		ctx, cancel := context.WithCancel(context.Background())
		plan := []string{"PROJ-API", "PROJ-DOCS", "OPS-DEPLOY", "OPS-SMOKE"}[w.r.IntN(4)]
		w.svc.P = cancelsAt{Provider: w.p, plan: plan, cancel: cancel}
		_, err := w.svc.BuildTree(ctx, root, TreeOptions{Depth: depth, Shared: true})
		require.ErrorIs(w.t, err, context.Canceled)
		w.svc.P = w.p
		w.note("a visit of %s is cut short at %s", root, plan)
		return
	}
	w.note("a visit of %s, depth %d", root, depth)
	tr, err := w.svc.BuildTree(context.Background(), root, TreeOptions{Depth: depth, Shared: true})
	require.NoError(w.t, err)
	require.Equal(w.t, w.want(root, depth), below(tr), "the tree of %s after: %v", root, w.log)
	require.Empty(w.t, tr.Warnings)
	w.svc.KeepTree(root, tr)
}

// Rule (#82): a build's tree read through the index holds exactly the builds
// it caused, whatever was read, cut short, saved or run before. The expected
// builds come from the generated history, not from a second read.
func TestATreeReadThroughTheIndexMissesNoBuild(t *testing.T) {
	const cases = 60
	for seed := range uint64(cases) {
		p := &fake.Provider{BaseURL: "https://bamboo.example.com", History: map[string][]provider.Build{}, Plans: treeFake().Plans}
		w := &indexWalk{t: t, r: rand.New(rand.NewPCG(82, seed)), p: p, svc: treeService(t, p), kids: map[string][]string{}}
		w.svc.Trees = &TreeStore{Dir: t.TempDir()}
		w.run()
		for range 25 {
			switch w.r.IntN(8) {
			case 0, 1:
				w.run()
			case 2:
				w.noise()
			case 3:
				w.svc = restarted(t, p, w.svc)
				w.note("bam starts again")
			case 4:
				w.svc.Clock.(*fakeClock).After(treeShareAge + time.Second)
				w.note("two minutes pass")
			default:
				w.visit(w.roots[w.r.IntN(len(w.roots))])
			}
		}
	}
}
