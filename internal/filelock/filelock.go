// Package filelock holds an operating-system lock on a file: flock, and
// LockFileEx on Windows. The system drops it when the process ends, so a bam
// that was killed never leaves a lock that blocks the next one.
//
// A lock file is removed on release. A taker may then hold the lock of a file
// that is gone, so it looks again at the path after locking, and takes the
// file that is there now (docs/models/FileLock.tla).
package filelock

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Wait is how long a writer waits for another bam's read and write of a file,
// which take milliseconds.
const Wait = 5 * time.Second

const retry = 5 * time.Millisecond

// refused bounds the retries of a transient refusal, which Windows also gives
// for a folder that will never allow the file.
const refused = time.Second

// ErrBusy means another holder has the lock.
var ErrBusy = errors.New("another bam process holds the lock")

// Lock is a held lock.
type Lock struct {
	f    *os.File
	path string
}

// Beside is the lock file of the file at path: hidden, in the same folder.
func Beside(path string) string {
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".lock")
}

// Acquire takes the exclusive lock of the lock file at path, creating the file
// and its folder. It tries for wait, then returns ErrBusy.
func Acquire(path string, wait time.Duration) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	start := time.Now()
	for {
		l, err := try(path)
		spent := time.Since(start)
		if err == nil || !retryable(err) || spent > wait || (transient(err) && spent > refused) {
			return l, err
		}
		time.Sleep(retry)
	}
}

// try takes the lock if it is free. It returns errGone when the file it locked
// was removed meanwhile, which Acquire retries.
func try(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	opened()
	if err := lockFile(f, true); err != nil {
		_ = f.Close()
		return nil, err
	}
	if !still(f, path) {
		_ = f.Close()
		return nil, errGone
	}
	return &Lock{f: f, path: path}, nil
}

// opened runs between opening the lock file and locking it, where another
// holder can remove it; a test releases one there.
var opened = func() {}

var errGone = errors.New("the lock file was removed while being taken")

func retryable(err error) bool {
	return errors.Is(err, ErrBusy) || errors.Is(err, errGone) || transient(err)
}

// still reports whether path names the open file f.
func still(f *os.File, path string) bool {
	held, err := f.Stat()
	if err != nil {
		return false
	}
	now, err := os.Stat(path)
	return err == nil && os.SameFile(held, now)
}

// Held reports whether someone holds the lock at path, without taking it.
// Its probe shares the lock with other probes, and an Acquire that meets one
// waits it out.
func Held(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return errors.Is(lockFile(f, false), ErrBusy)
}

// Current reports whether the path still names the locked file. Only a
// writer that takes no operating-system lock, an older bam, can change that.
func (l *Lock) Current() bool { return still(l.f, l.path) }

// Write replaces what the lock file says about its holder.
func (l *Lock) Write(data []byte) error {
	if err := l.f.Truncate(0); err != nil {
		return err
	}
	_, err := l.f.WriteAt(data, 0)
	return err
}

// Read returns what the lock file says: its last holder's Write, when that
// holder did not release it.
func (l *Lock) Read() ([]byte, error) {
	return io.ReadAll(io.NewSectionReader(l.f, 0, 1<<20))
}

// Release removes the lock file and drops the lock. It is safe to call on nil
// and more than once.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	release(l.f, l.path)
	l.f = nil
}

// Close drops the lock and leaves the lock file and what it says, for a taker
// that decides not to use the lock.
func (l *Lock) Close() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Close()
	l.f = nil
}

// Do runs fn while holding the lock beside every file in paths, so what fn
// reads and then writes is not changed by another bam in between. The locks
// are taken in one order, so two callers never wait for each other. Where the
// folder refuses the lock file, fn runs without it: nothing can be written
// there, and fn's own write says so.
func Do(wait time.Duration, fn func() error, paths ...string) error {
	paths = slices.Compact(slices.Sorted(slices.Values(paths)))
	for _, p := range paths {
		l, err := Acquire(Beside(p), wait)
		switch {
		case errors.Is(err, fs.ErrPermission) || readOnly(err):
			continue
		case err != nil:
			return &Error{Path: p, Err: err}
		}
		defer l.Release()
	}
	return fn()
}

// Error is a file whose lock could not be taken.
type Error struct {
	Path string
	Err  error
}

func (e *Error) Error() string { return "cannot lock " + e.Path + ": " + e.Err.Error() }

// Unwrap is why.
func (e *Error) Unwrap() error { return e.Err }
