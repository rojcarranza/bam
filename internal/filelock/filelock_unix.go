//go:build !windows

package filelock

import (
	"errors"
	"os"
	"syscall"
)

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
	if still(f, path) {
		_ = os.Remove(path)
	}
	_ = f.Close()
}

// Transient reports a refusal worth trying again, which only Windows gives.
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
