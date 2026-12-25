package tui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/rojcarranza/bam/internal/app"
	"github.com/rojcarranza/bam/internal/provider"
	"github.com/stretchr/testify/require"
)

// Intent (BAM-42 P6, "Room on the board"): from 40 rows no panel is tight,
// each keeps empty rows and columns around its lines, Needs you shows all its
// lines, and a terminal from 160 columns wide uses two columns. Below 40 rows
// the board lays out as before.

// boardWith is boardModel with n needs-you lines and the given pin groups.
func boardWith(w, h, needs int, groups []app.PinGroupView) Model {
	m := boardModel(w, h)
	data := sampleBoard(goldenNow)
	data.Agents.Away = nil // the sample's offline agent is a need of its own
	var waiting []app.PinView
	for i := 1; i <= needs; i++ {
		key := fmt.Sprintf("PROJ-BUILD-%d", i)
		q := provider.Build{Key: key, PlanKey: "PROJ-BUILD", Number: i, State: provider.StateQueued, QueuedAt: goldenNow.Add(-9 * time.Minute)}
		waiting = append(waiting, app.PinView{Pin: key, PlanKey: "PROJ-BUILD", Name: key, Current: &q})
	}
	if needs > 0 {
		data.Groups = append(data.Groups, app.PinGroupView{Name: "waiting", Pins: waiting})
	}
	if groups != nil {
		data.Groups = groups
	}
	m.board.loadGen++
	m, _ = send(m, boardLoadedMsg{Gen: m.board.loadGen, Full: true, Board: data})
	return m
}

func TestBoardRoomGolden120x45(t *testing.T) {
	requireGolden(t, "board-120x45", boardModel(120, 45).View())
}

func TestBoardRoomGolden200x50(t *testing.T) {
	requireGolden(t, "board-200x50", boardModel(200, 50).View())
}

// The panels share the terminal exactly: every size the board draws fully,
// from 60 by 20 to 240 by 70, fills its rows and never passes its width, and
// the layout's heights and widths add up.
func TestBoardPanelsFillTheTerminalAtEverySize(t *testing.T) {
	// Under -race one goroutine takes over a minute for these renders, most of the test budget.
	for h := 20; h <= 70; h++ {
		t.Run(strconv.Itoa(h), func(t *testing.T) {
			t.Parallel()
			for w := 60; w <= 240; w += 10 {
				for _, needs := range []int{0, 3, 25} {
					m := boardWith(w, h, needs, nil)
					lines := strings.Split(m.View(), "\n")
					require.Len(t, lines, h, "%dx%d needs %d", w, h, needs)
					for i, l := range lines {
						require.LessOrEqual(t, ansi.StringWidth(l), w, "%dx%d line %d", w, h, i)
					}
					if h < roomyRows {
						continue
					}
					sz := boardSizes(w, h-2, 3, 4)
					if sz.wide {
						require.Equal(t, w, sz.leftW+sz.rightW)
						require.Equal(t, h-2, sz.needs+sz.agents, "%dx%d left column", w, h)
						require.Equal(t, h-2, sz.pins, "%dx%d right column", w, h)
					} else {
						require.Equal(t, h-2, sz.needs+sz.agents+sz.pins, "%dx%d", w, h)
						third := (h - 2 - sz.agents) / 3
						require.GreaterOrEqual(t, sz.pins, third, "%dx%d Pinned keeps a third", w, h)
					}
					for _, v := range []int{sz.needs, sz.agents, sz.pins} {
						require.GreaterOrEqual(t, v, roomyMinPanel, "%dx%d every panel shows a line", w, h)
					}
					// the bottom border of the last panel sits on the row above the status bar
					require.True(t, strings.Contains(ansi.Strip(lines[h-2]), "╯"), "%dx%d bottom border row: %q", w, h, ansi.Strip(lines[h-2]))
				}
			}
		})
	}
}

// cols cuts the runes from col a to b of every line: one panel column of a
// board drawn in two.
func cols(v string, a, b int) []string {
	var out []string
	for _, l := range strings.Split(ansi.Strip(v), "\n") {
		r := []rune(l)
		out = append(out, string(r[min(a, len(r)):min(b, len(r))]))
	}
	return out
}

