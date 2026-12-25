package bamboo

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// route answers one "METHOD /path" with a fixture file or an inline body.
type route struct {
	status  int    // default 200
	fixture string // file under testdata/
	body    string // used when fixture is empty
	header  map[string]string
	times   int // answer with this route only for the first N calls (0 = always)
	then    *route
}

type recorded struct {
	mu   sync.Mutex
	reqs []*http.Request
	form []string // encoded bodies, in order
}

func (r *recorded) all() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*http.Request(nil), r.reqs...)
}

// newTestServer serves routes and returns a Client pointed at it. Sleeps are
// instant so retry tests do not wait.
func newTestServer(t *testing.T, routes map[string]*route) (*Client, *recorded) {
	t.Helper()
	rec := &recorded{}
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = req.ParseForm()
		// A route may name the expand parameter: "GET /path?expand=variables".
		key := req.Method + " " + req.URL.Path
		if exp := req.URL.Query().Get("expand"); exp != "" {
			if _, ok := routes[key+"?expand="+exp]; ok {
				key += "?expand=" + exp
			}
		}
		rec.mu.Lock()
		rec.reqs = append(rec.reqs, req)
		rec.form = append(rec.form, req.PostForm.Encode())
		calls[key]++
		n := calls[key]
		rec.mu.Unlock()

		rt, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"no route ` + key + `"}`))
			return
		}
		for rt.times > 0 && n > rt.times && rt.then != nil {
			n -= rt.times
			rt = rt.then
		}
		for k, v := range rt.header {
			w.Header().Set(k, v)
		}
		status := rt.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		body := []byte(rt.body)
		if rt.fixture != "" {
			var err error
			body, err = os.ReadFile(filepath.Join("testdata", rt.fixture))
			if err != nil {
				t.Errorf("fixture %s: %v", rt.fixture, err)
			}
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	c, err := New(Options{
		BaseURL: srv.URL,
		Token:   "test-token",
		Now:     func() time.Time { return time.Date(2026, 9, 12, 12, 0, 0, 0, time.UTC) },
		Sleep:   func(context.Context, time.Duration) error { return nil },
	})
	require.NoError(t, err)
	return c, rec
}

// recording decodes an answer the recorder wrote, as Bamboo sent it. The
// recordings are made again from new builds (make record), so a test works
// out from them what bam must say, and pins only what the lab guarantees.
func recording[T any](t *testing.T, name string) T {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "recorded", name))
	require.NoError(t, err)
	var v T
	require.NoError(t, json.Unmarshal(body, &v), name)
	return v
}

type recordedJob struct {
	Key        string    `json:"buildResultKey"`
	State      string    `json:"lifeCycleState"`
	QueuedAt   time.Time `json:"queueStartedTime"`
	QueueMs    int64     `json:"queueDuration"`
	CheckoutMs int64     `json:"vcsUpdateDuration"`
}

type recordedBuild struct {
	Key    string `json:"buildResultKey"`
	Stages struct {
		Stage []struct {
			Results struct {
				Result []recordedJob `json:"result"`
			} `json:"results"`
		} `json:"stage"`
	} `json:"stages"`
}
