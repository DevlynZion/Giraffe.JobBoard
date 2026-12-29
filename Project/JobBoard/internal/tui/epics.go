package tui

import (
	"cmp"
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const noEpic = "none"

type epicGrouping struct {
	on     bool
	loaded bool
	open   []client.EpicSummary
	folded map[string]bool
}

type anchor struct {
	ticket string
	group  string
}

func (m *model) sections() []group {
	if !m.epics.on {
		return m.groups
	}
	var lanes []group
	places := map[string]int{}
	last := group{title: "Epics"}
	if m.epics.loaded {
		last = group{epic: noEpic, title: "No epic"}
		for i, e := range m.epics.open {
			places[e.ID] = i
			lanes = append(lanes, group{epic: e.ID, title: e.ID + " " + e.Title, progress: output.ProgressText(e.Progress, m.marks.ascii)})
		}
	}
	lanes = append(lanes, last)
	for _, g := range m.groups {
		if g.column == columnDone && !g.open {
			continue
		}
		for _, r := range g.rows {
			at, ok := places[r.epic]
			if !ok {
				at = len(lanes) - 1
			}
			r.column = g.column
			lanes[at].rows = append(lanes[at].rows, r)
		}
	}
	for i := range lanes {
		lanes[i].open, lanes[i].loaded = !m.epics.folded[lanes[i].epic], m.epics.loaded
	}
	return lanes
}

func (m *model) toggleEpics() tea.Cmd {
	m.rearrange(func() {
		m.epics.on = !m.epics.on
		if m.cursor.row == onHeading {
			m.cursor.group = 0
		}
	})
	if !m.epics.on {
		return nil
	}
	m.markEpics()
	return m.load()
}

func (m *model) markEpics() {
	if m.epics.on {
		m.live.dirty.epics = true
	}
}

func (m *model) replaceEpics(epics []client.EpicSummary) {
	for i := range epics {
		epics[i].ID, epics[i].Title = sanitize.Line(epics[i].ID), sanitize.Line(epics[i].Title)
	}
	m.rearrange(func() { m.epics.open, m.epics.loaded = epics, true })
}

func readEpics(ctx context.Context, api API, key string) ([]client.EpicSummary, error) {
	closed := func(e client.EpicSummary) bool { return e.State == client.EpicClosed }
	epics, err := allPages(func(page client.PageOptions) (client.Page[client.EpicSummary], error) {
		found, err := api.Epics(ctx, key, page)
		if slices.ContainsFunc(found.Items, closed) {
			found.NextCursor = ""
		}
		return found, err
	})
	epics = slices.DeleteFunc(epics, closed)
	slices.SortFunc(epics, func(a, b client.EpicSummary) int { return cmp.Compare(a.Number, b.Number) })
	return epics, err
}

func (m *model) keepCursor(before anchor) {
	sections := m.sections()
	at, found := locate(sections, before.ticket)
	if found && sections[at.group].open {
		m.cursor = at
		return
	}
	if same := slices.IndexFunc(sections, func(g group) bool { return g.name() == before.group }); same >= 0 {
		m.cursor = position{group: same, row: min(m.cursor.row, sections[same].shown()-1)}
		return
	}
	if !found {
		at.group = min(m.cursor.group, len(sections)-1)
	}
	m.cursor = position{group: at.group, row: onHeading}
}
