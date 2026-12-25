//go:build !windows

package filelock

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// openLock opens the lock file for writing, creating it. On a Windows drive
// under WSL, one that a Git Bash bam holds still opens for reading and refuses
// writing: that bam is its holder, whom flock cannot see.
func openLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if errors.Is(err, fs.ErrPermission) && readable(path) {
		return nil, ErrBusy
	}
	return f, err
}

func readable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func held(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if errors.Is(lockFile(f, false), ErrBusy) {
		return true
	}
	w, err := os.OpenFile(path, os.O_RDWR, 0)
	if err == nil {
		_ = w.Close()
	}
	return errors.Is(err, fs.ErrPermission)
}

// passes reports a refused open to try again before believing it: the Git Bash
// bam that refused it may have removed its lock file before openLock looked.
func passes(err error) bool { return errors.Is(err, fs.ErrPermission) }

// lockFile takes f's lock without waiting. flock belongs to the open file, so
// two opens in one process exclude each other too.
func lockFile(f *os.File, exclusive bool) error {
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	for {
		switch err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return ErrBusy
		default:
			return err
		}
	}
}

// release removes the file while the lock is still held, so no taker can
// remove it under another. A file that is not ours any more (--force) stays.
func release(f *os.File, path string) {
	// Emptied first: a Windows program reading the file keeps it from being
	// removed, and one that stays must name no holder.
	if still(f, path) {
		_ = f.Truncate(0)
		_ = os.Remove(path)
	}
	_ = f.Close()
}

// Transient reports a refused read or rename worth trying again, which only
// Windows gives.
func Transient(error) bool { return false }

// unlockable is a read-only file system, or one without flock, such as an NFS
// mount with no lock service.
func unlockable(err error) bool {
	for _, is := range []error{syscall.EROFS, syscall.ENOLCK, syscall.ENOTSUP, syscall.EOPNOTSUPP, syscall.ENOSYS} {
		if errors.Is(err, is) {
			return true
		}
	}
	return false
}
