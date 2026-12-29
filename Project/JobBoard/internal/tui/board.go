package tui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const onHeading = -1

const (
	columnBacklog    = "backlog"
	columnReady      = "ready"
	columnInProgress = "in_progress"
	columnReview     = "review"
	columnDone       = "done"
)

var columnTitles = map[string]string{
	columnBacklog:    "Backlog",
	columnReady:      "Ready",
	columnInProgress: "In Progress",
	columnReview:     "Review",
	columnDone:       "Done",
}

type group struct {
	column   string
	epic     string
	title    string
	progress string
	open     bool
	loaded   bool
	rows     []row
}

type position struct {
	group int
	row   int
}

func newGroups() []group {
	groups := make([]group, 0, len(columnTitles))
	for _, column := range []string{columnBacklog, columnReady, columnInProgress, columnReview, columnDone} {
		groups = append(groups, group{column: column, open: column != columnDone})
	}
	return groups
}

func (g group) name() string {
	return cmp.Or(g.epic, g.column)
}

func (g group) shown() int {
	if !g.open {
		return 0
	}
	return len(g.rows)
}

func (g group) wanted() bool {
	return g.open || g.loaded || g.column != columnDone
}

func (m *model) lines() []position {
	lines := make([]position, 0, m.lineCount())
	for i, g := range m.sections() {
		lines = append(lines, position{group: i, row: onHeading})
		for r := range g.shown() {
			lines = append(lines, position{group: i, row: r})
		}
	}
	return lines
}

func (m *model) lineCount() int {
	sections := m.sections()
	count := len(sections)
	for _, g := range sections {
		count += g.shown()
	}
	return count
}

func (m *model) lineOf(p position) int {
	line := p.row + 1
	for _, g := range m.sections()[:p.group] {
		line += 1 + g.shown()
	}
	return line
}

func (m *model) step(by int) {
	lines := m.lines()
	m.cursor = lines[min(max(m.lineOf(m.cursor)+by, 0), len(lines)-1)]
}

func (m *model) previousGroup() {
	if m.cursor.row == onHeading && m.cursor.group > 0 {
		m.cursor.group--
	}
	m.cursor.row = onHeading
}

func (m *model) nextGroup() {
	if m.cursor.group < len(m.sections())-1 {
		m.cursor = position{group: m.cursor.group + 1, row: onHeading}
	}
}

func (m *model) toggleGroup() tea.Cmd {
	if m.epics.on {
		lane := m.sections()[m.cursor.group].epic
		m.epics.folded[lane] = !m.epics.folded[lane]
		return nil
	}
	g := &m.groups[m.cursor.group]
	g.open = !g.open
	if !g.open || g.loaded {
		return nil
	}
	m.live.dirty.columns[g.column] = true
	return m.load()
}

func (m *model) find(id string) (position, bool) {
	return locate(m.groups, id)
}

func locate(groups []group, id string) (position, bool) {
	for i, g := range groups {
		if r := slices.IndexFunc(g.rows, func(r row) bool { return r.id == id }); r >= 0 {
			return position{group: i, row: r}, true
		}
	}
	return position{}, false
}

func (m *model) replaceColumns(columns []string, tickets []client.ListedTicket) {
	found := map[string][]row{}
	seen := map[string]bool{}
	for _, t := range tickets {
		r := newRow(t)
		if seen[r.id] {
			continue
		}
		seen[r.id] = true
		found[t.Column] = append(found[t.Column], r)
	}
	m.rearrange(func() {
		for i := range m.groups {
			g := &m.groups[i]
			if slices.Contains(columns, g.column) {
				g.rows, g.loaded = found[g.column], true
				continue
			}
			g.rows = slices.DeleteFunc(g.rows, func(r row) bool { return seen[r.id] })
		}
	})
}
