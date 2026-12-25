package atomicfile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Intent: no saved change is lost, also while another bam reads the file.
// Only Windows refuses to replace a file that is being read.
func TestWriteWhileAnotherReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, Write(path, []byte("{}"), 0o600))
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = os.ReadFile(path)
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 500 {
		require.NoError(t, Write(path, []byte("{}"), 0o600))
	}
}

// Intent: no save is lost to another bam's save. A save reads the file first,
// and only Windows refuses a read while the file is being replaced.
func TestReadWhileAnotherWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, Write(path, []byte("{}"), 0o600))
	stop, done := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
				if err := Write(path, []byte("{}"), 0o600); err != nil {
					done <- err
					return
				}
			}
		}
	}()
	for range 20000 {
		data, err := Read(path)
		require.NoError(t, err)
		require.Equal(t, "{}", string(data))
	}
	close(stop)
	require.NoError(t, <-done)
}
