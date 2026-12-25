package app

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/rojcarranza/bam/internal/provider"
)

// treeShareAge is how long the index trusts what a refresh of a plan's
// newest builds would not notice changing: which plans the projects have,
// and the builds a finished job's log links to.
const treeShareAge = 2 * time.Minute

// scanCache is the index of what this server's tree reads found, a scan per
// root plan, so the trees of one plan's builds share a single candidate scan
// (#82). A read starts from a copy and adds what it read back: each plan's
// window is read once, then only its newest builds.
type scanCache struct {
	mu       sync.Mutex
	m        map[string]sharedScan  // root plan key → scan
	inflight map[string]*scanFlight // root plan key → the read listing its candidates
}

// scanFlight is a listing in flight; done closes when it ends.
type scanFlight struct {
	done    chan struct{}
	waiters int
}

type sharedScan struct {
	scan  *treeScan
	whole bool // every candidate plan was asked for at least once
}

// awaitScan is a copy of what the index holds for root's plan, or nil. While
// another shared read lists the plan's candidates it waits, so one listing
// runs at a time and the next starts from it (#82). The caller must call
// release once it has kept its own listing.
func (s *Service) awaitScan(ctx context.Context, root provider.Build) (sc *treeScan, release func(), err error) {
	s.scans.mu.Lock()
	defer s.scans.mu.Unlock()
	for {
		f, ok := s.scans.inflight[root.PlanKey]
		if !ok {
			break
		}
		f.waiters++
		s.scans.mu.Unlock()
		select {
		case <-f.done:
		case <-ctx.Done():
		}
		s.scans.mu.Lock()
		f.waiters--
		if err := ctx.Err(); err != nil {
			return nil, func() {}, err
		}
	}
	if s.scans.inflight == nil {
		s.scans.inflight = map[string]*scanFlight{}
	}
	f := &scanFlight{done: make(chan struct{})}
	s.scans.inflight[root.PlanKey] = f
	if held, ok := s.scans.m[root.PlanKey]; ok {
		sc = held.scan.clone()
	}
	return sc, sync.OnceFunc(func() {
		s.scans.mu.Lock()
		defer s.scans.mu.Unlock()
		delete(s.scans.inflight, root.PlanKey)
		close(f.done)
	}), nil
}

// keepScan adds sc to the index of plan. whole says the listing was not cut
// short, so every candidate plan was asked for.
func (s *Service) keepScan(plan string, sc *treeScan, whole bool) {
	s.scans.mu.Lock()
	defer s.scans.mu.Unlock()
	if s.scans.m == nil {
		s.scans.m = map[string]sharedScan{}
	}
	held, next := s.scans.m[plan], sc.clone()
	if held.scan != nil {
		next.join(held.scan)
	}
	s.scans.m[plan] = sharedScan{scan: next, whole: whole || held.whole}
}

// join adds to sc what o, another scan of the same root plan, holds and sc
// does not. Two reads can run side by side, such as a watch and a panel, and
// neither may lose what the other read.
func (sc *treeScan) join(o *treeScan) {
	if o.plansAt.After(sc.plansAt) {
		sc.plans, sc.listed, sc.plansAt, sc.planWarnings, sc.logLinks = slices.Clone(o.plans), maps.Clone(o.listed), o.plansAt, o.planWarnings, maps.Clone(o.logLinks)
	}
	for p, bs := range o.builds {
		sc.builds[p] = newerBuilds(bs, sc.builds[p])
	}
	for p, w := range o.windows {
		held, ok := sc.windows[p]
		if joined, whole := held.with(w); ok && whole {
			sc.windows[p] = joined
		} else if !ok || w.top > held.top {
			sc.windows[p] = w
		}
	}
	for k, parent := range o.parents {
		if _, givenUp := o.misses[k]; !givenUp && sc.parents[k] == "" {
			sc.parents[k] = parent
		}
	}
}

// clone is a copy of sc that a refresh can change without changing sc. It
// leaves out what the lender's last tree held and how far it read its logs:
// a borrower's tree is its own first one.
func (sc *treeScan) clone() *treeScan {
	return &treeScan{
		plans:        slices.Clone(sc.plans),
		listed:       maps.Clone(sc.listed),
		plansAt:      sc.plansAt,
		planWarnings: sc.planWarnings,
		builds:       maps.Clone(sc.builds),
		windows:      maps.Clone(sc.windows),
		parents:      maps.Clone(sc.parents),
		misses:       maps.Clone(sc.misses),
		logLinks:     maps.Clone(sc.logLinks),
	}
}

// IndexedTree is the tree of root one level deep, as far as the index knows
// it and with no request, for a build whose own tree was never read. It has
// no End, so it is never taken as final. It is false when the index has not
// searched back to root's start, and when it holds no child of root: a
// build a script started is named only in a job's log, so an empty tree is
// not known to be empty.
func (s *Service) IndexedTree(root provider.Build) (Tree, bool) {
	configured, err := s.Config().Children()
	if err != nil {
		return Tree{}, false
	}
	s.scans.mu.Lock()
	defer s.scans.mu.Unlock()
	held := s.scans.m[root.PlanKey]
	if !held.whole {
		return Tree{}, false
	}
	for _, p := range held.scan.plans {
		if _, short := held.scan.short(p, root); short {
			return Tree{}, false
		}
	}
	t := Tree{Root: &TreeNode{PlanKey: root.PlanKey, Build: root}, Depth: 1}
	treeGrow(t.Root, held.scan.index(), configured, t.Depth, 0, map[string]bool{root.Key: true})
	if !slices.ContainsFunc(t.Root.Children, func(n *TreeNode) bool { return !n.NotRun }) {
		return Tree{}, false
	}
	t.State = TreeState(t.Root)
	return t, true
}
