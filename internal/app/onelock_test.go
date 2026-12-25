package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/require"
)

// Intent: at most one bam holds a train, also when several take over the lock
// a dead one left.
func TestThreeBamsTakeOverOneDeadLock(t *testing.T) {
	dir := t.TempDir()
	host := func() (string, error) { return "laptop", nil }
	dead := map[int]bool{9: true}
	alive := func(pid int) bool { return !dead[pid] }
	bam := func(pid int) *SetStore {
		return &SetStore{Dir: dir, Host: host, PID: func() int { return pid }, Alive: alive}
	}
	names, now := []string{"release"}, time.Now()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "release.lock"), []byte(`{"pid":9,"host":"laptop"}`), 0o600))
	var others []error
	// Windows removes no open file, so TempDir needs every lock released.
	take := func(s *SetStore) error {
		l, err := s.Lock(names, false, now)
		if err == nil {
			t.Cleanup(l.Release)
		}
		return err
	}
	looks := 0
	b2 := bam(2)
	// One other bam arrives each time bam 2 asks whether a holder runs.
	b2.Alive = func(pid int) bool {
		was := alive(pid)
		if looks++; looks <= 2 {
			others = append(others, take(bam(2*looks-1)))
		}
		return was
	}
	err := take(b2)
	held := 0
	for _, e := range append(others, err) {
		if e == nil {
			held++
		}
	}
	require.NotEmpty(t, others)
	require.Equal(t, 1, held, "one bam holds the lock: %v / %v", err, others)
}

// Intent: a dead bam's lock never blocks, also one cut short while written.
func TestHalfWrittenLockDoesNotBlock(t *testing.T) {
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 },
		Alive: func(int) bool { return false }}
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "release.lock"), nil, 0o600))
	l, err := s.Lock([]string{"release"}, false, time.Now())
	require.NoError(t, err)
	l.Release()
}

// Intent: pruning is by repository and set.
func TestPruneLeavesAnotherRepositorysRuns(t *testing.T) {
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 }}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	old := SetRecord{Version: 1, ID: NewSetID("release", at), Set: "release", Repo: "/src/app-a", Status: SetInterrupted, StartedAt: at}
	require.NoError(t, s.Save(old))
	for i := 1; i <= 20; i++ {
		w := at.Add(time.Duration(i) * time.Hour)
		require.NoError(t, s.Save(SetRecord{Version: 1, ID: NewSetID("release", w), Set: "release", Repo: "/src/app-b", Status: SetSuccessful, StartedAt: w}))
	}
	require.NoError(t, s.Prune("/src/app-b", "release", setKeep))
	_, ok, err := s.Latest("/src/app-a", "release", nil)
	require.NoError(t, err)
	require.True(t, ok, "app-a's interrupted run is still there to resume")
}

// Intent: at most one bam holds a train, also one started through a link to
// the repository.
func TestATrainStartedThroughALinkIsTheSameTrain(t *testing.T) {
	repo, link := t.TempDir(), filepath.Join(t.TempDir(), "app")
	if err := os.Symlink(repo, link); err != nil {
		t.Skip("this account makes no symbolic links")
	}
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 }}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	_, held, err := s.lockRun(repo, "release", NewSetID("release", at), false, at)
	require.NoError(t, err)
	defer held.Release()
	_, _, err = s.lockRun(link, "release", NewSetID("release", at.Add(time.Minute)), false, at)
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
}

// Intent: a train lock is named by repository and set.
func TestATrainOfAnotherRepositoryRuns(t *testing.T) {
	a := setService(t, trainBamboo(nil))
	b := setService(t, trainBamboo(map[string]provider.State{"PROJ-BUILD": provider.StateSuccess, "PROJ-PROV12": provider.StateSuccess}))
	b.Sets = &SetStore{Dir: a.Sets.Dir, Host: a.Sets.Host, PID: func() int { return 77 }, Alive: func(int) bool { return true }}
	held, err := a.Sets.Lock([]string{TrainLockName(a.Config().RepoRoot, "release")}, false, a.Clock.Now())
	require.NoError(t, err)
	defer held.Release()
	require.NotEqual(t, a.Config().RepoRoot, b.Config().RepoRoot)
	b.Getenv = func(string) string { return "x" }
	p, err := b.PlanSet(context.Background(), "release", SetOptions{})
	require.NoError(t, err)
	_, ch, err := b.RunSet(context.Background(), p, SetLockOptions{})
	require.NoError(t, err)
	drain(ch)
}

