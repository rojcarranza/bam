package filelock

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const holdEnv = "BAM_TEST_HOLD_LOCK"

// TestMain lets a test start this binary as a second process that takes a lock
// and keeps it until it is killed.
func TestMain(m *testing.M) {
	if p := os.Getenv(holdEnv); p != "" {
		if _, err := Acquire(p, 0); err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.WriteString("held\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Intent: at most one bam holds a lock, and a dead bam's lock never blocks.
func TestAKilledHoldersLockIsFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.lock")
	child := exec.Command(os.Args[0])
	child.Env = append(os.Environ(), holdEnv+"="+path)
	_, err := child.StdinPipe()
	require.NoError(t, err)
	out, err := child.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill() })
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "held\n", line)

	_, err = Acquire(path, 0)
	require.ErrorIs(t, err, ErrBusy)
	require.True(t, Held(path))

	require.NoError(t, child.Process.Kill())
	_ = child.Wait()

	require.FileExists(t, path, "a killed holder leaves its file")
	require.False(t, Held(path))
	l, err := Acquire(path, Wait)
	require.NoError(t, err)
	l.Release()
	require.NoFileExists(t, path, "a released lock leaves no file")
}

// Intent: at most one bam holds a lock, also one that opened the lock file
// before its holder removed it.
func TestATakerTakesTheFileThatIsThereNow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows lets no taker open a held lock file")
	}
	path := filepath.Join(t.TempDir(), "release.lock")
	holder, err := Acquire(path, 0)
	require.NoError(t, err)
	restore := opened
	opened = func() error { holder.Release(); return nil }
	t.Cleanup(func() { opened = restore })
	l, err := Acquire(path, Wait)
	require.NoError(t, err)
	defer l.Release()
	opened = restore

	require.True(t, l.Current(), "the path names the locked file")
	_, err = Acquire(path, 0)
	require.ErrorIs(t, err, ErrBusy)
}

// Intent: no saved change is lost when two bams save at once.
func TestDoLosesNoChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "count")
	const writers, rounds = 8, 50
	// The 400 turns here are far more than bams take, and a loaded Windows
	// computer needs longer than Wait for them; the claim is that none is lost.
	const patient = time.Minute
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range rounds {
				assert.NoError(t, Do(patient, func() error {
					data, _ := os.ReadFile(path)
					n, _ := strconv.Atoi(string(data))
					return os.WriteFile(path, []byte(strconv.Itoa(n+1)), 0o600)
				}, path))
			}
		})
	}
	wg.Wait()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "400", string(data))
}

// Intent: a folder that takes no lock file still gets its own write error, not
// a lock error.
func TestDoRunsWhereTheFolderRefusesTheLockFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("this account writes in a read-only folder")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	ran := false
	require.NoError(t, Do(Wait, func() error { ran = true; return nil }, filepath.Join(dir, "presets.yaml")))
	require.True(t, ran)
}

// Intent: at most one bam holds a lock: a refusal that passes, after a long
// wait for a busy lock, is waited out and never read as a folder to write in
// without it.
func TestAPassingRefusalAfterABusyWaitIsWaitedOut(t *testing.T) {
	restore, was, is := opened, refused, passing
	t.Cleanup(func() { opened, refused, passing = restore, was, is })
	refused = 20 * time.Millisecond
	errPassing := errors.New("the file is open elsewhere")
	passing = func(err error) bool { return errors.Is(err, errPassing) }
	start, answered := time.Now(), false
	opened = func() error {
		switch {
		case time.Since(start) < 2*refused:
			return ErrBusy
		case !answered:
			answered = true
			return errPassing
		}
		return nil
	}
	l, err := Acquire(filepath.Join(t.TempDir(), "release.lock"), Wait)
	require.NoError(t, err)
	l.Release()
}

// Intent: a save still works on a file system that has no such lock.
func TestDoRunsWhereTheFileSystemHasNoLocks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows answers with other errors")
	}
	restore := opened
	t.Cleanup(func() { opened = restore })
	opened = func() error { return syscall.ENOLCK }
	ran := false
	require.NoError(t, Do(Wait, func() error { ran = true; return nil }, filepath.Join(t.TempDir(), "config.yaml")))
	require.True(t, ran)
}

// Intent: at most one bam holds a lock: refusals that last after a busy
// answer end as a busy lock, never as a folder to write in without it.
func TestLastingRefusalsAfterABusyAnswerStayBusy(t *testing.T) {
	restore, was, is := opened, refused, passing
	t.Cleanup(func() { opened, refused, passing = restore, was, is })
	refused = 20 * time.Millisecond
	errLasting := errors.New("the file is open elsewhere")
	passing = func(err error) bool { return errors.Is(err, errLasting) }
	busy := false
	opened = func() error {
		if !busy {
			busy = true
			return ErrBusy
		}
		return errLasting
	}
	_, err := Acquire(filepath.Join(t.TempDir(), "release.lock"), 4*refused)
	require.ErrorIs(t, err, ErrBusy)
}

// Intent: no save is lost to another bam's save. On a Windows drive under WSL,
// opening a lock file while another bam removes it answers that there is no
// such file.
func TestALockFileBeingRemovedIsWaitedOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "release.lock")
	answers := 3
	restore := opened
	opened = func() error {
		if answers--; answers >= 0 {
			return &os.PathError{Op: "open", Path: path, Err: syscall.ENOENT}
		}
		return nil
	}
	t.Cleanup(func() { opened = restore })
	l, err := Acquire(path, Wait)
	require.NoError(t, err)
	l.Release()
}

// Intent: saves from Git Bash and from WSL into one file lose nothing. On a
// Windows drive under WSL, a lock file a Git Bash bam holds opens for reading
// and refuses writing with "permission denied", and no flock tells of it.
func TestALockFileAWindowsBamHoldsIsBusy(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this account may read and not write")
	}
	path := filepath.Join(t.TempDir(), "release.lock")
	require.NoError(t, os.WriteFile(path, nil, 0o400))

	require.True(t, Held(path))
	_, err := Acquire(path, 2*refused)
	require.ErrorIs(t, err, ErrBusy)

	require.NoError(t, os.Chmod(path, 0o600))
	require.False(t, Held(path))
}

// Intent: saves from Git Bash and from WSL into one file lose nothing. A Git
// Bash bam can remove its lock file between the refused write and the look
// that would have found it held, which leaves only "permission denied".
func TestARefusalAHoldersReleaseLeavesIsWaitedOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows answers with other errors")
	}
	path := filepath.Join(t.TempDir(), "release.lock")
	answers := 3
	restore := opened
	opened = func() error {
		if answers--; answers >= 0 {
			return &os.PathError{Op: "open", Path: path, Err: syscall.EACCES}
		}
		return nil
	}
	t.Cleanup(func() { opened = restore })
	l, err := Acquire(path, Wait)
	require.NoError(t, err)
	l.Release()
}
