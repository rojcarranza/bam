package app

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
)

// treeWindow is how many recent builds of each candidate plan are searched
// for children; a plan whose window does not reach back to the root's start
// is read again, four times deeper each time, up to treeDeep builds.
// treeFetch is how many requests run at a time.
const (
	treeWindow  = 25
	treeDeep    = 1600
	treeRefresh = 5 // a watch's later listings: a new child is among its plan's newest builds
	treeFetch   = 4
	// treeRelist is how long a watch goes without listing the candidates'
	// newest builds while its tree runs. A listing follows every build that
	// ends, since Bamboo queues children then; this one catches a child
	// Bamboo was slow to queue.
	treeRelist = 5 * time.Minute
)

var (
	childOfRe = regexp.MustCompile(`^Child of ([A-Z][A-Z0-9]*-[A-Z][A-Z0-9]*-[0-9]+)$`)
	// rebuiltRe is the reason Bamboo gives a build it restarted, replacing
	// the "Child of" reason a child build had.
	rebuiltRe = regexp.MustCompile(`^Rebuilt\s+by\b`)
)

// ParentOf returns the build a build reason names as its parent: Bamboo
// gives a child build the reason "Child of PROJ-API-142".
func ParentOf(reason string) (string, bool) {
	m := childOfRe.FindStringSubmatch(reason)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// TreeOptions shape a build tree.
type TreeOptions struct {
	Depth      int                // levels of builds below the root; 0 means all
	OnProgress func(TreeProgress) // BuildTree reports how far it got; calls are serialized and end before it returns
	Shared     bool               // read through the index of the root's plan: start from what earlier trees found, and add to it
	Fresh      bool               // with Shared, start from nothing, so every plan and build is read again
	Plans      []string           // more plans to search for children, such as the plan branches of a run with repository branches
	NoScan     bool               // with a previous scan, do not list the plans' newest builds again: read only what runs
	Rescan     bool               // with a previous scan, list the plans' newest builds again; with neither, a refresh lists them when a build in the tree ended or treeRelist passed
	track      *treeTracker       // set by BuildTree and WatchTree
}

// TreeNode is one build of a tree, or a configured child that never ran.
type TreeNode struct {
	PlanKey    string
	Build      provider.Build    // zero for a not-run node
	NotRun     bool              // a configured child plan with no build that names the parent
	Loop       bool              // the build already appears above; its children are not followed
	Superseded bool              // an older run of the same child plan; it does not count toward the tree
	FromLog    bool              // linked by a job log of its parent, not by its reason: a script started it
	Stage      string            // for FromLog, the parent's stage whose job log linked it
	Children   []*TreeNode       // by plan key, then build number, newest first
	Progress   provider.Progress // a running build's estimate; only WatchTree reads one
	ProgressAt time.Time         // when Progress was read
	Cause      string            // set by ExplainTree: the likely cause of a failed build, masked; empty when unknown
	Explained  bool              // ExplainTree looked for a cause, found or not
}

// Walk calls f for n and every node below it, parents first; the root is at
// depth 0.
func (n *TreeNode) Walk(f func(n *TreeNode, depth int)) {
	var walk func(n *TreeNode, depth int)
	walk = func(n *TreeNode, depth int) {
		f(n, depth)
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	walk(n, 0)
}

// Tree is a build and every build it caused.
type Tree struct {
	Root     *TreeNode
	State    provider.State // TreeState of the root
	Warnings []string       // sorted; never change the result
	Depth    int            // the TreeOptions.Depth it was read with; 0 means all
	End      TreeEnd        // whether the tree can still change; set by settle
	// Searched is how far each candidate plan was searched for children: 0
	// when back to the root's start, else the newest builds read, with older
	// children perhaps missing. A plan that could not be read is absent.
	Searched map[string]int
}

// TreeEnd says whether a tree can still change. It is the one answer every
// reader asks: the session cache, the saved trees, the watch's bell, the CLI
// and the pin. A tree with no End (one the index drew, or one saved before End
// existed) counts as ended: it is read again, never trusted as settled.
type TreeEnd string

const (
	TreeRunning TreeEnd = "running" // a build runs
	TreeEnded   TreeEnd = "ended"   // every build ended, but Bamboo may still queue children
	TreeSettled TreeEnd = "settled" // every build ended and none for treeQuiet: it cannot change
)

// Settled reports whether t can no longer change.
func (t Tree) Settled() bool { return t.End == TreeSettled }

// settle is the one rule for a tree's End. Bamboo queues a build's child
// plans a moment after it ends, so a tree whose last build ended less than
// treeQuiet ago is only ended, as is one with a restarted build whose parent
// is still unknown (unresolved). A finished build with no finish time is
// left out when finding the last one to end, so a tree with none settles: a
// watch must never wait on a time Bamboo did not give.
func settle(t Tree, now time.Time, unresolved bool) TreeEnd {
	switch {
	case t.Root == nil || !TreeFinished(t.Root.Build.State) || t.State == provider.StateRunning:
		return TreeRunning
	case unresolved:
		return TreeEnded
	}
	if latest := treeLatest(t, t.Root.Build); now.Sub(latest) < treeQuiet {
		return TreeEnded // a child may yet be queued
	}
	return TreeSettled
}

// TreeFinished reports whether a build in a tree has its final result.
// Bamboo's skipped is final too, though provider.State.Finished leaves it
// out; a skipped build is not a failure either.
func TreeFinished(s provider.State) bool { return s.Finished() || s == provider.StateSkipped }

// TreeState is running while any build runs, failed when any build did not
// succeed or a configured child did not run, success otherwise.
func TreeState(root *TreeNode) provider.State {
	running, bad := false, false
	var walk func(n *TreeNode)
	walk = func(n *TreeNode) {
		if n.Superseded {
			return
		}
		switch {
		case n.NotRun:
			bad = true
		case !TreeFinished(n.Build.State):
			running = true
		case n.Build.State != provider.StateSuccess && n.Build.State != provider.StateSkipped:
			bad = true
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	switch {
	case running:
		return provider.StateRunning
	case bad:
		return provider.StateFailed
	}
	return provider.StateSuccess
}

// BuildTree reads build key and every build it caused. It never triggers or
// stops anything.
func (s *Service) BuildTree(ctx context.Context, key string, o TreeOptions) (Tree, error) {
	o.track = newTreeTracker(o.OnProgress)
	t, _, err := s.buildTree(ctx, key, o, nil, nil)
	return t, err
}

// knownBuild is a build a tree read already has: one that finished on an
// earlier refresh of a watch, or one this refresh read first. err is set
// when that read failed.
type knownBuild struct {
	b   provider.Build
	err error
}

// buildTree is BuildTree reusing what a watch already knows: done holds
// builds that finished, so they are not read again, and prev is the last
// refresh's search. A refresh first reads the builds the last tree held
// unfinished, and lists the candidates' newest builds again only when one
// of them ended, the last refresh asked for it, or treeRelist has passed
// (#199); otherwise the tree grows from the builds already found. It
// returns the search for the next refresh.
func (s *Service) buildTree(ctx context.Context, key string, o TreeOptions, done map[string]provider.Build, prev *treeScan) (Tree, *treeScan, error) {
	tr := o.track
	known := make(map[string]knownBuild, len(done))
	for k, b := range done {
		known[k] = knownBuild{b: b}
	}
	refresh := prev != nil
	if refresh {
		s.treeLive(ctx, tr, prev.open, known)
	}
	var root provider.Build
	if k, ok := known[key]; ok && k.err == nil {
		root = k.b
	} else {
		var err error
		if root, err = s.Build(ctx, key); err != nil {
			return Tree{}, nil, err
		}
	}
	configured, err := s.Config().Children()
	if err != nil {
		return Tree{}, nil, err
	}
	// list is whether the candidates' newest builds are read: always on a
	// first search, on a refresh only when a child may have been queued.
	list := true
	if refresh {
		switch {
		case o.NoScan:
			list = false
		case o.Rescan:
			list = true
		default:
			list = prev.relist || prev.ended(root, known) || s.Clock.Now().Sub(prev.listedAt) >= treeRelist
		}
	}
	scan, release := prev, func() {}
	var warnings []string
	switch {
	case !refresh:
		if scan, release, err = s.startScan(ctx, tr, root, configured, o); err != nil {
			return Tree{}, nil, err
		}
		defer release()
		warnings = slices.Clone(scan.planWarnings)
	case list:
		scan = prev.next()
	}
	if list {
		failed := s.treeList(ctx, tr, scan)
		scan.readWarnings = make([]string, 0, len(failed))
		for _, p := range scan.plans {
			if err, ok := failed[p]; ok {
				scan.readWarnings = append(scan.readWarnings, fmt.Sprintf("%s: its builds could not be read: %s", p, describeErr(err)))
			}
		}
		if ctx.Err() == nil && len(scan.plans) > 0 && len(failed) == len(scan.plans) {
			return Tree{}, nil, errs.Bamboof("no candidate plan's builds could be read").WithWhy(scan.readWarnings[0])
		}
		if !refresh {
			s.treeDeepen(ctx, tr, scan, scan.plans, root)
		}
	}
	warnings = append(warnings, scan.readWarnings...)
	if ctx.Err() == nil {
		warnings = append(warnings, s.treeParents(ctx, tr, scan)...)
	}
	if o.Shared && list {
		// Kept before the children's details are read, and when ctx ended
		// too, so a read the cursor moved off is not lost (#82).
		s.keepScan(root.PlanKey, scan, ctx.Err() == nil)
		release()
	}
	if err := ctx.Err(); err != nil {
		return Tree{}, nil, err
	}
	t := Tree{Root: &TreeNode{PlanKey: root.PlanKey, Build: root}, Depth: o.Depth}
	treeGrow(t.Root, scan.index(), configured, o.Depth, 0, map[string]bool{root.Key: true})
	warnings = append(warnings, s.treeDetails(ctx, tr, t.Root, known)...)
	warnings = append(warnings, s.treeLogLinks(ctx, tr, t.Root, scan, configured, o.Depth, known)...)
	warnings = append(warnings, scan.windowWarnings(root)...)
	if err := ctx.Err(); err != nil {
		return Tree{}, nil, err
	}
	sort.Strings(warnings)
	t.Warnings, t.State = warnings, TreeState(t.Root)
	t.End = settle(t, s.Clock.Now(), scan.unresolved())
	t.Searched = scan.searched(root)
	if list {
		scan.listedAt = s.Clock.Now()
	}
	scan.remember(t.Root)
	if t.End == TreeEnded {
		scan.relist = true // Bamboo may still queue a child: list again until the tree settles
	}
	if o.Shared && list {
		s.keepScan(root.PlanKey, scan, true) // with the job logs' links
	}
	return t, scan, nil
}

// treeLive reads each build of keys, treeFetch at a time, into known: a
// refresh reads the builds the last tree held unfinished first, to learn
// whether one ended. A read that fails is kept as failed, so the tree
// warns about it rather than read it twice.
func (s *Service) treeLive(ctx context.Context, tr *treeTracker, keys []string, known map[string]knownBuild) {
	reads := make([]knownBuild, len(keys))
	var wg sync.WaitGroup
	sem := make(chan struct{}, treeFetch)
	tr.add(treeBuilds, len(keys))
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := s.getBuild(ctx, k)
			tr.done(treeBuilds)
			reads[i] = knownBuild{b: b, err: err}
		}(i, k)
	}
	wg.Wait()
	for i, k := range keys {
		known[k] = reads[i]
	}
}

// treeScan is what a tree search has read: the candidate plans, each plan's
// builds, newest first, how far back each was read, and the parents of
// restarted builds, read once each.
type treeScan struct {
	plans        []string
	listed       map[string]bool // projects whose plans are in plans
	plansAt      time.Time       // when the projects were listed
	planWarnings []string        // projects whose plans could not be listed

	builds   map[string][]provider.Build
	windows  map[string]planWindow // by plan; a plan never read has none
	parents  map[string]string     // build key to parent key; "" for none or given up
	misses   map[string]int        // failed parent reads in a row, by build key
	logLinks map[string][]string   // build keys a finished job's log links to, by job key
	saved    savedSearch           // how far the root's saved tree was searched

	// What the last tree held, for the next refresh of a watch (#199).
	open         []string           // builds below the root that had not finished
	finished     map[string]bool    // builds, root included, that had finished
	relist       bool               // a build ended, so the next refresh lists again
	listedAt     time.Time          // when the candidates' newest builds were last read
	logs         map[string]logRead // how far each running job's log was read, by job key
	readWarnings []string           // plans whose builds the last listing could not read
}

// ended reports whether a build of the last tree ended since: the root, now
// read again, or a build known reads first on this refresh. Bamboo queues a
// build's children when it ends, so the candidates are listed then.
func (sc *treeScan) ended(root provider.Build, known map[string]knownBuild) bool {
	if TreeFinished(root.State) && !sc.finished[root.Key] {
		return true
	}
	for _, k := range sc.open {
		if b, ok := known[k]; ok && b.err == nil && TreeFinished(b.b.State) {
			return true
		}
	}
	return false
}

// remember records which builds of t's tree, rooted at root, had finished
// and which had not, for the next refresh: one that ended since this scan's
// last tree asks that refresh to list again, as Bamboo may queue its
// children only after this listing.
func (sc *treeScan) remember(root *TreeNode) {
	before := sc.finished
	sc.open, sc.finished = nil, map[string]bool{}
	sc.relist = false
	root.Walk(func(n *TreeNode, depth int) {
		if n.NotRun || n.Loop {
			return
		}
		if !TreeFinished(n.Build.State) {
			if depth > 0 {
				sc.open = append(sc.open, n.Build.Key)
			}
			return
		}
		sc.finished[n.Build.Key] = true
		if !before[n.Build.Key] {
			sc.relist = true
		}
	})
}

// index is every child build under its parent: the one its reason names,
// or for a restarted build the one its metadata names.
func (sc *treeScan) index() map[string][]provider.Build {
	idx := map[string][]provider.Build{}
	for _, plan := range sc.plans {
		for _, b := range sc.builds[plan] {
			parent, ok := ParentOf(b.Reason)
			if !ok {
				parent = sc.parents[b.Key]
			}
			if parent != "" {
				idx[parent] = append(idx[parent], b)
			}
		}
	}
	return idx
}

// unresolved reports whether a restarted build's parent is still unknown: a
// watch must not settle then, since the build may belong to the tree.
func (sc *treeScan) unresolved() bool {
	for _, plan := range sc.plans {
		for _, b := range sc.builds[plan] {
			if _, asked := sc.parents[b.Key]; !asked && rebuiltRe.MatchString(b.Reason) {
				return true
			}
		}
	}
	return false
}

// treeParents reads, with GetBuild, the parent of each restarted build the
// scan has not asked about yet: a restart rewrites a child's reason to
// "Rebuilt by ...", and only the build's metadata still names its parent. A
// parent never changes, so each build is asked once; one that cannot be read
// is asked again on the next refresh, up to treeTries times in a row.
func (s *Service) treeParents(ctx context.Context, tr *treeTracker, sc *treeScan) []string {
	var keys []string
	for _, plan := range sc.plans {
		for _, b := range sc.builds[plan] {
			if _, asked := sc.parents[b.Key]; asked || !rebuiltRe.MatchString(b.Reason) {
				continue
			}
			keys = append(keys, b.Key)
		}
	}
	parents := make([]string, len(keys))
	readErrs := make([]error, len(keys))
	var wg sync.WaitGroup
	sem := make(chan struct{}, treeFetch)
	tr.add(treeBuilds, len(keys))
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := s.P.GetBuild(ctx, k)
			tr.done(treeBuilds)
			parents[i], readErrs[i] = b.Parent, err
		}(i, k)
	}
	wg.Wait()
	var warnings []string
	for i, k := range keys {
		if readErrs[i] != nil {
			if ctx.Err() != nil {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("%s: its parent could not be read: %s", k, describeErr(readErrs[i])))
			if sc.misses[k]++; sc.misses[k] >= treeTries {
				sc.parents[k] = "" // give up, so the build cannot hold a watch open
			}
			continue
		}
		delete(sc.misses, k)
		sc.parents[k] = parents[i]
	}
	// A build given up on stays named, so the final tree says what it may miss.
	for k, n := range sc.misses {
		if n >= treeTries && !slices.Contains(keys, k) {
			warnings = append(warnings, fmt.Sprintf("%s: its parent could not be read, so it is left out", k))
		}
	}
	return warnings
}