// Intent: set status reads builds only from the server the run was on.
func TestSetStatusReadsNoBuildFromAnotherServer(t *testing.T) {
	fp := fakeBamboo()
	fp.Sequences = map[string][]provider.Build{"PROJ-BUILD-1": {{Key: "PROJ-BUILD-1", State: provider.StateFailed}}}
	svc := setService(t, fp)
	rec := saveRecord(t, svc, SetRecord{Origin: "https://bamboo.lab.example", Status: SetSuccessful, Stages: []StageRecord{
		{Runs: []RunRecord{{Target: "publish-specs", PlanKey: "PROJ-BUILD", BuildKey: "PROJ-BUILD-1", State: provider.StateSuccess}}}}})
	_, builds, err := svc.SetStatus(context.Background(), rec.ID)
	require.NoError(t, err)
	require.Empty(t, builds)
}

// Intent: no saved change is lost when two bams save the state file at once.
func TestStateSavesFromTwoBamsBothStay(t *testing.T) {
	for range 100 {
		s := &StateStore{Path: filepath.Join(t.TempDir(), "state.json")}
		var wg sync.WaitGroup
		for _, root := range []string{"/src/app-a", "/src/app-b"} {
			wg.Go(func() { require.NoError(t, s.SetLast(root, LastRecord{BuildKey: "PROJ-BUILD-1"})) })
		}
		wg.Wait()
		for _, root := range []string{"/src/app-a", "/src/app-b"} {
			_, ok, err := s.Last(root)
			require.NoError(t, err)
			require.True(t, ok, root)
		}
	}
}

// Intent: the same for the tree cache, which each bam also holds in memory.
func TestTreesSavedByTwoBamsBothStay(t *testing.T) {
	dir, now := t.TempDir(), time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a, b := &TreeStore{Dir: dir}, &TreeStore{Dir: dir}
	tree := func(key string) Tree {
		return Tree{Root: &TreeNode{PlanKey: "PROJ-BUILD", Build: provider.Build{Key: key, State: provider.StateSuccess}}}
	}
	_, _ = a.Get("https://bamboo.example.com", "PROJ-BUILD-1", now)
	_, _ = b.Get("https://bamboo.example.com", "PROJ-BUILD-2", now)
	a.Keep("https://bamboo.example.com", "PROJ-BUILD-1", tree("PROJ-BUILD-1"), now)
	b.Keep("https://bamboo.example.com", "PROJ-BUILD-2", tree("PROJ-BUILD-2"), now)
	for _, key := range []string{"PROJ-BUILD-1", "PROJ-BUILD-2"} {
		_, ok := (&TreeStore{Dir: dir}).Get("https://bamboo.example.com", key, now)
		require.True(t, ok, key)
	}
}

// Intent: the same for the agent job lists.
func TestAgentJobListsSavedByTwoBamsBothStay(t *testing.T) {
	s, now := &AgentJobStore{Dir: t.TempDir()}, time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	later, saved := now.Add(time.Minute), now.Add(2*time.Minute)
	s.Save("https://bamboo.example.com", map[string]agentJobs{
		"agent-1": {Read: later, Jobs: []string{"PROJ-BUILD-JOB1"}},
		"agent-2": {Read: later, Jobs: []string{"PROJ-PROV-JOB1"}},
	}, saved)
	// This one asked about agent-1 before the other did, and saves after it.
	s.Save("https://bamboo.example.com", map[string]agentJobs{"agent-1": {Read: now, Jobs: []string{"PROJ-BUILD-JOB2"}}}, saved)
	got := s.Load("https://bamboo.example.com", saved)
	require.Len(t, got, 2)
	require.Equal(t, []string{"PROJ-BUILD-JOB1"}, got["agent-1"].Jobs, "the later read stays")
}

