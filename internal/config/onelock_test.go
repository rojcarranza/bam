package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Intent: no saved change is lost when two bams save the same file at once.
func TestConfigSavesFromTwoBamsBothStay(t *testing.T) {
	for range 100 {
		p := filepath.Join(t.TempDir(), "config.yaml")
		writeFile(t, p, "version: 1\nservers:\n  a:\n    url: https://bamboo.example.com\n")
		var wg sync.WaitGroup
		for _, n := range []string{"b", "c"} {
			wg.Go(func() {
				assert.NoError(t, SetMachineServer(p, n, Server{URL: fmt.Sprintf("https://%s.lab.example", n)}))
			})
		}
		wg.Go(func() { assert.NoError(t, AddPins(p, "nightly", "PROJ-BUILD")) })
		wg.Wait()
		raw, err := os.ReadFile(p)
		require.NoError(t, err)
		data := string(raw)
		require.Contains(t, data, "https://b.lab.example")
		require.Contains(t, data, "https://c.lab.example")
		require.Contains(t, data, "PROJ-BUILD")
	}
}

// Intent: a symlinked config file is followed, not replaced.
func TestASaveThroughALinkKeepsTheLink(t *testing.T) {
	dir := t.TempDir()
	stored, link := filepath.Join(dir, "dotfiles.yaml"), filepath.Join(dir, "config.yaml")
	require.NoError(t, SetMachineServer(stored, "work", Server{URL: "https://bamboo.example.com"}))
	if err := os.Symlink(stored, link); err != nil {
		t.Skip("this account makes no symbolic links")
	}
	require.NoError(t, SetMachineServer(link, "home", Server{URL: "https://bamboo.lab.example"}))

	st, err := os.Lstat(link)
	require.NoError(t, err)
	require.NotZero(t, st.Mode()&os.ModeSymlink)
	data, err := os.ReadFile(stored)
	require.NoError(t, err)
	require.Contains(t, string(data), "bamboo.lab.example")
	require.Contains(t, string(data), "bamboo.example.com")
}