// treeRead reads the newest limit builds of every plan, treeFetch at a time.
func (s *Service) treeRead(ctx context.Context, tr *treeTracker, plans []string, limit int) (map[string][]provider.Build, map[string]error) {
	type result struct {
		builds []provider.Build
		err    error
	}
	results := make([]result, len(plans))
	var wg sync.WaitGroup
	sem := make(chan struct{}, treeFetch)
	tr.add(treePlans, len(plans))
	for i, p := range plans {
		wg.Add(1)
		go func(i int, p string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// Unfinished: a child that is queued or running is part of the tree.
			b, err := s.P.ListBuilds(ctx, p, provider.ListOptions{Limit: limit, Unfinished: true})
			tr.done(treePlans)
			results[i] = result{builds: b, err: err}
		}(i, p)
	}
	wg.Wait()
	got := map[string][]provider.Build{}
	failed := map[string]error{}
	for i, r := range results {
		if r.err != nil {
			failed[plans[i]] = r.err
			continue
		}
		got[plans[i]] = r.builds
	}
	return got, failed
}

// sortKids orders children by plan key, then build number, newest first,
// and marks every run of a child plan but the newest as superseded.
func sortKids(kids []*TreeNode) {
	sort.SliceStable(kids, func(i, j int) bool {
		if kids[i].PlanKey != kids[j].PlanKey {
			return kids[i].PlanKey < kids[j].PlanKey
		}
		return kids[i].Build.Number > kids[j].Build.Number
	})
	for i := 1; i < len(kids); i++ {
		kids[i].Superseded = !kids[i].NotRun && kids[i].PlanKey == kids[i-1].PlanKey
	}
}

