package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rojcarranza/bam/internal/provider"
)

// startScan is the scan a tree's first read fills in: a copy of what the
// index holds for root's plan, or an empty one. It lists the candidate plans
// when the scan has none, or listed them more than treeShareAge ago. The
// caller calls release once it has kept the scan or given up; other shared
// reads of the plan wait until then.
func (s *Service) startScan(ctx context.Context, tr *treeTracker, root provider.Build, configured map[string][]string, o TreeOptions) (sc *treeScan, release func(), err error) {
	release = func() {}
	if o.Shared {
		if sc, release, err = s.awaitScan(ctx, root); err != nil {
			return nil, release, err
		}
	}
	if sc == nil || o.Fresh {
		sc = &treeScan{builds: map[string][]provider.Build{}, windows: map[string]planWindow{}, parents: map[string]string{}, misses: map[string]int{}, logLinks: map[string][]string{}}
	}
	if o.Shared && !o.Fresh {
		if t, ok := s.CachedTree(root.Key); ok && t.standsFor(root, o.Depth) {
			sc.knew(t)
		}
	}
	if sc.plansAt.IsZero() || s.Clock.Now().Sub(sc.plansAt) > treeShareAge {
		if err := s.treeCandidates(ctx, tr, sc, root.PlanKey, configured, o.Plans); err != nil {
			release()
			return nil, release, err
		}
	}
	return sc, release, nil
}

// treeCandidates lists sc's candidate plans: every plan of the scoped
// projects, of the root's project and of the projects sc listed before,
// every plan the children map names, and extra, sorted. A project that
// cannot be listed keeps the plans sc had of it. What a refresh of sc would
// not notice changing goes: the job logs' links, since a rerun job writes a
// new log, and the restarted builds whose parent was given up on.
func (s *Service) treeCandidates(ctx context.Context, tr *treeTracker, sc *treeScan, rootPlan string, configured map[string][]string, extra []string) error {
	set := map[string]bool{}
	projects := slices.Clone(s.ProjectKeys())
	if p, _, ok := strings.Cut(rootPlan, "-"); ok && !slices.Contains(projects, p) {
		projects = append(projects, p)
	}
	for _, p := range slices.Sorted(maps.Keys(sc.listed)) {
		if !slices.Contains(projects, p) {
			projects = append(projects, p)
		}
	}
	var warnings []string
	var firstErr error
	tr.add(treeProjects, len(projects))
	for _, p := range projects {
		plans, err := s.P.ListPlans(ctx, p)
		tr.done(treeProjects)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			warnings = append(warnings, fmt.Sprintf("project %s: its plans could not be listed: %s", p, describeErr(err)))
			for _, k := range sc.plans {
				if strings.HasPrefix(k, p+"-") {
					set[k] = true
				}
			}
			continue
		}
		for _, pl := range plans {
			set[pl.Key] = true
		}
	}
	for k, vs := range configured {
		set[k] = true
		for _, v := range vs {
			set[v] = true
		}
	}
	for _, k := range extra {
		set[k] = true
	}
	if len(set) == 0 && firstErr != nil {
		return firstErr
	}
	sc.plans = slices.Sorted(maps.Keys(set))
	sc.listed = map[string]bool{}
	for _, p := range projects {
		sc.listed[p] = true
	}
	sc.planWarnings, sc.plansAt = warnings, s.Clock.Now()
	sc.logLinks = map[string][]string{}
	for k := range sc.misses {
		delete(sc.parents, k)
	}
	sc.misses = map[string]int{}
	return nil
}

// treeList reads the newest builds of every plan of sc: treeWindow of a plan
// not read before, treeRefresh of the others, and treeWindow of one that ran
// more than treeRefresh builds since. It returns the plans that failed.
func (s *Service) treeList(ctx context.Context, tr *treeTracker, sc *treeScan) map[string]error {
	var seen, unread []string
	for _, p := range sc.plans {
		if _, ok := sc.windows[p]; ok {
			seen = append(seen, p)
		} else {
			unread = append(unread, p)
		}
	}
	got, failed := s.treeRead(ctx, tr, seen, treeRefresh)
	for _, p := range seen {
		if bs, ok := got[p]; ok && !sc.lay(p, bs, treeRefresh) {
			unread = append(unread, p)
		}
	}
	got, more := s.treeRead(ctx, tr, unread, treeWindow)
	for p, bs := range got {
		sc.lay(p, bs, treeWindow)
	}
	maps.Copy(failed, more)
	return failed
}

// treeDeepen reads again, deeper, each of plans whose window stops after the
// root started: a busy child plan can run more than a window of builds after
// the root started, which pushes the root's own child out of the newest 25.
// A deeper read that fails keeps the window already read.
func (s *Service) treeDeepen(ctx context.Context, tr *treeTracker, sc *treeScan, plans []string, root provider.Build) {
	for read := treeWindow; read < treeDeep && ctx.Err() == nil; {
		var short []string
		for _, p := range plans {
			if n, ok := sc.short(p, root); ok && n == read {
				short = append(short, p)
			}
		}
		read = min(read*4, treeDeep)
		got, _ := s.treeRead(ctx, tr, short, read)
		for p, bs := range got {
			sc.lay(p, bs, read)
		}
	}
}

