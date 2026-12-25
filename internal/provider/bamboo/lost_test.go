package bamboo

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/require"
)

// Intent: a train must tell a write that never left, which it may send again,
// from one whose outcome is unknown, which it must not (issue #333).
func TestAFailedWriteSaysWhetherItMayHaveHappened(t *testing.T) {
	answer := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	hangUp := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	reset := func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
		}
	}
	for _, c := range []struct {
		name          string
		handler       http.HandlerFunc // nil: nothing listens
		sent, unknown bool
	}{
		{name: "nothing listens"},
		{name: "connection closed without an answer", handler: hangUp, sent: true, unknown: true},
		{name: "connection reset without an answer", handler: reset, sent: true, unknown: true},
		{name: "bad gateway", handler: answer(502, ""), sent: true, unknown: true},
		{name: "gateway timeout", handler: answer(504, ""), sent: true, unknown: true},
		{name: "a page that is not Bamboo's", handler: answer(200, "<html>sign in</html>"), sent: true, unknown: true},
		{name: "rejected", handler: answer(400, `{"message":"no such variable"}`), sent: true},
		{name: "server error", handler: answer(500, ""), sent: true},
		{name: "refused token", handler: answer(401, ""), sent: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			handler := c.handler
			if handler == nil {
				handler = answer(200, "")
			}
			srv := httptest.NewServer(handler)
			defer srv.Close()
			url := srv.URL
			if c.handler == nil {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				url = "http://" + l.Addr().String()
				require.NoError(t, l.Close())
			}
			client, err := New(Options{BaseURL: url, Token: "t"})
			require.NoError(t, err)
			_, err = client.Trigger(context.Background(), provider.TriggerRequest{PlanKey: "PROJ-BUILD"})
			require.Error(t, err)
			require.Equal(t, !c.sent, errors.Is(err, provider.ErrNotSent), "never left: %v", err)
			require.Equal(t, c.unknown, errors.Is(err, provider.ErrNoAnswer), "outcome unknown: %v", err)
		})
	}
}
