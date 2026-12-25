package tui

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/charmbracelet/bubbles/key"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rojcarranza/bam/internal/app"
)

// lifetime is what quitting waits for, and can cut short: a build Bamboo was
// already asked for keeps its few seconds to answer.
type lifetime struct {
	flight    *app.InFlight
	stopSends context.CancelFunc // ends the UI's context: no new trigger or restart
	cut       func()             // ends the wait for what was sent
}

// newLifetime returns the context the UI's commands run under, and release
// for when nothing is left to wait for.
func newLifetime(ctx context.Context) (base context.Context, life *lifetime, release func()) {
	now, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	life = &lifetime{flight: &app.InFlight{}, cut: func() { once.Do(func() { close(now) }) }}
	if outer := app.StopNowOf(ctx); outer != nil {
		go func() {
			select {
			case <-outer:
				life.cut()
			case <-done:
			}
		}()
	}
	base, life.stopSends = context.WithCancel(app.WithStopNow(app.WithInFlight(ctx, life.flight), now))
	return base, life, func() {
		life.stopSends()
		close(done)
	}
}

// finish waits, after the screen is closed, for every build already asked for
// and prints what Bamboo answered too late to be shown.
func (l *lifetime) finish(out io.Writer) {
	l.stopSends()
	l.flight.Wait()
	for _, line := range l.flight.Late() {
		fmt.Fprintln(out, line)
	}
}

// quit cancels the watch on the way out. Cancelling a watch never stops the
// build; only bam build cancel does. A train running in this window is asked
// about first: quitting ends its watching and leaves its record interrupted.
func (m Model) quit() (tea.Model, tea.Cmd) {
	if !m.train.running() {
		return m.leave()
	}
	return m.ask(m.train.set+" is running in this window. Quit and stop watching it? Its builds keep running; continue with U or bam set resume.",
		func(m Model) (tea.Model, tea.Cmd) { return m.leave() })
}

// leave ends the program once nothing bam sent is still unanswered. A train
// has by then written its record interrupted and released its lock, so
// nothing is left half-done on disk.
func (m Model) leave() (tea.Model, tea.Cmd) {
	var train <-chan app.SetEvent
	if m.train.running() {
		train = m.train.ch
		m.train.end()
	}
	m.stopWatch()
	m.stopTree()
	m.stopTreePreview()
	m.stopFollow()
	var flight *app.InFlight
	if m.life != nil {
		flight = m.life.flight
		m.life.stopSends()
	}
	if train == nil && !flight.Busy() {
		return m, tea.Quit
	}
	m.leaving, m.overlay = true, overlayNone
	m.status = "waiting up to 10s for Bamboo to answer; ctrl-c again quits now"
	return m, func() tea.Msg {
		if train != nil {
			for range train {
			}
		}
		flight.Wait()
		return tea.Quit()
	}
}

// leavingKey is the keyboard while the program waits to end: only quitting
// again does anything.
func (m Model) leavingKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if !key.Matches(msg, keys.Quit) {
		return m, nil
	}
	if m.life != nil {
		m.life.cut()
	}
	return m, tea.Quit
}

// finishSwitch switches server once the train of the old one has ended. A
// question or a run form opened meanwhile is about the old server, so it
// closes: answering it would act on the new one.
func (m Model) finishSwitch(alias string) (tea.Model, tea.Cmd) {
	m.overlay, m.confirm, m.inputFor = overlayNone, confirmState{}, inputNone
	var popped tea.Cmd
	if m.screen == screenForm || m.screen == screenSetVars {
		next, cmd := m.back()
		m, popped = next.(Model), cmd
	}
	next, cmd := m.switchServer(alias)
	return next, tea.Batch(popped, cmd)
}
