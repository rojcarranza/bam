package bamboo

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Intent: what bam learned about two servers at once is all kept.
func TestCapabilitiesSavedByTwoBamsBothStay(t *testing.T) {
	for range 100 {
		p := filepath.Join(t.TempDir(), "capabilities.json")
		var wg sync.WaitGroup
		for _, o := range []string{"https://bamboo.example.com", "https://bamboo.lab.example"} {
			wg.Go(func() { assert.NoError(t, SaveCapabilities(p, o, Capabilities{Rerun: "no"})) })
		}
		wg.Wait()
		all, err := readCapsFile(p)
		require.NoError(t, err)
		require.Len(t, all, 2)
	}
}

// Intent: the same for two bams on one server, which each hold the entry they
// read when they connected.
func TestWhatTwoBamsLearnAboutOneServerAllStays(t *testing.T) {
	p, origin := filepath.Join(t.TempDir(), "capabilities.json"), "https://bamboo.example.com"
	known := Capabilities{Version: "9.6.4", CheckedAt: time.Now()}
	require.NoError(t, SaveCapabilities(p, origin, known))
	bam := func() *Client {
		c, err := New(Options{BaseURL: origin, Token: "t", Caps: known,
			SaveCaps: func(change func(*Capabilities)) { require.NoError(t, UpdateCapabilities(p, origin, change)) }})
		require.NoError(t, err)
		return c
	}
	a, b := bam(), bam()
	a.learn(t.Context(), func(c *Capabilities) { c.Rerun = "no" })
	b.learn(t.Context(), func(c *Capabilities) { c.Stop = "yes" })

	got, err := LoadCapabilities(p, origin)
	require.NoError(t, err)
	require.Equal(t, "no", got.Rerun)
	require.Equal(t, "yes", got.Stop)
}
