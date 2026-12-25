package filelock

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// Intent: saves from Git Bash and from WSL into one file lose nothing. A WSL
// bam takes no lock Windows sees; Windows sees only that it has the lock file
// open for writing, as os.OpenFile opens it here.
func TestALockFileAWSLBamHasOpenIsBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.lock")
	wsl, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() { _ = wsl.Close() })

	require.True(t, Held(path))
	_, err = Acquire(path, 0)
	require.ErrorIs(t, err, ErrBusy)

	require.NoError(t, wsl.Close())
	require.False(t, Held(path))
	l, err := Acquire(path, 0)
	require.NoError(t, err)
	l.Release()
}

// Intent: the same, the other way round: while a Git Bash bam holds a lock,
// nobody else opens its file for writing, which is all a WSL bam notices, and
// its holder can still be read.
func TestAHeldLockFileRefusesOtherWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.lock")
	l, err := Acquire(path, 0)
	require.NoError(t, err)
	defer l.Release()
	require.NoError(t, l.Write([]byte("holder")))

	_, err = os.OpenFile(path, os.O_RDWR, 0)
	require.Error(t, err)
	said, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "holder", string(said))
}

// Intent: at most one bam holds a lock. Windows lets a file that a WSL bam has
// open be deleted, so a release must not remove one someone has for writing.
func TestAReleaseLeavesALockFileSomeoneElseWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.lock")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	l := &Lock{path: path}
	var err error
	l.f, err = os.Open(path) // names the file, as a holder's handle does
	require.NoError(t, err)

	// What WSL's open looks like to Windows: it writes, and shares everything.
	name, err := windows.UTF16PtrFromString(path)
	require.NoError(t, err)
	wsl, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	defer func() { _ = windows.CloseHandle(wsl) }()

	l.Release()
	require.FileExists(t, path)
}
