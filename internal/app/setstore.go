package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/rojcarranza/bam/internal/atomicfile"
	"github.com/rojcarranza/bam/internal/errs"
	"github.com/rojcarranza/bam/internal/filelock"
	"github.com/rojcarranza/bam/internal/provider"
)

// SetStatus is where a set run stands.
type SetStatus string

const (
	SetRunning     SetStatus = "running"
	SetSuccessful  SetStatus = "successful"
	SetFailed      SetStatus = "failed"
	SetInterrupted SetStatus = "interrupted"
	SetTimedOut    SetStatus = "timed_out"
)

// SetRecord is one run of a set as bam remembers it. It holds no variable
// values: VarNames keeps only the names given with --var, so resume can ask
// for them again.
type SetRecord struct {
	Version    int           `json:"version"`
	ID         string        `json:"id"`
	Set        string        `json:"set"`
	File       string        `json:"file,omitempty"` // the train file's absolute path; empty for a configured set
	Origin     string        `json:"origin"`
	Repo       string        `json:"repo"`
	StartedAt  time.Time     `json:"started_at"`
	FinishedAt *time.Time    `json:"finished_at,omitempty"`
	Status     SetStatus     `json:"status"`
	VarNames   []string      `json:"var_names"`
	Stages     []StageRecord `json:"stages"`
}

// StageRecord is one stage of a recorded set run.
type StageRecord struct {
	Runs []RunRecord `json:"runs"`
}

// RunRecord is one run of a stage. BuildKey is empty until it triggered.
type RunRecord struct {
	Target   string         `json:"target"`
	Name     string         `json:"name,omitempty"` // run name, preset[k=v,…] for a matrix run; empty in records written before names
	PlanKey  string         `json:"plan_key"`
	BuildKey string         `json:"build_key"`
	State    provider.State `json:"state"`
	Reruns   int            `json:"reruns"` // how many times bam restarted this run's build
	Error    string         `json:"error,omitempty"`
	// Restart is set by bam set rerun --failed on a run whose build Bamboo
	// has to restart, and cleared once that restart is counted. Saved with
	// the record, so an interrupted rerun still restarts it on resume.
	// Records written before it have none and read as not due.
	Restart bool `json:"restart,omitempty"`
	// TriggerSent is saved before a trigger goes out and cleared by its
	// answer. Set without a build key, a build may be running that bam never
	// learned about.
	TriggerSent *time.Time `json:"trigger_sent_at,omitempty"`
}

// RunPhase is where one run of a set stands. It is derived from the record's
// fields by Phase, so records written by older versions read the same way.
type RunPhase int

const (
	RunPending     RunPhase = iota // no build yet and nothing failed
	RunStarted                     // a build exists and its end is not known
	RunEnded                       // the build reached a final state
	RunStartFailed                 // triggering the build failed: there is none
	RunWatchFailed                 // watching or restarting the build failed
	RunRestartDue                  // rerun --failed marked it; Bamboo has not restarted it yet
)

func (p RunPhase) String() string {
	return [...]string{"pending", "started", "ended", "start failed", "watch failed", "restart due"}[p]
}

// Phase is the one answer to where this run stands.
func (r RunRecord) Phase() RunPhase {
	switch {
	case r.Restart && r.BuildKey != "":
		return RunRestartDue
	case r.Error != "" && r.BuildKey == "":
		return RunStartFailed
	case r.Error != "":
		return RunWatchFailed
	case r.State.Finished():
		return RunEnded
	case r.BuildKey != "":
		return RunStarted
	}
	return RunPending
}

// Settled is whether the run needs no more work on resume: its end is known.
func (p RunPhase) Settled() bool {
	return p == RunEnded || p == RunStartFailed || p == RunWatchFailed
}

const setIDTime = "20060102T150405Z"

// NewSetID names one run of a set by its start time in UTC.
func NewSetID(set string, now time.Time) string { return set + "-" + now.UTC().Format(setIDTime) }

// SetStore keeps one record per set run in Dir ($XDG_STATE_HOME/bam/sets),
// plus the lock files of the runs in progress.
type SetStore struct {
	Dir  string
	Host func() (string, error)
	PID  func() int
	// Alive says whether a process on this computer runs. It is asked only
	// about a lock an older release left; nil counts every process as alive,
	// so no such lock is taken for stale.
	Alive func(pid int) bool
	// RepoLock also locks a train inside its repository's folder, set on
	// Windows and WSL: Git Bash and WSL keep separate Dirs and name one folder
	// by different paths, and the folder is all they share.
	RepoLock bool
}

