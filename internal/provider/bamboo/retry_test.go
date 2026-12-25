package bamboo

import (
	"context"
	"net/http"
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
	defer cancel()
	c.http.Transport = interruptOn{path: "/queue", cancel: cancel} // Ctrl-C while the first request is out
	_, err := c.do(provider.WithRetryUntil(context.Background(), interrupted), request{method: "POST", path: "/queue"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "429", "the refusal is reported, not the interrupt")
	assert.Len(t, rec.all(), 1)
}

type interruptOn struct {
	path   string
	cancel context.CancelFunc
}

func (i interruptOn) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == i.path {
		i.cancel()
	}
	return http.DefaultTransport.RoundTrip(req)
}

// Intent: nothing more is sent after the interrupt, a restart still behind
// its server version read included.
func TestARestartIsNotSentOnceInterrupted(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{
		"GET /rest/api/latest/info": {fixture: "info.json"},
	})
	c.caps = Capabilities{Version: "9.6.2", CheckedAt: c.now()}
	interrupted, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.http.Transport = interruptOn{path: "/rest/api/latest/info", cancel: cancel}
	_, err := c.RestartBuild(provider.WithRetryUntil(context.Background(), interrupted), "PROJ-BUILD-1")
	require.ErrorIs(t, err, provider.ErrNotSent)
	require.ErrorIs(t, err, context.Canceled)
	require.Len(t, rec.all(), 1, "the version was read and no restart followed")
}

// Intent: a run stops the build of the wrong commit though Ctrl-C came while
// Bamboo answered the trigger.
func TestAStopStillGoesOutOnceInterrupted(t *testing.T) {
	c, rec := newTestServer(t, map[string]*route{
		"DELETE /rest/api/latest/queue/PROJ-BUILD-1": {status: 204},
	})
	knownCaps(c, Capabilities{})
	interrupted, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, c.StopBuild(provider.WithRetryUntil(context.Background(), interrupted), "PROJ-BUILD-1"))
	require.Len(t, rec.all(), 1)
}
