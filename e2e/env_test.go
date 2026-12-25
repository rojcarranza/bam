//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rojcarranza/bam/internal/cli"
	"github.com/rojcarranza/bam/internal/toolcfg"
)

// env is one real server and a throwaway home for the bam that drives it.
type env struct {
	server toolcfg.Server
	plan   string // the plan labEnv was given, by key or by target
	dir    string // bam's home and working directory
}

// labEnv resolves the server the -server flag, target or bam's own
// configuration names; plan wins over target, and both may be empty. The
// developer's config files are only read here: bam itself runs in a throwaway
// home, with the server handed over as BAM_URL.
func labEnv(t *testing.T, plan, target string) env {
	t.Helper()
	opts, err := toolcfg.SystemOptions()
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	cfg, err := toolcfg.Load(opts)
	if err != nil {
		t.Fatalf("read bam config: %v", err)
	}
	targetServer := ""
	if plan == "" && target != "" {
		if plan, targetServer, err = cfg.PlanFor(target); err != nil {
			t.Fatalf("target %s: %v", target, err)
		}
	}
	server, err := cfg.ServerFor(*serverAlias, targetServer)
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	t.Logf("e2e against %s (%s)", server.Alias, server.URL)
	return env{server: server, plan: plan, dir: t.TempDir()}
}

// config writes yaml as the .bam.yaml of bam's working directory.
func (e env) config(t *testing.T, yaml string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.dir, ".bam.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
}

// bam returns a runner for one bam command at a time, logging to t.
func (e env) bam(t *testing.T) func(args ...string) (code int, stdout, stderr string) {
	return func(args ...string) (int, string, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := e.execute(args, &out, &errOut)
		t.Logf("bam %s → %d\n%s%s", strings.Join(args, " "), code, out.String(), errOut.String())
		return code, out.String(), errOut.String()
	}
}

func (e env) execute(args []string, stdout, stderr io.Writer) int {
	ce := cli.SystemEnv()
	ce.Stdout, ce.Stderr, ce.StdoutTTY, ce.StdinTTY = stdout, stderr, false, false
	ce.WorkDir, ce.Home = e.dir, e.dir
	ce.Paths = cli.Paths{
		MachineConfig: filepath.Join(e.dir, "config.yaml"),
		Credentials:   filepath.Join(e.dir, "credentials.yaml"),
		Capabilities:  filepath.Join(e.dir, "capabilities.json"),
		State:         filepath.Join(e.dir, "state.json"),
		Sets:          filepath.Join(e.dir, "sets"),
	}
	ce.Getenv = func(k string) string {
		switch k {
		case "BAM_URL":
			return e.server.URL
		case "BAM_TOKEN":
			return e.server.Token
		}
		return ""
	}
	return cli.Execute(context.Background(), args, ce)
}

// get reads one REST path of the server, so a check does not rest on the bam
// under test.
func (e env) get(path string) ([]byte, int, error) {
	req, err := http.NewRequest(http.MethodGet, e.server.URL+path, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+e.server.Token)
	req.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

// liveBam is a bam command that is still running.
type liveBam struct {
	out  *watchedBuffer
	done chan int // its exit code, once
}

// start runs a bam command in the background.
func (e env) start(args ...string) liveBam {
	l := liveBam{out: &watchedBuffer{}, done: make(chan int, 1)}
	go func() { l.done <- e.execute(args, l.out, l.out) }()
	return l
}

// watchedBuffer keeps what is written and tells one waiter when a text shows
// up in it.
type watchedBuffer struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	seen chan struct{}
}

func (w *watchedBuffer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.buf.Write(p)
	w.check()
	return n, err
}

func (w *watchedBuffer) check() {
	if w.seen != nil && strings.Contains(w.buf.String(), w.want) {
		close(w.seen)
		w.seen = nil
	}
}

// saw is closed once text has been written.
func (w *watchedBuffer) saw(text string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := make(chan struct{})
	w.want, w.seen = text, seen
	w.check()
	return seen
}

func (w *watchedBuffer) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
