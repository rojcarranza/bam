package usage

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Intent: no count is lost when two bams finish at once.
func TestCountsFromTwoBamsBothStay(t *testing.T) {
	s := &Store{Path: filepath.Join(t.TempDir(), "usage.json")}
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 25 {
				assert.NoError(t, s.Record("status", now))
			}
		})
	}
	wg.Wait()
	tally, err := s.Load()
	require.NoError(t, err)
	require.Equal(t, 100, tally.Days["2026-12-01"]["status"])
}