// treeGrow adds the children of n from the index, then theirs. path holds
// the builds from the root to n.
func treeGrow(n *TreeNode, idx map[string][]provider.Build, configured map[string][]string, depth, level int, path map[string]bool) {
	if depth > 0 && level >= depth {
		return
	}
	listed, has := configured[n.PlanKey]
	var kids []*TreeNode
	for _, b := range idx[n.Build.Key] {
		if has && !slices.Contains(listed, b.PlanKey) {
			continue
		}
		kids = append(kids, &TreeNode{PlanKey: b.PlanKey, Build: b})
	}
	for _, p := range listed {
		if !slices.ContainsFunc(kids, func(k *TreeNode) bool { return k.PlanKey == p }) {
			kids = append(kids, &TreeNode{PlanKey: p, NotRun: true})
		}
	}
	sortKids(kids)
	n.Children = kids
	for _, k := range kids {
		if k.NotRun {
			continue
		}
		if path[k.Build.Key] {
			k.Loop = true
			continue
		}
		path[k.Build.Key] = true
		treeGrow(k, idx, configured, depth, level+1, path)
		delete(path, k.Build.Key)
	}
}

// treeDetails reads every build node below the root with GetBuild, for its
// stages, jobs and failed tests; known builds are reused, and one whose
// read failed warns without a second read.
func (s *Service) treeDetails(ctx context.Context, tr *treeTracker, root *TreeNode, known map[string]knownBuild) []string {
	var nodes []*TreeNode
	root.Walk(func(n *TreeNode, depth int) {
		if depth > 0 && !n.NotRun && !n.Loop {
			nodes = append(nodes, n)
		}
	})
	warnings := make([]string, len(nodes))
	reads := 0
	for _, n := range nodes {
		if _, ok := known[n.Build.Key]; !ok {
			reads++
		}
	}
	tr.add(treeBuilds, reads)
	var wg sync.WaitGroup
	sem := make(chan struct{}, treeFetch)
	for i, n := range nodes {
		if k, ok := known[n.Build.Key]; ok {
			if k.err == nil {
				n.Build = k.b
			} else if ctx.Err() == nil {
				warnings[i] = fmt.Sprintf("%s: its stages could not be read: %s", n.Build.Key, describeErr(k.err))
			}
			continue
		}
		wg.Add(1)
		go func(i int, n *TreeNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := s.getBuild(ctx, n.Build.Key)
			tr.done(treeBuilds)
			if err != nil {
				if ctx.Err() == nil {
					warnings[i] = fmt.Sprintf("%s: its stages could not be read: %s", n.Build.Key, describeErr(err))
				}
				return
			}
			n.Build = b
		}(i, n)
	}
	wg.Wait()
	s.markQueued(ctx, root)
	return slices.DeleteFunc(warnings, func(w string) bool { return w == "" })
}

