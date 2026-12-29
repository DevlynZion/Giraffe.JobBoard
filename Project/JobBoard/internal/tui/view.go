package tui

import (
	"cmp"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

func (m *model) View() tea.View {
	v := tea.NewView(m.screen())
	v.AltScreen = true
	v.WindowTitle = "JobBoard " + sanitize.Line(m.board.Key)
	return v
}

func (m *model) screen() string {
	body := m.boardView
	if m.detail != nil {
		body = m.detailView
	}
	lines := append(m.header(), body()...)
	lines = append(lines, m.footer()...)
	return strings.Join(lines[:min(len(lines), m.height)], "\n")
}

func (m *model) header() []string {
	title := strong.Render(sanitize.Line(m.board.Key)+" "+sanitize.Line(m.board.Name)) + faint.Render("  "+sanitize.Line(m.instance)+"  "+m.live.label())
	if m.filter != "" {
		title += strong.Render("  filter: " + sanitize.Line(m.filter))
	}
	lines := []string{ansi.Truncate(title, m.width, m.marks.ellipsis)}
	if banner := m.live.banner(); banner != "" {
		for line := range strings.SplitSeq(ansi.Wrap(banner, max(m.width, 1), ""), "\n") {
			lines = append(lines, alarm.Render(line))
		}
	}
	return lines
}

func (m *model) footer() []string {
	if m.prompt != nil {
		return m.promptLines()
	}
	var lines []string
	if m.notice.text != "" {
		style := strong
		if m.notice.bad {
			style = alarm
		}
		for _, line := range m.wrapped(m.notice.text, 0) {
			lines = append(lines, style.Render(line))
		}
	}
	var keys help.KeyMap = boardHelp{m.keys}
	if m.detail != nil {
		keys = detailHelp{m.keys}
	}
	return append(lines, strings.Split(m.help.View(keys), "\n")...)
}

func (m *model) pageSize() int {
	return max(m.height-len(m.header())-len(m.footer()), 1)
}

func (m *model) boardView() []string {
	height := m.pageSize()
	lines := m.lines()
	at := m.lineOf(m.cursor)
	m.top = min(m.top, at, max(len(lines)-height, 0))
	m.top = max(m.top, at-height+1)
	idWidth := 0
	for _, g := range m.groups {
		for _, r := range g.rows {
			idWidth = max(idWidth, ansi.StringWidth(r.id))
		}
	}
	sections := m.sections()
	out := make([]string, height)
	now := m.now()
	for i := range out {
		if m.top+i >= len(lines) {
			break
		}
		p := lines[m.top+i]
		if p.row == onHeading {
			out[i] = m.heading(sections[p.group], p == m.cursor)
			continue
		}
		out[i] = sections[p.group].rows[p.row].render(m.marks, now, idWidth, m.width, p == m.cursor)
	}
	return out
}

func (m *model) heading(g group, current bool) string {
	fold := m.marks.folded
	if g.open {
		fold = m.marks.unfolded
	}
	title, count := fold+" "+cmp.Or(g.title, columnTitles[g.column]), ""
	switch {
	case g.progress != "":
		count = "  " + g.progress
	case g.loaded:
		count = fmt.Sprintf(" (%d)", len(g.rows))
	case g.open:
		count = " (loading" + m.marks.ellipsis + ")"
	}
	title = ansi.Truncate(title, max(m.width-ansi.StringWidth(count), 0), m.marks.ellipsis)
	text := ansi.Truncate(title+count, m.width, "")
	if current {
		return reversed.Render(padded(text, m.width))
	}
	return strong.Render(text)
}
