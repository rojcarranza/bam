package tui

import (
	"maps"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rojcarranza/bam/internal/app"
)

// unsentState is the question a resume stopped on: which build an unanswered
// trigger started.
type unsentState struct {
	run    app.UnansweredRun
	builds map[string]string // the answers given so far
}

// askUnsent asks about the first run that has no answer yet.
func (m Model) askUnsent(e *app.UnansweredError, answered map[string]string) Model {
	run := e.Runs[0]
	items := make([]pickerItem, 0, len(run.Builds)+1)
	for _, b := range run.Builds {
		detail := string(b.State)
		if !b.QueuedAt.IsZero() {
			detail += "  queued " + b.QueuedAt.Local().Format("Jan 2 15:04")
		}
		items = append(items, pickerItem{Label: b.Key, Value: b.Key, Detail: detail})
	}
	items = append(items, pickerItem{Label: "Start another build", Value: app.NewBuild})
	m.picker.setQuery("")
	m.picker.setItems(items)
	m.picker.cursor = 0
	m.overlay, m.status = overlayUnsent, ""
	m.unsent = unsentState{run: run, builds: answered}
	return m
}

func (m Model) answerUnsent(choice string) (tea.Model, tea.Cmd) {
	builds := maps.Clone(m.unsent.builds)
	if builds == nil {
		builds = map[string]string{}
	}
	builds[m.unsent.run.Name] = choice
	m.overlay, m.unsent = overlayNone, unsentState{}
	return m.startTrainWith(builds)
}

func (m Model) unsentBody(width int) string {
	why := lipgloss.NewStyle().Width(width).Render("bam sent a build of " + m.unsent.run.PlanKey +
		" and never recorded Bamboo's answer.")
	return why + "\n\n" + m.pickerRows(width, m.height/2)
}