// Intent: the same for which agent ran each job.
func TestJobAgentsAddedByTwoBamsBothStay(t *testing.T) {
	for range 100 {
		dir := t.TempDir()
		var wg sync.WaitGroup
		for _, job := range []string{"PROJ-BUILD-JOB1-1", "PROJ-PROV-JOB1-1"} {
			wg.Go(func() {
				(&JobAgentStore{Dir: dir}).Add("https://bamboo.example.com", map[string]string{job: "agent-1"})
			})
		}
		wg.Wait()
		require.Len(t, (&JobAgentStore{Dir: dir}).Load("https://bamboo.example.com"), 2)
	}
}

// Intent: at most one bam holds a train, also when an older release runs it:
// that one locks no more than its run's own file under this name.
func TestAnOlderReleasesRunHoldsItsTrain(t *testing.T) {
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 },
		Alive: func(int) bool { return true }}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	id := NewSetID("release", at)
	require.NoError(t, s.Save(SetRecord{Version: 1, ID: id, Set: "release", Repo: "/src/app", Status: SetRunning, StartedAt: at}))
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, id+".lock"), []byte(`{"pid":9,"host":"laptop"}`), 0o600))

	_, _, err := s.lockRun("/src/app", "release", NewSetID("release", at.Add(time.Minute)), false, at)
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	st, _ := s.LockOfTrain("/src/app", "release")
	require.Equal(t, LockLive, st)

	_, l, err := s.lockRun("/src/app", "release", NewSetID("release", at.Add(time.Minute)), true, at)
	require.NoError(t, err, "--force takes a lock bam cannot check")
	l.Release()
}

// Intent: trains of one name in two repositories run independently, so two
// started in the same second must not share a record.
func TestRunsStartedInTheSameSecondGetTheirOwnRecords(t *testing.T) {
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 }}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	base := NewSetID("release", at)
	a, la, err := s.lockRun("/src/app-a", "release", base, false, at)
	require.NoError(t, err)
	defer la.Release()
	b, lb, err := s.lockRun("/src/app-b", "release", base, false, at)
	require.NoError(t, err)
	defer lb.Release()
	require.Equal(t, base, a)
	require.Equal(t, base+"-2", b)

	require.NoError(t, s.Save(SetRecord{Version: 1, ID: base, Set: "release", Repo: "/src/app-a", StartedAt: at}))
	la.Release()
	lb.Release()
	c, lc, err := s.lockRun("/src/app-b", "release", base, false, at)
	require.NoError(t, err)
	defer lc.Release()
	require.Equal(t, base+"-2", c, "a finished run keeps its record")
}

// seenClock reads the time after another bam saved an agent it saw, which is
// after this one read the remembered names.
type seenClock struct {
	*fakeClock
	meanwhile func()
}

func (c *seenClock) Now() time.Time {
	if f := c.meanwhile; f != nil {
		c.meanwhile = nil
		f()
	}
	return c.fakeClock.Now()
}

// Intent: no saved change is lost, also the names of your agents bam remembers.
func TestAgentNamesAnotherBamSavedMeanwhileStay(t *testing.T) {
	p := fakeBamboo()
	p.AgentList = []provider.Agent{agent("team-a-agent-0", true, true, false)}
	svc := newService(t, p)
	svc.Config().Project.Agents = starts
	clock := &seenClock{fakeClock: newClock()}
	clock.meanwhile = func() {
		require.NoError(t, (&StateStore{Path: svc.State.Path}).UpdateSeenAgents(svc.Origin, func(map[string]time.Time) map[string]time.Time {
			return map[string]time.Time{"team-a-agent-9": clock.fakeClock.Now()}
		}))
	}
	svc.Clock = clock
	svc.myAgents(p.AgentList)

	seen, err := svc.State.SeenAgents(svc.Origin)
	require.NoError(t, err)
	require.Contains(t, seen, "team-a-agent-9")
	require.Contains(t, seen, "team-a-agent-0")
}