// Needs you with many queue waits shows more than 4 on 58 rows and counts
// them: in one column it scrolls once it fills a third of the rows, in two
// once it fills its share of the left column, so two columns need more.
func TestBoardNeedsYouShowsMoreThanFourAndCountsThem(t *testing.T) {
	for _, c := range []struct{ w, needs int }{{214, 60}, {120, 25}} {
		m := boardWith(c.w, 58, c.needs, nil)
		total := len(m.board.data.Needs)
		require.GreaterOrEqual(t, total, c.needs)
		v := ansi.Strip(m.View())
		shown := strings.Count(v, "has waited 9m for an agent")
		require.Greater(t, shown, 4, "%d columns", c.w)
		require.Less(t, shown, total, "%d columns: it scrolls once it fills its rows", c.w)
		require.Contains(t, v, fmt.Sprintf("Needs you · %d of %d", shown+1, total), "the failed build's line comes first")
	}
}

func TestBoardNeedsYouCountsWhenAllFit(t *testing.T) {
	m := boardWith(120, 45, 3, nil)
	total := len(m.board.data.Needs)
	v := ansi.Strip(m.View())
	require.Contains(t, v, fmt.Sprintf("Needs you · %d", total))
	require.Equal(t, 3, strings.Count(v, "has waited 9m for an agent"))
	require.Contains(t, v, "Build and test: the last build", "every need is shown")
}

// Each panel keeps an empty row under its title and above its bottom border,
// and two empty columns between its border and its text.
func TestBoardPanelsKeepEmptyRowsAndColumns(t *testing.T) {
	for _, size := range [][3]int{{120, 45, 120}, {200, 50, 90}} {
		lines := cols(boardModel(size[0], size[1]).View(), 0, size[2])
		panels := 0
		for i, l := range lines {
			if !strings.HasPrefix(l, "╭") && !strings.HasPrefix(l, "┏") {
				continue
			}
			panels++
			require.Empty(t, strings.TrimSpace(strings.Trim(lines[i+1], "│┃")), "%v: the row under %q is empty", size, l)
			require.True(t, strings.HasPrefix(lines[i+2], "│  ") || strings.HasPrefix(lines[i+2], "┃  "), "%v: two columns before the text: %q", size, lines[i+2])
			j := i + 1
			for !strings.HasPrefix(lines[j], "╰") && !strings.HasPrefix(lines[j], "┗") {
				j++
			}
			require.Empty(t, strings.TrimSpace(strings.Trim(lines[j-1], "│┃")), "%v: the row above the bottom of %q is empty", size, l)
		}
		require.GreaterOrEqual(t, panels, 2, "the left column's two panels, or all three in one column")
	}
}

// Below 40 rows nothing changes: no empty rows, text up against its border,
// one column even where the terminal is wide.
func TestBoardBelowFortyRowsStaysTight(t *testing.T) {
	lines := strings.Split(ansi.Strip(boardModel(200, 39).View()), "\n")
	require.True(t, strings.HasPrefix(lines[1], "┏━Needs you━"), "no count in the title: %q", lines[1])
	require.True(t, strings.HasPrefix(lines[2], "┃▸ !"), "the first line follows the title at once: %q", lines[2])
	require.NotContains(t, lines[1], "Pinned", "one column below 40 rows")
	require.Equal(t, 200, ansi.StringWidth(lines[1]))
}

// From 160 columns the left column stacks Needs you and Agents at 45%
// of the width and Pinned fills the right column from top to bottom.
func TestBoardTwoColumnsFromOneHundredSixtyWide(t *testing.T) {
	one := strings.Split(ansi.Strip(boardModel(159, 50).View()), "\n")
	require.Contains(t, one[1], "Needs you")
	require.NotContains(t, one[1], "Pinned", "159 columns stay in one column")

	v := boardModel(160, 50).View()
	two := strings.Split(ansi.Strip(v), "\n")
	require.Contains(t, two[1], "Needs you")
	require.Contains(t, two[1], "Pinned", "Pinned heads the right column")
	require.Equal(t, 72, len([]rune(two[1][:strings.Index(two[1], "╭")])), "left column is 45%% of 160")
	require.NotContains(t, strings.Join(two, "\n"), "Queue", "there is no queue panel")
	require.Equal(t, 2, strings.Count(two[48], "╯")+strings.Count(two[48], "┛"), "both columns end on the same row: %q", two[48])
	require.Equal(t, 2, strings.Count(strings.Join(cols(v, 0, 72), "\n"), "╭")+strings.Count(strings.Join(cols(v, 0, 72), "\n"), "┏"), "two panels stack on the left")
}

