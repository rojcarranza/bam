package app

import (
	"encoding/json"
	"time"

	"github.com/rojcarranza/bam/internal/atomicfile"
	"github.com/rojcarranza/bam/internal/filelock"
)

// LockState is what a set's lock file says about the process that holds it.
type LockState int

const (
	// LockFree: no lock file.
	LockFree LockState = iota
	// LockMine: this process holds it.
	LockMine
	// LockLive: another process holds it, or one on another computer, whose
	// liveness bam cannot check.
	LockLive
	// LockStale: a bam on this computer wrote it and is gone.
	LockStale
)

// LockHolder is who a lock file names.
type LockHolder struct {
	PID   int
	Host  string
	Since time.Time
}

// LockOf says who holds a lock without taking it.
func (s *SetStore) LockOf(name string) (LockState, LockHolder) {
	p := s.lockPath(name)
	data, err := atomicfile.Read(p)
	if err != nil {
		return LockFree, LockHolder{}
	}
	var info lockInfo
	if json.Unmarshal(data, &info) != nil {
		if filelock.Held(p) { // taken and not written yet
			return LockLive, LockHolder{}
		}
		return LockFree, LockHolder{}
	}
	h := LockHolder{PID: info.PID, Host: info.Host, Since: info.Since}
	me, _ := s.Host()
	switch {
	case info.Host != me:
		return LockLive, h
	case filelock.Held(p):
		if info.PID == s.PID() {
			return LockMine, h
		}
		return LockLive, h
	case info.OSLock:
		return LockStale, h
	case info.PID == s.PID():
		return LockMine, h
	case s.Alive != nil && !s.Alive(info.PID):
		return LockStale, h
	}
	return LockLive, h
}

// LockOfTrain is LockOf for repo's train, one an older release or a bam with
// another state folder runs included.
func (s *SetStore) LockOfTrain(repo, set string) (LockState, LockHolder) {
	st, h := s.LockOf(TrainLockName(repo, set))
	if st == LockFree || st == LockStale {
		if _, held, ok := s.olderHolder(repo, set); ok {
			return LockLive, LockHolder{PID: held.PID, Host: held.Host, Since: held.Since}
		}
		if p, ok := s.repoLockPath(repo, set); ok && filelock.Held(p) {
			held, _ := readLockInfo(p)
			return LockLive, LockHolder{PID: held.PID, Host: held.Host, Since: held.Since}
		}
	}
	return st, h
}

// SetLife is where a set run stands, from its record and its lock together.
type SetLife string

const (
	LifeNone             SetLife = "never_run"         // the set has no run yet
	LifeRunningHere      SetLife = "running_here"      // recorded running, this process holds the lock
	LifeRunningElsewhere SetLife = "running_elsewhere" // recorded running, another bam holds the lock
	LifeAbandoned        SetLife = "abandoned"         // recorded running, nobody holds the lock: its terminal closed or it crashed
	LifeInterrupted      SetLife = "interrupted"
	LifeTimedOut         SetLife = "timed_out"
	LifeFailed           SetLife = "failed"
	LifeSuccessful       SetLife = "successful"
)

// Life is the one answer to "is this set run alive": rec is the set's newest
// run and lock the state of the set's lock.
func Life(rec SetRecord, lock LockState) SetLife {
	switch rec.Status {
	case SetRunning:
		switch lock {
		case LockMine:
			return LifeRunningHere
		case LockLive:
			return LifeRunningElsewhere
		}
		return LifeAbandoned
	case SetInterrupted:
		return LifeInterrupted
	case SetTimedOut:
		return LifeTimedOut
	case SetFailed:
		return LifeFailed
	}
	return LifeSuccessful
}

// SetActions is what a person may start on a set.
type SetActions struct {
	Run    bool // start a new run
	Resume bool // continue the run
	Rerun  bool // restart the run's failed builds
}

// Actions is the one table of what the set offers: nothing while any bam
// holds its lock, else resume for a run that stopped short (an abandoned one
// included) and rerun for a failed one. lock is the set's lock state.
func Actions(life SetLife, lock LockState) SetActions {
	if lock == LockMine || lock == LockLive {
		return SetActions{}
	}
	a := SetActions{Run: true}
	switch life {
	case LifeAbandoned, LifeInterrupted, LifeTimedOut:
		a.Resume = true
	case LifeFailed:
		a.Rerun = true
	}
	return a
}

// Resumable is whether the run stopped short: its status says resume may
// apply, the lock then decides (Actions). A live lock still refuses it.
func (r SetRecord) Resumable() bool {
	return r.Status == SetRunning || r.Status == SetInterrupted || r.Status == SetTimedOut
}
