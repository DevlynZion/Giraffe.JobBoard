package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
)

type keyMap struct {
	Up, Down, PreviousGroup, NextGroup key.Binding
	PageUp, PageDown, First, Last      key.Binding
	Open, Back, Refresh, Help, Quit    key.Binding
	GroupByEpic                        key.Binding
	New, Edit, Comment, Assign         key.Binding
	Move, MoveLeft, MoveRight          key.Binding
	Priority, Close, Filter, Interrupt key.Binding
}

type marks struct {
	folded, unfolded, cursor, ellipsis, separator string
	ascii                                         bool
}

func marksFor(ascii bool) marks {
	if ascii {
		return marks{folded: "+", unfolded: "-", cursor: ">", ellipsis: "...", separator: " | ", ascii: true}
	}
	return marks{folded: "▸", unfolded: "▾", cursor: "›", ellipsis: "…", separator: " • "}
}

func bind(name, does string, keys ...string) key.Binding {
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(name, does))
}

func newKeyMap(ascii bool) keyMap {
	up, down, left, right := "↑", "↓", "←", "→"
	if ascii {
		up, down, left, right = "^", "v", "<", ">"
	}
	return keyMap{
		Up:            bind(up, "up", "up"),
		Down:          bind(down, "down", "down"),
		PreviousGroup: bind(left, "previous group", "left"),
		NextGroup:     bind(right, "next group", "right"),
		PageUp:        bind("pgup", "page up", "pgup"),
		PageDown:      bind("pgdn", "page down", "pgdown"),
		First:         bind("home", "first", "home"),
		Last:          bind("end", "last", "end"),
		Open:          bind("enter", "open or fold", "enter"),
		Back:          bind("esc", "back", "esc"),
		GroupByEpic:   bind("g", "group by epic", "g"),
		Refresh:       bind("r", "refresh", "r"),
		Help:          bind("?", "help", "?"),
		Quit:          bind("q", "quit", "q"),
		New:           bind("n", "new", "n"),
		Edit:          bind("e", "edit", "e"),
		Comment:       bind("c", "comment", "c"),
		Assign:        bind("a", "assign", "a"),
		Move:          bind("m", "move", "m"),
		MoveLeft:      bind("[", "move left", "["),
		MoveRight:     bind("]", "move right", "]"),
		Priority:      bind("p", "priority", "p"),
		Close:         bind("x", "close", "x"),
		Filter:        bind("/", "filter", "/"),
		Interrupt:     bind("ctrl+c", "quit at once", "ctrl+c"),
	}
}

func (k keyMap) scrolling() viewport.KeyMap {
	return viewport.KeyMap{Up: k.Up, Down: k.Down, PageUp: k.PageUp, PageDown: k.PageDown}
}

type boardHelp struct{ keyMap }

func (k boardHelp) ShortHelp() []key.Binding {
	return []key.Binding{k.Help, k.New, k.Edit, k.Move, k.Comment, k.Close, k.Filter, k.Quit, k.GroupByEpic, k.Open, k.Refresh}
}

func (k boardHelp) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.PreviousGroup, k.NextGroup, k.PageUp, k.PageDown},
		{k.First, k.Last, k.Open, k.New, k.Edit, k.Comment},
		{k.Move, k.MoveLeft, k.MoveRight, k.Assign, k.Priority, k.Close},
		{k.Filter, k.GroupByEpic, k.Refresh, k.Help, k.Quit},
	}
}

type detailHelp struct{ keyMap }

func (k detailHelp) ShortHelp() []key.Binding {
	return []key.Binding{k.Help, k.Back, k.Edit, k.Move, k.Comment, k.Close, k.Quit, k.Assign, k.Priority}
}

func (k detailHelp) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.PageUp, k.PageDown},
		{k.New, k.Edit, k.Comment, k.Assign},
		{k.Priority, k.Close, k.Move, k.MoveLeft},
		{k.MoveRight, k.Back, k.Refresh, k.Help, k.Quit},
	}
}

func newHelp(m marks) help.Model {
	h := help.New()
	h.Ellipsis, h.ShortSeparator = m.ellipsis, m.separator
	h.Styles = help.Styles{
		Ellipsis: faint, ShortKey: strong, ShortDesc: faint, ShortSeparator: faint,
		FullKey: strong, FullDesc: faint, FullSeparator: faint,
	}
	return h
}