// treePoll is the time between two refreshes of a watched tree; treeTries
// is how many failed refreshes in a row end the watch.
// treeQuiet is how long ago the last build of a finished tree must have
// ended for the tree to settle (see settle): Bamboo queued any children long
// since. It is well past treePoll so a skewed server clock cannot cut a watch
// short. The watch, the pin, the cache and the saved trees all use it.
const (
	treePoll  = 10 * time.Second
	treeTries = pollTries
	treeQuiet = time.Minute
)

// TreeEventType names a step of a watched tree.
type TreeEventType string

const (
	TreeLoading TreeEventType = "loading" // the first refresh is still reading; Progress says how far
	TreeUpdate  TreeEventType = "update"  // the tree changed (always sent for the first refresh)
	TreeDone    TreeEventType = "done"    // every build finished and nothing new appeared; last event
	TreeError   TreeEventType = "error"   // refreshes kept failing; last event
)

// TreeEvent is one step of a watched tree.
type TreeEvent struct {
	Type     TreeEventType
	Time     time.Time
	Tree     Tree
	Progress TreeProgress // for TreeLoading
	Err      error
}

// WatchTree refreshes the tree of key every treePoll and emits it when it
// changed. It ends on the first settled tree (see settle), since Bamboo
// queues children a moment after their parent ends.
// Until the first tree, it sends TreeLoading events saying how far the
// search got; o.OnProgress is not called. Ending ctx stops watching; no
// build is stopped.
func (s *Service) WatchTree(ctx context.Context, key string, o TreeOptions) <-chan TreeEvent {
	w := &treeWatch{s: s, ch: make(chan TreeEvent, 4), key: key, o: o, done: map[string]provider.Build{}}
	go func() {
		defer close(w.ch)
		for w.refresh(ctx) {
			select {
			case <-ctx.Done():
				return
			case <-s.Clock.After(treePoll):
			}
		}
	}()
	return w.ch
}

