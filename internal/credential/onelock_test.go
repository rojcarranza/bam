package credential

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

type noRing struct{}

func (noRing) Get(string, string) (string, error) { return "", keyring.ErrNotFound }
func (noRing) Set(string, string, string) error   { return keyring.ErrUnsupportedPlatform }
func (noRing) Delete(string, string) error        { return keyring.ErrNotFound }

// Intent: no saved token is lost when two bams log in at once.
func TestTokensSavedByTwoBamsBothStay(t *testing.T) {
	for range 100 {
		p := filepath.Join(t.TempDir(), "credentials.yaml")
		var wg sync.WaitGroup
		for _, o := range []string{"https://bamboo.example.com", "https://bamboo.lab.example"} {
			wg.Go(func() {
				_, err := (&Store{Keyring: noRing{}, FilePath: p}).Save(o, "t")
				assert.NoError(t, err)
			})
		}
		wg.Wait()
		tokens, err := (&Store{Keyring: noRing{}, FilePath: p}).readFile()
		require.NoError(t, err)
		require.Len(t, tokens, 2)
	}
}
