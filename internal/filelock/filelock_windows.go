//go:build windows

package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes f's lock without waiting. A Windows lock forbids reading the
// bytes it covers, so it covers one byte far past what the file says.
func lockFile(f *os.File, exclusive bool) error {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{OffsetHigh: 0x7fffffff})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrBusy
	}
	return err
}

// release drops the lock before removing the file: Windows removes no open
// file, and by the same rule the removal fails while another bam has it open,
// so a lock someone else took is never removed. The file is emptied first, so
// one that stays names no holder.
func release(f *os.File, path string) {
	if still(f, path) {
		_ = f.Truncate(0)
	}
	_ = f.Close()
	_ = os.Remove(path)
}

// transient is the refusal Windows gives for a file that is just being
// removed, or that a virus scanner holds.
func transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func readOnly(error) bool { return false }
