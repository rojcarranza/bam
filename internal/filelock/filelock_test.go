package filelock

import (
	"bufio"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"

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
	path := filepath.Join(t.TempDir(), "release.lock")
	holder, err := Acquire(path, 0)
	require.NoError(t, err)
	opened = func() { holder.Release() }
	t.Cleanup(func() { opened = func() {} })
	l, err := Acquire(path, Wait)
	require.NoError(t, err)
	defer l.Release()
	opened = func() {}

	require.True(t, l.Current(), "the path names the locked file")
	_, err = Acquire(path, 0)
	require.ErrorIs(t, err, ErrBusy)
}

// Intent: no saved change is lost when two bams save at once.
func TestDoLosesNoChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "count")
	const writers, rounds = 8, 50
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range rounds {
				assert.NoError(t, Do(Wait, func() error {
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
