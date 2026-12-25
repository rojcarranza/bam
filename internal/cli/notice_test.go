package cli

import (
	"context"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/rojcarranza/bam/internal/provider"
	"github.com/rojcarranza/bam/internal/provider/bamboo"
)

// terminal is stdout and stderr on one screen. waiting closes once bam says it
// is waiting for Bamboo.
type terminal struct {
	mu      sync.Mutex
	raw     strings.Builder
	waiting chan struct{}
	once    sync.Once
}

func (t *terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.raw.Write(p)
	if strings.Contains(t.raw.String(), "waiting up to") {
		t.once.Do(func() { close(t.waiting) })
	}
	return len(p), nil
}

var cursorOrClear = regexp.MustCompile(`\x1b\[(\d*)A|\x1b\[J|\x1b\[[0-9;]*m|\r|\n|.`)

// screen is what the writes leave visible: it follows cursor-up and
// clear-to-end, the two moves a live view redraws with.
func (t *terminal) screen() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines, row := []string{""}, 0
	for _, m := range cursorOrClear.FindAllStringSubmatch(t.raw.String(), -1) {
		switch s := m[0]; {
		case s == "\n":
			row++
			if row == len(lines) {
				lines = append(lines, "")
			}
		case s == "\x1b[J":
			lines, lines[row] = lines[:row+1], ""
		case strings.HasPrefix(s, "\x1b[") && strings.HasSuffix(s, "A"):
			n, _ := strconv.Atoi(m[1])
			row = max(row-n, 0)
		case strings.HasPrefix(s, "\x1b") || s == "\r":
		default:
			lines[row] += s
		}
	}
	return strings.Join(lines, "\n")
}

// answersAfterTheNotice is Ctrl-C during a trigger Bamboo answers only once
// bam has said it is waiting.
type answersAfterTheNotice struct {
	fakeBackend
	cancel  context.CancelFunc
	waiting <-chan struct{}
}

func (b answersAfterTheNotice) Trigger(ctx context.Context, req provider.TriggerRequest) (provider.Build, error) {
	b.cancel()
	<-b.waiting
	return b.fakeBackend.Trigger(ctx, req)
}

// Intent: the person who pressed Ctrl-C in a train can read why bam has not
// exited and how to stop it now.
func TestTheWaitingLineStaysOnScreenDuringATrain(t *testing.T) {
	h := setHarness(t, provider.StateSuccess)
	term := &terminal{waiting: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.env.Clock = &patientClock{instantClock{now: fixedNow}}
	h.env.Connect = func(bamboo.Options) (Backend, error) {
		return answersAfterTheNotice{fakeBackend{Provider: h.fake}, cancel, term.waiting}, nil
	}
	env := h.env
	env.Stdin, env.Stdout, env.Stderr = strings.NewReader(""), io.Writer(term), io.Writer(term)
	env.StdoutTTY, env.StdinTTY, env.StderrTTY = true, true, true

	require.Equal(t, 130, Execute(ctx, []string{"set", "run", "release"}, env))
	require.Contains(t, term.screen(), "press Ctrl-C again to stop now")
	require.Equal(t, 1, strings.Count(term.screen(), "stage 1/2"), "one live block:\n%s", term.screen())
}