func (s *SetStore) path(id string) string { return filepath.Join(s.Dir, id+".json") }

// Save writes a record atomically.
func (s *SetStore) Save(r SetRecord) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(s.path(r.ID), data, 0o600)
}

// Load reads one record.
func (s *SetStore) Load(id string) (SetRecord, error) {
	var r SetRecord
	data, err := atomicfile.Read(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		if err := s.notAFolder(); err != nil {
			return r, err
		}
		return r, errs.Usagef("no set run %q", id).WithTry("bam set status").Wrap(errs.ErrNotFound)
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return r, errs.Configf("set record %s is corrupt", s.path(id)).Wrap(err)
	}
	return r, nil
}

// notAFolder is the error for a file where Dir should be. Windows answers "not
// found" for it, which would read as no run ever recorded.
func (s *SetStore) notAFolder() error {
	if fi, err := os.Stat(s.Dir); err == nil && !fi.IsDir() {
		return &fs.PathError{Op: "read", Path: s.Dir, Err: errors.New("not a folder")}
	}
	return nil
}

// all returns every readable record, newest first. Corrupt files are skipped.
func (s *SetStore) all() ([]SetRecord, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, s.notAFolder()
	}
	if err != nil {
		return nil, err
	}
	var out []SetRecord
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		if r, err := s.Load(id); err == nil {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out, nil
}

// History is every record of repo, of set when set is not empty, newest first.
func (s *SetStore) History(repo, set string) ([]SetRecord, error) {
	all, err := s.all()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(r SetRecord) bool { return r.Repo != repo || (set != "" && r.Set != set) }), nil
}

