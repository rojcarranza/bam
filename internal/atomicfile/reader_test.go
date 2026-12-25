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