// A group gets an empty row above it while every pin still fits; when they
// would not all fit, the rows go to the pins.
func TestBoardPinGroupsSpacedOnlyWhileEveryPinFits(t *testing.T) {
	pin := func(n int) app.PinView {
		k := fmt.Sprintf("PROJ-P%d", n)
		return app.PinView{Pin: k, PlanKey: k}
	}
	groups := []app.PinGroupView{{Name: "alpha", Pins: []app.PinView{pin(1)}}, {Name: "beta", Pins: []app.PinView{pin(2)}}}
	right := cols(boardWith(200, 50, 0, groups).View(), 90, 200)
	var text []string
	for _, l := range right {
		text = append(text, strings.TrimSpace(strings.Trim(l, "│ ")))
	}
	at := func(s string) int {
		for i, l := range text {
			if strings.HasPrefix(l, s) {
				return i
			}
		}
		return -1
	}
	require.Equal(t, at("Alpha")+3, at("Beta"), "alpha, its pin, an empty row, then beta: %q", text)
	require.Empty(t, text[at("Beta")-1])

	// More pins than the panel holds: the empty row goes before a pin does.
	var many []app.PinView
	for i := 1; i <= 32; i++ {
		many = append(many, pin(i))
	}
	groups = []app.PinGroupView{{Name: "alpha", Pins: many[:16]}, {Name: "beta", Pins: many[16:]}}
	m := boardWith(200, 40, 0, groups)
	rows := m.board.data.Groups
	require.Len(t, rows, 2)
	right = cols(m.View(), 90, 200)
	var gap int
	for i, l := range right {
		if strings.Contains(l, "Beta") {
			gap = i
		}
	}
	require.NotEmpty(t, strings.TrimSpace(strings.Trim(right[gap-1], "│ ")), "no empty row above Beta: pins would be cut")
	require.Contains(t, strings.Join(right, "\n"), "PROJ-P32 ", "every pin shows")
}

// A long plan name is cut to the Pinned panel's own width, so the rest of
// its row (the results and the usual time) stays in view in every layout,
// including the narrower right column of a wide terminal.
func TestBoardPinnedNameFitsItsPanelInEveryLayout(t *testing.T) {
	long := strings.Repeat("Provision a lab cluster ", 6)
	groups := []app.PinGroupView{{Name: "integration", Pins: []app.PinView{
		{Pin: "PROJ-BUILD", PlanKey: "PROJ-BUILD", Name: long, Last: 192 * time.Second, Usual: 3 * time.Minute},
	}}}
	for _, size := range [][2]int{{120, 30}, {120, 45}, {200, 50}} {
		v := ansi.Strip(boardWith(size[0], size[1], 0, groups).View())
		require.Contains(t, v, "Provision a lab", "%dx%d", size[0], size[1])
		require.Contains(t, v, "usual 3m", "%dx%d: the row's end is not cut off:\n%s", size[0], size[1], v)
	}
}

// At 80 columns, with no pin running, the Pinned names get the room the NOW
// column does not need and end in … when cut, so two long names that share a
// start still read apart.
func TestBoardPinnedNamesReadApartAt80(t *testing.T) {
	groups := []app.PinGroupView{{Name: "integration", Pins: []app.PinView{
		{Pin: "PROJ-FT", PlanKey: "PROJ-FT", Name: "Run Feature Tests", Usual: 3 * time.Minute},
		{Pin: "PROJ-FTN", PlanKey: "PROJ-FTN", Name: "Run Feature Tests Nightly", Usual: 3 * time.Minute},
		{Pin: "PROJ-INT", PlanKey: "PROJ-INT", Name: "Integrate For Next Release Of The Whole Platform", Usual: 3 * time.Minute},
	}}}
	v := ansi.Strip(boardWith(80, 24, 0, groups).View())
	require.Contains(t, v, "Run Feature Tests ", v)
	require.Contains(t, v, "Run Feature Tests Nightly", v)
	require.Contains(t, v, "Integrate For Next", v)
	require.Contains(t, v, "…", "a cut name ends in …:\n%s", v)
	require.Contains(t, v, "usual 3m", v)
}

