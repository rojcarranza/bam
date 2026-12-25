package bamboo

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/provider"
)

// Intent: an interrupt lets a request already sent finish, but sends nothing
// again: a trigger Bamboo turned away must not be queued after Ctrl-C.
func TestNothingIsSentAgainOnceTheUserGaveUp(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{
		"POST /queue": {status: 429, header: map[string]string{"Retry-After": "1"}, times: 1, then: &route{body: `{}`}},
	})
	c.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() } // no waiting, but it ends with ctx
	interrupted, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.do(provider.WithRetryUntil(context.Background(), interrupted), request{method: "POST", path: "/queue"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "429", "the refusal is reported, not the interrupt")
	assert.Len(t, rec.all(), 1)
}
