package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/rojcarranza/bam/internal/app"
)

// askUnsent asks which build an unanswered trigger started, with the cursor
// on the likeliest.
func (m Model) askUnsent(e *app.UnansweredError) Model {
	run := e.Run
	nearest := run.Nearest()
	items := make([]pickerItem, 0, len(run.Builds)+2)
	if nearest < 0 {
		// With no likely build, Enter must not adopt one by itself.
		items = append(items, pickerItem{Label: "Move to a build to choose it"})
	}
	for i, b := range run.Builds {
		detail := string(b.State)
		if when := app.WhenText(b); when != "" {
			detail += "  " + when
		}
		if i == nearest {
			detail += "  nearest"
		}
		items = append(items, pickerItem{Label: b.Key, Value: b.Key, Detail: detail})
	}
	items = append(items, pickerItem{Label: "Start another build", Value: app.NewBuild})
	m.picker.setQuery("")
	m.picker.setItems(items)
	m.picker.cursor = max(nearest, 0)
	m.overlay, m.status = overlayUnsent, ""
	m.unsent = run
	return m
}

func (m Model) answerUnsent(choice string) (tea.Model, tea.Cmd) {
	if choice == "" {
		return m, nil
	}
	m.overlay, m.unsent = overlayNone, app.UnansweredRun{}
	return m.startTrainWith(choice)
}

func (m Model) unsentBody(width int) string {
	why := lipgloss.NewStyle().Width(width).Render("bam sent a build of " + m.unsent.PlanKey +
		" " + m.unsent.Sent() + " and never recorded Bamboo's answer.")
	return why + "\n\n" + m.pickerRows(width, m.height/2)
}
