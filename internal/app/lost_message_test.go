package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/bamboo"
	"github.com/stretchr/testify/require"
)

// hungUpWrites sends triggers and restarts through the real client to a Bamboo
// that closes the connection without an answer.
type hungUpWrites struct {
	*cable
	client *bamboo.Client
}

func (h hungUpWrites) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	return h.client.Trigger(ctx, req)
}

func (h hungUpWrites) RestartBuild(ctx context.Context, key string) (provider.Build, error) {
	return h.client.RestartBuild(ctx, key)
}

func hangingUp(t *testing.T, c *cable) (hungUpWrites, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"version":"9.6.0"}`))
			return
		}
		if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	client, err := bamboo.New(bamboo.Options{BaseURL: srv.URL, Token: "t"})
	require.NoError(t, err)
	return hungUpWrites{c, client}, strings.TrimPrefix(srv.URL, "http://")
}

// The reason a set prints for a lost answer must not also say what Bamboo
// refused (issue #333).
func TestTrainSaysWhichAnswerWasLost(t *testing.T) {
	const reason = " (check the URL, your network and any VPN)"
	t.Run("trigger", func(t *testing.T) {
		svc, c := cabled(t, goodTrain())
		h, host := hangingUp(t, c)
		svc.P = h
		id, evs := runSet(t, svc)
		require.NotEmpty(t, id)
		require.EqualError(t, evs[len(evs)-1].Err, "set release stopped: Bamboo's answer to the trigger of PROJ-BUILD was lost: "+
			"PROJ-BUILD may be building; cannot reach "+host+reason)
	})
	t.Run("restart", func(t *testing.T) {
		svc, c, _, rec := failedTrain(t)
		h, host := hangingUp(t, c)
		svc.P = h
		_, evs := rerun(t, svc, rec.ID)
		require.EqualError(t, evs[len(evs)-1].Err, "set release stopped: Bamboo's answer to the restart of PROJ-BUILD-1 was lost: "+
			"PROJ-BUILD-1 may be running again; cannot reach "+host+reason)
	})
}