// TrainFiles lists the train files that runs of repo were started from and
// that still exist, newest run first, each once. An empty repo means every
// recorded run, whatever folder it started in, except runs of the folders skip
// accepts (nil skips none).
func (s *SetStore) TrainFiles(repo string, skip func(repo string) bool) ([]string, error) {
	recs, err := s.all()
	if err == nil && repo != "" {
		recs, err = s.History(repo, "")
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range recs {
		if r.File == "" || slices.Contains(out, r.File) || (skip != nil && skip(r.Repo)) {
			continue
		}
		if _, err := os.Stat(r.File); err == nil {
			out = append(out, r.File)
		}
	}
	return out, nil
}

// Repos lists the folders recorded set runs started in, each once.
func (s *SetStore) Repos() ([]string, error) {
	recs, err := s.all()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range recs {
		if r.Repo != "" && !slices.Contains(out, r.Repo) {
			out = append(out, r.Repo)
		}
	}
	return out, nil
}

// Latest is the newest record of repo, of set when set is not empty, that
// match accepts (nil accepts every record).
func (s *SetStore) Latest(repo, set string, match func(SetRecord) bool) (SetRecord, bool, error) {
	recs, err := s.History(repo, set)
	if err != nil {
		return SetRecord{}, false, err
	}
	for _, r := range recs {
		if match == nil || match(r) {
			return r, true, nil
		}
	}
	return SetRecord{}, false, nil
}

// IDs lists every record id, newest first.
func (s *SetStore) IDs() ([]string, error) {
	all, err := s.all()
	ids := make([]string, 0, len(all))
	for _, r := range all {
		ids = append(ids, r.ID)
	}
	return ids, err
}

// Prune deletes the records of repo's set beyond the newest keep. Other sets'
// and other repositories' records are left alone, and so is one a bam holds.
func (s *SetStore) Prune(repo, set string, keep int) error {
	recs, err := s.History(repo, set)
	if err != nil {
		return err
	}
	for i := keep; i < len(recs); i++ {
		if err := s.remove(recs[i].ID); err != nil {
			return err
		}
	}
	return nil
}

// remove deletes one record while holding its lock, unless a bam has it.
func (s *SetStore) remove(id string) error {
	if st, _ := s.LockOf(id); st == LockLive || st == LockMine {
		return nil
	}
	l, err := filelock.Acquire(s.lockPath(id), 0)
	if errors.Is(err, filelock.ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer l.Release()
	if err := os.Remove(s.path(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// TrainLockName names the lock of one repository's train, so that trains of
// the same name in two repositories run independently.
func TrainLockName(repo, set string) string {
	sum := sha256.Sum256([]byte(repoFolder(repo)))
	return set + "." + hex.EncodeToString(sum[:6])
}

// repoFolder is the folder repo names, links resolved: a shell that entered
// through a link passes the link's path, and it is still one repository.
func repoFolder(repo string) string {
	if dir, err := filepath.EvalSymlinks(repo); err == nil {
		return dir
	}
	return repo
}

func (s *SetStore) lockPath(name string) string { return filepath.Join(s.Dir, name+".lock") }

// SetLock is held while a set runs, so two terminals never trigger the same
// train. The operating system holds its files' locks and drops them when the
// process ends; the files say who holds them.
type SetLock struct{ locks []*filelock.Lock }

type lockInfo struct {
	PID   int       `json:"pid"`
	Host  string    `json:"host"`
	Since time.Time `json:"since"`
	// OSLock says the writer holds an operating-system lock on the file, so a
	// free lock means it is gone. Older releases wrote none.
	OSLock bool `json:"os_lock,omitempty"`
}

// SetLockOptions are how a set run takes its lock.
type SetLockOptions struct {
	Force bool // take over a lock bam cannot check (SetStore.Lock)
}

// setKeep is how many records of one set are kept.
const setKeep = 20

// probeWait outlasts another bam looking whether a lock is held.
const probeWait = 200 * time.Millisecond

// Lock takes <name>.lock for every name, or fails naming the holder. A lock
// whose holder on this computer is gone is taken over. force also takes a lock
// bam cannot check, one written on another computer or by an older release;
// it never takes one a running bam on this computer holds.
func (s *SetStore) Lock(names []string, force bool, now time.Time) (*SetLock, error) {
	l := &SetLock{}
	for _, name := range names {
		if err := s.add(l, name, force, now); err != nil {
			l.Release()
			return nil, err
		}
	}
	return l, nil
}

// lockData is what a lock file this bam holds says.
func (s *SetStore) lockData(now time.Time) ([]byte, error) {
	host, _ := s.Host()
	return json.Marshal(lockInfo{PID: s.PID(), Host: host, Since: now, OSLock: true})
}

func (s *SetStore) add(l *SetLock, name string, force bool, now time.Time) error {
	p := s.lockPath(name)
	host, _ := s.Host()
	data, err := s.lockData(now)
	if err != nil {
		return err
	}
	for {
		f, err := filelock.Acquire(p, probeWait)
		if errors.Is(err, filelock.ErrBusy) {
			held, _ := readLockInfo(p)
			if force && held.Host != "" && held.Host != host && os.Remove(p) == nil {
				force = false // once
				continue
			}
			return inProgress(p+" is held", held, "wait for it to finish, or stop that bam")
		}
		if err != nil {
			return err
		}
		var held lockInfo
		said, err := f.Read()
		if err == nil && json.Unmarshal(said, &held) == nil && !force && s.blocks(held, host) {
			f.Close()
			return inProgress(p+" is held", held, "pass --force if that process is gone")
		}
		if !f.Current() {
			f.Close() // an older release replaced the file while bam looked
			continue
		}
		if err := f.Write(data); err != nil {
			f.Release()
			return fmt.Errorf("write %s: %w", p, err)
		}
		l.locks = append(l.locks, f)
		return nil
	}
}

// blocks says whether what a free lock file says still refuses it: a holder
// whose end bam cannot tell from the free lock.
func (s *SetStore) blocks(held lockInfo, host string) bool {
	if held.Host != host {
		return true // another computer sharing this folder
	}
	return !held.OSLock && held.PID != s.PID() && (s.Alive == nil || s.Alive(held.PID))
}

func readLockInfo(p string) (lockInfo, error) {
	var info lockInfo
	data, err := atomicfile.Read(p)
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(data, &info)
}

func inProgress(why string, held lockInfo, try string) error {
	return errs.Usagef("set run in progress (pid %d on %s, since %s)", held.PID, held.Host, held.Since.Local().Format("15:04")).
		WithWhy(why).WithTry(try)
}

// Release removes the lock files and drops their locks. It is safe to call
// more than once.
func (l *SetLock) Release() {
	if l == nil {
		return
	}
	for _, f := range l.locks {
		f.Release()
	}
	l.locks = nil
}

// lockTrain takes the lock of repo's train set. A run of it an older release
// holds locks only that run's own file, so those are looked at too.
func (s *SetStore) lockTrain(repo, set string, force bool, now time.Time) (*SetLock, error) {
	l, err := s.Lock([]string{TrainLockName(repo, set)}, force, now)
	if err != nil {
		return nil, err
	}
	for {
		p, held, ok := s.olderHolder(repo, set)
		if !ok {
			break
		}
		if !force {
			l.Release()
			return nil, inProgress(p+" is held", held, "pass --force if that process is gone")
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			l.Release()
			return nil, err
		}
	}
	if err := s.addRepoLock(l, repo, set, now); err != nil {
		l.Release()
		return nil, err
	}
	return l, nil
}

// repoLockWait is long enough for filelock to tell a folder that refuses the
// lock file from a lock somebody holds.
const repoLockWait = time.Second

// repoLockPath is the lock of repo's train set inside the folder itself, out
// of sight in .git where that is a folder. There is none without RepoLock, or
// for a run whose folder is gone, which a lock must not create again.
func (s *SetStore) repoLockPath(repo, set string) (string, bool) {
	if fi, err := os.Stat(repo); !s.RepoLock || err != nil || !fi.IsDir() {
		return "", false
	}
	git := filepath.Join(repo, ".git")
	if fi, err := os.Stat(git); err == nil && fi.IsDir() {
		return filepath.Join(git, "bam-train-"+set+".lock"), true
	}
	return filepath.Join(repo, ".bam-train-"+set+".lock"), true
}

// addRepoLock takes the lock in repo's folder. Only the operating system's
// answer counts, never what the file says or --force: the two sides may name
// this computer differently, and a free lock means its holder is gone.
func (s *SetStore) addRepoLock(l *SetLock, repo, set string, now time.Time) error {
	p, ok := s.repoLockPath(repo, set)
	if !ok {
		return nil
	}
	data, err := s.lockData(now)
	if err != nil {
		return err
	}
	f, err := filelock.Acquire(p, repoLockWait)
	switch {
	case errors.Is(err, filelock.ErrBusy):
		held, _ := readLockInfo(p)
		return inProgress(p+" is held by a bam that keeps its state elsewhere, such as one in Git Bash or WSL",
			held, "wait for it to finish, or stop that bam")
	case filelock.Optional(err):
		return nil
	case err != nil:
		return err
	}
	if err := f.Write(data); err != nil {
		f.Release()
		return fmt.Errorf("write %s: %w", p, err)
	}
	l.locks = append(l.locks, f)
	return nil
}

// olderHolder finds a run of repo's train that an older release holds.
func (s *SetStore) olderHolder(repo, set string) (string, lockInfo, bool) {
	recs, _ := s.all()
	folder := repoFolder(repo)
	for _, r := range recs {
		if r.Set != set || repoFolder(r.Repo) != folder {
			continue
		}
		p := s.lockPath(r.ID)
		held, err := readLockInfo(p)
		if err != nil || held.OSLock {
			continue
		}
		if st, _ := s.LockOf(r.ID); st == LockLive {
			return p, held, true
		}
	}
	return "", lockInfo{}, false
}

// lockRecord takes the locks of a recorded run: its train's and its own.
func (s *SetStore) lockRecord(rec SetRecord, force bool, now time.Time) (*SetLock, error) {
	l, err := s.lockTrain(rec.Repo, rec.Set, force, now)
	if err != nil {
		return nil, err
	}
	if err := s.add(l, rec.ID, force, now); err != nil {
		l.Release()
		return nil, err
	}
	return l, nil
}

// lockRun takes the locks of a new run of repo's train and returns its id:
// base, or base with a number when a run started in the same second has it.
func (s *SetStore) lockRun(repo, set, base string, force bool, now time.Time) (string, *SetLock, error) {
	l, err := s.lockTrain(repo, set, force, now)
	if err != nil {
		return "", nil, err
	}
	for n := 1; ; n++ {
		id := base
		if n > 1 {
			id = fmt.Sprintf("%s-%d", base, n)
		}
		err := s.add(l, id, false, now)
		if errs.KindOf(err) == errs.KindUsage {
			continue // another repository's run has this id
		}
		if err != nil {
			l.Release()
			return "", nil, err
		}
		if _, err := os.Stat(s.path(id)); errors.Is(err, fs.ErrNotExist) {
			return id, l, nil
		}
		l.locks[len(l.locks)-1].Release()
		l.locks = l.locks[:len(l.locks)-1]
	}
}

// RunName is the run's name; a record written before run names existed
// names a run after its preset.
func (r RunRecord) RunName() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Target
}