// awayBoard is the board at 209 by 57, a large laptop terminal,
// with n more offline agents than the sample has.
func awayBoard(n int) (Model, app.Board) {
	m := boardModel(209, 57)
	data := sampleBoard(goldenNow)
	for i := range n {
		data.Agents.Away = append(data.Agents.Away, provider.Agent{ID: 10 + i, Name: fmt.Sprintf("team-b-agent-pool-%d", i), Type: "REMOTE", Enabled: true})
		data.Agents.Offline++
	}
	data.Needs = app.NeedsYou(data, goldenNow)
	m.board.loadGen++
	m, _ = send(m, boardLoadedMsg{Gen: m.board.loadGen, Full: true, Board: data})
	return m, data
}

// Intent (issue 251, BAM-101 P2): bam top gives Needs you and Agents more
// room. With no queue panel, they share the whole left column of the
// two-column board, so every need and every offline agent shows.
func TestWideBoardGivesNeedsYouAndAgentsTheWholeLeftColumn(t *testing.T) {
	m, data := awayBoard(12)
	v := ansi.Strip(m.View())
	for _, a := range data.Agents.Away {
		require.Contains(t, v, a.Name+"  remote  ", v)
	}
	require.NotContains(t, v, "more offline or disabled", "no agent is left out")
	require.Contains(t, v, fmt.Sprintf("Needs you · %d━", len(data.Needs)), "every need shows")

	boxes := m.boardBoxes()
	require.Len(t, boxes, 3)
	require.Equal(t, 57-2, boxes[0].h+boxes[1].h, "Needs you and Agents take the whole left column")
	spare := func(bx boardBox) int { return bx.h - len(bx.lines) - roomyFrame }
	require.Contains(t, []int{0, 1}, spare(boxes[0])-spare(boxes[1]), "and share the rows they do not need evenly")
}

// When more agents are offline than the Agents panel's share holds, it lists
// as many as fit and counts the rest, so none is cut without notice.
func TestWideBoardCountsTheOfflineAgentsItHasNoRoomFor(t *testing.T) {
	m, data := awayBoard(60)
	boxes := m.boardBoxes()
	agents := boxes[1]
	require.Equal(t, boardAgents, agents.panel)
	require.LessOrEqual(t, len(agents.lines), agents.h-roomyFrame, "the lines fit the panel")
	shown := 0
	for _, a := range data.Agents.Away {
		if strings.Contains(ansi.Strip(strings.Join(agents.lines, "\n")), a.Name+"  ") {
			shown++
		}
	}
	require.Greater(t, shown, 4, "more than the one-column four")
	require.Contains(t, ansi.Strip(strings.Join(agents.lines, "\n")), fmt.Sprintf("… and %d more offline or disabled", len(data.Agents.Away)-shown))
}

// Intent (BAM-101 piece 1): a pinned group is headed by its name on a ruled
// line with the group's state at the right, and each pin's pass record sits
// muted under its row, before the pin's tree and branches.
func TestBoardPinnedGroupHeadingAndPassRecord(t *testing.T) {
	failed := provider.Build{Key: "PROJ-REL-9", Number: 9, State: provider.StateFailed, FinishedAt: goldenNow.Add(-time.Hour)}
	passed := provider.Build{Key: "PROJ-REL-8", Number: 8, State: provider.StateSuccess, FinishedAt: goldenNow.Add(-26 * time.Hour)}
	groups := []app.PinGroupView{{Name: "release-train", Pins: []app.PinView{
		{Pin: "PROJ-REL", PlanKey: "PROJ-REL", Results: []provider.Build{failed, passed}},
		{Pin: "PROJ-NEW", PlanKey: "PROJ-NEW"},
	}}}
	right := cols(boardWith(200, 50, 0, groups).View(), 90, 200)
	var text []string
	for _, l := range right {
		text = append(text, strings.TrimSpace(strings.Trim(l, "│ ")))
	}
	head, row, rec, next := -1, -1, -1, -1
	for i, l := range text {
		switch {
		case strings.HasPrefix(l, "Release train ─"):
			head = i
		case strings.HasPrefix(l, "▸ PROJ-REL"):
			row = i
		case strings.HasPrefix(l, "1 of 2 passed"):
			rec = i
		case strings.HasPrefix(l, "PROJ-NEW"):
			next = i
		}
	}
	require.GreaterOrEqual(t, head, 0, "%q", text)
	require.True(t, strings.HasSuffix(text[head], "2 pipelines · 1 failing"), text[head])
	require.Equal(t, head+1, row)
	require.Equal(t, row+1, rec)
	require.Contains(t, text[rec], "failing for 1 build since ")
	require.Contains(t, text[rec], "last pass #8 1d ago")
	require.Equal(t, rec+1, next, "a pin with no results has no record line")
}