// treeWatch is the state WatchTree keeps between refreshes.
type treeWatch struct {
	s   *Service
	ch  chan TreeEvent
	key string
	o   TreeOptions

	done       map[string]provider.Build // finished builds, not read again
	scan       *treeScan                 // nil until the first tree
	noProgress bool                      // Bamboo has no build estimates
	last       string                    // signature of the last tree sent
	sess       pollSession               // the shared rule for a failed refresh
}

// send emits e unless ctx ends first, and reports whether it did.
func (w *treeWatch) send(ctx context.Context, e TreeEvent) bool {
	e.Time = w.s.Clock.Now()
	select {
	case w.ch <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// options are the tree options for the next refresh. The first refresh
// is the slow one: it says how far it got. A full channel drops the
// snapshot rather than hold up the load; a newer one follows.
func (w *treeWatch) options() TreeOptions {
	ro := w.o
	ro.track = nil
	if w.scan == nil {
		ro.track = newTreeTracker(func(p TreeProgress) {
			select {
			case w.ch <- TreeEvent{Type: TreeLoading, Time: w.s.Clock.Now(), Progress: p}:
			default:
			}
		})
	}
	return ro
}

// refresh reads the tree once and sends what changed. It reports whether
// the watch goes on.
func (w *treeWatch) refresh(ctx context.Context) bool {
	t, next, err := w.s.buildTree(ctx, w.key, w.options(), w.done, w.scan)
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		return w.failed(ctx, err)
	}
	w.scan = next
	w.sess.ok()
	return w.update(ctx, t)
}

// failed counts a failed refresh through the shared pollSession.
func (w *treeWatch) failed(ctx context.Context, err error) bool {
	if !w.sess.fail(err) {
		w.send(ctx, TreeEvent{Type: TreeError, Err: err})
		return false
	}
	return true
}

// update records the finished builds of t, sends t if it changed, and
// ends the watch once t has settled.
func (w *treeWatch) update(ctx context.Context, t Tree) bool {
	t.Root.Walk(func(n *TreeNode, _ int) {
		if !n.NotRun && !n.Loop && TreeFinished(n.Build.State) {
			w.done[n.Build.Key] = n.Build
		}
	})
	w.s.estimateTree(ctx, t, &w.noProgress)
	sig := treeSignature(t)
	if sig != w.last {
		if !w.send(ctx, TreeEvent{Type: TreeUpdate, Tree: t}) {
			return false
		}
		w.last = sig
	}
	if t.Settled() {
		w.send(ctx, TreeEvent{Type: TreeDone, Tree: t})
		return false
	}
	return true
}

// estimateTree reads an estimate for each running build of t, on every
// refresh: Bamboo may have none yet when a build starts, or fail once.
func (s *Service) estimateTree(ctx context.Context, t Tree, unsupported *bool) {
	now := s.Clock.Now()
	t.Root.Walk(func(n *TreeNode, _ int) {
		if n.NotRun || n.Loop || n.Superseded || n.Build.State != provider.StateRunning {
			return
		}
		n.Progress, n.ProgressAt = s.estimate(ctx, n.Build, unsupported), now
	})
}

// treeSignature is what a watcher compares between refreshes: every node,
// its state, its place in the queue, whether it has an estimate and its
// stages' states. A newer
// estimate alone is no change; a live view moves the bars on by itself.
func treeSignature(t Tree) string {
	var b strings.Builder
	t.Root.Walk(func(n *TreeNode, depth int) {
		fmt.Fprintf(&b, "%d %s %s %s %d/%d %t %t %t", depth, n.PlanKey, n.Build.Key, n.Build.State, n.Build.QueuePosition, n.Build.QueueLength, n.NotRun, n.Loop, n.Progress.Valid)
		if w := n.Build.Why; w != nil {
			fmt.Fprintf(&b, " why=%s/%d/%d", w.Case, w.Count, w.Ahead)
		}
		for _, st := range n.Build.Stages {
			fmt.Fprintf(&b, " %s=%s", st.Name, st.State)
		}
		b.WriteByte('\n')
	})
	return b.String()
}
