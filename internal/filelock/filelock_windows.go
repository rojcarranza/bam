//go:build windows

package filelock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// openLock opens the lock file for writing, creating it, and lets others only
// read it. So it fails while another bam has it open for writing, which is how
// a bam in WSL holds a lock, and no other bam can open it that way meanwhile.
func openLock(path string) (*os.File, error) {
	h, err := open(path, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, ErrBusy
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func open(path string, access, share, disposition, attributes uint32) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(name, access, share, nil, disposition, attributes, 0)
}

// held asks to read while nobody writes, which fails exactly when a holder, or
// a bam about to be one, has the file open.
func held(path string) bool {
	h, err := open(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL)
	if err == nil {
		_ = windows.CloseHandle(h)
	}
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// remove deletes the lock file unless someone has it open for writing. Windows
// does delete a file that a WSL bam has open, so a plain removal would take the
// lock file from under it.
func remove(path string) {
	h, err := open(path, windows.DELETE, windows.FILE_SHARE_READ,
		windows.OPEN_EXISTING, windows.FILE_FLAG_DELETE_ON_CLOSE)
	if err == nil {
		_ = windows.CloseHandle(h)
	}
}

// passes is Transient.
func passes(err error) bool { return Transient(err) }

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

// release drops the lock before removing the file, which remove refuses once
// another bam has taken it. The file is emptied first, so one that stays names
// no holder.
func release(f *os.File, path string) {
	if still(f, path) {
		_ = f.Truncate(0)
	}
	_ = f.Close()
	remove(path)
}

// Transient is the refusal Windows gives for a file that another process has
// open or is just removing, such as one a virus scanner reads.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// unlockable is a file system without LockFileEx, such as some network shares.
func unlockable(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION)
}