// Intent: --force is one way out of every lock an older release left on a
// train.
func TestForceFreesEveryLockAnOlderReleaseLeft(t *testing.T) {
	s := &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return "laptop", nil }, PID: func() int { return 1 }}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := range 2 {
		started := at.Add(time.Duration(i) * time.Minute)
		id := NewSetID("release", started)
		require.NoError(t, s.Save(SetRecord{Version: 1, ID: id, Set: "release", Repo: "/src/app", Status: SetRunning, StartedAt: started}))
		require.NoError(t, os.WriteFile(filepath.Join(s.Dir, id+".lock"), []byte(`{"pid":9,"host":"laptop"}`), 0o600))
	}
	_, l, err := s.lockRun("/src/app", "release", NewSetID("release", at.Add(time.Hour)), true, at)
	require.NoError(t, err)
	l.Release()
	st, _ := s.LockOfTrain("/src/app", "release")
	require.Equal(t, LockFree, st)
}

// shells are a Git Bash bam and a WSL bam on one repository folder: each keeps
// its own state folder, and the two need not name the computer alike.
func shells(t *testing.T) (repo string, gitBash, wsl *SetStore) {
	t.Helper()
	repo = t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(repo, ".git"), 0o755))
	bam := func(host string, pid int) *SetStore {
		return &SetStore{Dir: t.TempDir(), Host: func() (string, error) { return host, nil }, PID: func() int { return pid },
			RepoLock: true}
	}
	return repo, bam("LAPTOP", 1), bam("laptop", 2)
}

// Intent: a train run from Git Bash and the same repository's train run from
// WSL never both trigger builds: not with --force either, and the other side's
// screen says it runs.
func TestForceLeavesTheOtherShellsTrain(t *testing.T) {
	repo, gitBash, wsl := shells(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	_, held, err := gitBash.lockRun(repo, "release", NewSetID("release", at), false, at)
	require.NoError(t, err)
	defer held.Release()

	_, _, err = wsl.lockRun(repo, "release", NewSetID("release", at), true, at)
	require.Equal(t, errs.KindUsage, errs.KindOf(err))
	st, by := wsl.LockOfTrain(repo, "release")
	require.Equal(t, LockLive, st)
	require.Equal(t, 1, by.PID)

	held.Release()
	st, _ = wsl.LockOfTrain(repo, "release")
	require.Equal(t, LockFree, st)
}

// Intent: a dead bam's lock never blocks, also one the other shell's bam left
// in the repository under another spelling of the computer's name.
func TestTheOtherShellsDeadLockDoesNotBlock(t *testing.T) {
	repo, _, wsl := shells(t)
	left := filepath.Join(repo, ".git", "bam-train-release.lock")
	require.NoError(t, os.WriteFile(left, []byte(`{"pid":9,"host":"LAPTOP","os_lock":true}`), 0o600))
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	_, l, err := wsl.lockRun(repo, "release", NewSetID("release", at), false, at)
	require.NoError(t, err)
	l.Release()
	require.NoFileExists(t, left)
}

// Intent: a lock never stops a run that could go ahead: resuming a run whose
// repository was deleted must not create the folder again, and a folder that
// takes no lock file runs as before.
func TestARepositoryThatTakesNoLockStillRuns(t *testing.T) {
	_, gitBash, _ := shells(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	gone := filepath.Join(t.TempDir(), "gone")
	_, l, err := gitBash.lockRun(gone, "release", NewSetID("release", at), false, at)
	require.NoError(t, err)
	l.Release()
	require.NoDirExists(t, gone)

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("this account writes in a read-only folder")
	}
	fixed := t.TempDir()
	require.NoError(t, os.Chmod(fixed, 0o500))
	t.Cleanup(func() { _ = os.Chmod(fixed, 0o700) })
	_, l, err = gitBash.lockRun(fixed, "release", NewSetID("release", at.Add(time.Minute)), false, at)
	require.NoError(t, err)
	l.Release()
}
