package app

import (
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
	// Alive says whether a process on this computer runs; nil counts every
	// process as alive, so no lock is ever taken for stale.
	Alive func(pid int) bool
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
	data, err := os.ReadFile(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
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

// all returns every readable record, newest first. Corrupt files are skipped.
func (s *SetStore) all() ([]SetRecord, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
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

// Prune deletes set's records beyond the newest keep. Other sets' records
// are left alone.
func (s *SetStore) Prune(set string, keep int) error {
	all, err := s.all()
	if err != nil {
		return err
	}
	n := 0
	for _, r := range all {
		if r.Set != set {
			continue
		}
		if n++; n > keep {
			if err := os.Remove(s.path(r.ID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// SetLock is held while a set runs, so two terminals never trigger the same
// train.
type SetLock struct{ paths []string }

type lockInfo struct {
	PID   int       `json:"pid"`
	Host  string    `json:"host"`
	Since time.Time `json:"since"`
}

// Lock creates <name>.lock for every name, or fails naming the holder. With
// force it replaces any lock file; a lock whose process on this computer is gone is replaced without it.
func (s *SetStore) Lock(names []string, force bool, now time.Time) (*SetLock, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	host, _ := s.Host()
	data, err := json.Marshal(lockInfo{PID: s.PID(), Host: host, Since: now})
	if err != nil {
		return nil, err
	}
	l := &SetLock{}
	for _, name := range names {
		p := filepath.Join(s.Dir, name+".lock")
		if force {
			_ = os.Remove(p)
		} else {
			s.dropStale(p)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			l.Release()
			var held lockInfo
			if b, rerr := os.ReadFile(p); rerr == nil {
				_ = json.Unmarshal(b, &held)
			}
			return nil, errs.Usagef("set run in progress (pid %d on %s, since %s)", held.PID, held.Host, held.Since.Local().Format("15:04")).
				WithWhy(p + " exists").WithTry("pass --force if that process is gone")
		}
		if err != nil {
			l.Release()
			return nil, err
		}
		_, werr := f.Write(data)
		cerr := f.Close()
		l.paths = append(l.paths, p)
		if werr != nil || cerr != nil {
			l.Release()
			return nil, fmt.Errorf("write %s: %w", p, errors.Join(werr, cerr))
		}
	}
	return l, nil
}

// Release removes the lock files. It is safe to call more than once. After a
// --force takeover it also removes the new holder's files; a takeover means
// this holder was gone, so that cannot happen while both run.
func (l *SetLock) Release() {
	if l == nil {
		return
	}
	for _, p := range l.paths {
		_ = os.Remove(p)
	}
	l.paths = nil
}

// RunName is the run's name; a record written before run names existed
// names a run after its preset.
func (r RunRecord) RunName() string {
	if r.Name != "" {
		return r.Name
	}
	return r.Target
}
