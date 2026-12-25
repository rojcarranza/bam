// Package tui is bam's terminal UI: a second view over the same app use
// cases the commands call. It never builds a provider and never reads
// configuration; cli injects everything through Deps.
package tui

import (
	"context"
	"io"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/errs"
)

// Server is one entry of the server registry, as the UI needs it.
type Server struct {
	Alias string
	URL   string
}

// Deps is everything the UI needs. Every field is injectable, so the model
// tests need no network, no keychain and no terminal.
type Deps struct {
	Servers []Server
	Initial string // alias to open with
	// Project is the project to open on, for the Initial server only: a key,
	// "all" for every project, or "" for that server's default_project.
	Project string
	Connect func(ctx context.Context, alias string) (*app.Service, error)
	Targets func() ([]app.TargetInfo, error)
	Sets    func() ([]app.SetInfo, error) // re-read on every load, as Targets is
	// SavePreset writes build's variable values as preset name, as
	// bam preset add NAME --from BUILD does, and returns the file it wrote.
	SavePreset func(ctx context.Context, svc *app.Service, name, build string) (string, error)
	// EditorCmd builds the command that opens path in the user's editor.
	EditorCmd func(path string) (*exec.Cmd, error)
	// RemovePreset removes preset name from every file that defines it, as
	// bam preset rm does, and returns the files it changed.
	RemovePreset func(name string) ([]string, error)
	Open         func(url string) error
	// Bell rings the terminal bell once; nil turns the bell off. The UI calls
	// it when a build or tree it was watching finishes.
	Bell   func()
	Getenv func(name string) string // for ${ENV} references in a preset
	// Pager is the command E pipes the whole log through; empty means the
	// pager is unavailable. RunPager runs it with the terminal handed over.
	Pager     string
	RunPager  func(cmd string, r io.Reader) error
	Clipboard io.Writer
	Output    io.Writer // the tea.Program's output; nil means os.Stdout
	Version   string    // bam's own version, shown beside Bamboo's in the header
	// Monitor reads the pinned groups, fresh on every call. PinAdd and
	// PinRemove write bam's settings file, as bam pin add and rm do; they
	// are the only writes the board makes. Nil turns P off.
	Monitor   func() ([]app.PinGroup, error)
	PinAdd    func(group, plan string) error
	PinRemove func(pin string) error
	// StartOnBoard opens the board instead of the plans table.
	StartOnBoard bool
	// WholeServer opens the board on every agent of the server, not only
	// the ones you listed (bam top --all).
	WholeServer bool
}

// Run opens the UI and returns when the user quits. Ending ctx closes the UI;
// it never stops a running build.
//
// The first connect happens here, before the program loop, because a failure
// to start is an exit code: no configured server, no token, an unreachable
// server. Once the UI is up, every later failure belongs in its status bar
// instead (spec §6).
func Run(ctx context.Context, d Deps) error {
	if d.Connect == nil {
		return errs.Configf("no server to open").
			WithWhy("bam has no server configured").
			WithTry("bam server add work --url https://bamboo.example.com")
	}
	base, life, release := newLifetime(ctx)
	defer release()
	m := New(d).withContext(base)
	m.life = life
	switch msg := connectCmd(base, d, d.Initial, 0)().(type) {
	case errMsg:
		return msg.Err
	case connectedMsg:
		m = m.connected(msg)
	}

	opts := []tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx)}
	if d.Output != nil {
		opts = append(opts, tea.WithOutput(d.Output))
	}
	_, err := tea.NewProgram(m, opts...).Run()
	out := d.Output
	if out == nil {
		out = os.Stdout
	}
	life.finish(out)
	return err
}

// ringBell rings the terminal bell once, unless the setting turned it off.
func (m Model) ringBell() {
	if m.deps.Bell != nil {
		m.deps.Bell()
	}
}