// planWindow is the stretch of one plan's builds a scan has read without a
// gap: from its newest build, top, back to low.
type planWindow struct {
	read     int       // the most builds asked for at once
	full     bool      // as many came back, so there may be builds older than low
	top, low int       // build numbers
	oldest   time.Time // when the earliest started of them started; zero if none did
}

// windowOf is the window of a plan's newest builds bs, of read asked for.
func windowOf(bs []provider.Build, read int) planWindow {
	w := planWindow{read: read, full: len(bs) >= read}
	for i, b := range bs {
		w.top = max(w.top, b.Number)
		if i == 0 || b.Number < w.low {
			w.low = b.Number
		}
		w.oldest = earlier(w.oldest, b.StartedAt)
	}
	return w
}

// earlier is the earlier of two times, a zero one counting as unknown.
func earlier(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

// with is the window that holds both w and o, two windows of one plan, or
// false when builds between them may be unread.
func (w planWindow) with(o planWindow) (planWindow, bool) {
	if (w.full && w.low > o.top+1) || (o.full && o.low > w.top+1) {
		return w, false
	}
	return planWindow{read: max(w.read, o.read), full: w.full && o.full, top: max(w.top, o.top), low: min(w.low, o.low), oldest: earlier(w.oldest, o.oldest)}, true
}

// newerBuilds is the builds of old and fresh, newest first; a build in both
// is fresh's.
func newerBuilds(old, fresh []provider.Build) []provider.Build {
	byKey := make(map[string]provider.Build, len(old)+len(fresh))
	for _, b := range old {
		byKey[b.Key] = b
	}
	for _, b := range fresh {
		byKey[b.Key] = b
	}
	out := make([]provider.Build, 0, len(byKey))
	for _, b := range byKey {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Number > out[j].Number })
	return out
}

// lay adds fresh, plan's newest builds, of limit asked for, to the scan. It
// reports false when plan ran on since its window was read, so that builds
// between the two may be unread, and limit is less than a window: the window
// then stays as it was, and the plan has to be read deeper. A deeper read
// that still leaves a gap starts the window afresh; no build found is lost.
func (sc *treeScan) lay(plan string, fresh []provider.Build, limit int) bool {
	sc.builds[plan] = newerBuilds(sc.builds[plan], fresh)
	w := windowOf(fresh, limit)
	if held, ok := sc.windows[plan]; ok {
		joined, whole := w.with(held)
		if !whole && limit < treeWindow {
			return false
		}
		w = joined
	}
	sc.windows[plan] = w
	return true
}

// savedSearch is the root of a saved tree laid under a scan, and that tree's
// Searched.
type savedSearch struct {
	root     string
	searched map[string]int
}

// standsFor reports whether t, a saved tree, holds what a read of root to
// depth levels would find in the builds older than a window: it has settled,
// root did not run again since, and it is as deep.
func (t Tree) standsFor(root provider.Build, depth int) bool {
	return t.Settled() && t.Root.Build.FinishedAt.Equal(root.FinishedAt) && (t.Depth == 0 || (depth > 0 && t.Depth >= depth))
}

// knew lays the builds of t, the root's saved tree, under the scan's, so its
// children older than a window are found without reading deeper: an older
// build's deep read happens once (#82).
func (sc *treeScan) knew(t Tree) {
	t.Root.Walk(func(n *TreeNode, depth int) {
		if depth > 0 && !n.NotRun && !n.Loop {
			sc.builds[n.PlanKey] = newerBuilds([]provider.Build{n.Build}, sc.builds[n.PlanKey])
		}
	})
	sc.saved = savedSearch{root: t.Root.Build.Key, searched: t.Searched}
}

// short reports whether plan may have builds started after root did that
// neither the scan nor root's saved tree has read, and how many of its
// newest builds were.
func (sc *treeScan) short(plan string, root provider.Build) (read int, short bool) {
	w := sc.windows[plan]
	if !w.full || root.StartedAt.IsZero() || !w.oldest.After(root.StartedAt) {
		return w.read, false
	}
	if read, ok := sc.saved.searched[plan]; ok && sc.saved.root == root.Key {
		return max(w.read, read), read > 0
	}
	return w.read, true
}

// searched is root's Tree.Searched.
func (sc *treeScan) searched(root provider.Build) map[string]int {
	out := make(map[string]int, len(sc.windows))
	for p := range sc.windows {
		out[p] = 0
		if read, short := sc.short(p, root); short {
			out[p] = read
		}
	}
	return out
}

// windowWarnings names the plans whose deepest read stops after the root
// started: older builds of theirs, unread, may be children.
func (sc *treeScan) windowWarnings(root provider.Build) []string {
	var out []string
	for _, p := range sc.plans {
		if read, short := sc.short(p, root); short {
			out = append(out, fmt.Sprintf("%s: only its last %d builds were searched; older children may be missing", p, read))
		}
	}
	return out
}

// next is the scan a watch's refresh lists into: a copy, so a refresh that
// fails leaves the last one as it was, with what the last tree held and how
// far its logs were read.
func (sc *treeScan) next() *treeScan {
	out := sc.clone()
	out.finished, out.logs, out.saved = sc.finished, sc.logs, sc.saved
	return out
}
