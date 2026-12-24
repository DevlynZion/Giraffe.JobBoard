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
}

type marks struct {
	folded, unfolded, cursor, ellipsis, separator string
}

func marksFor(ascii bool) marks {
	if ascii {
		return marks{folded: "+", unfolded: "-", cursor: ">", ellipsis: "...", separator: " | "}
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
		Refresh:       bind("r", "refresh", "r"),
		Help:          bind("?", "help", "?"),
		Quit:          bind("q", "quit", "q", "ctrl+c"),
	}
}

func (k keyMap) scrolling() viewport.KeyMap {
	return viewport.KeyMap{Up: k.Up, Down: k.Down, PageUp: k.PageUp, PageDown: k.PageDown}
}

type boardHelp struct{ keyMap }

func (k boardHelp) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Open, k.Refresh, k.Help, k.Quit}
}

func (k boardHelp) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.Up, k.Down, k.PreviousGroup, k.NextGroup},
		{k.PageUp, k.PageDown, k.First, k.Last},
		{k.Open, k.Refresh, k.Help, k.Quit},
	}
}

type detailHelp struct{ keyMap }

func (k detailHelp) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.Back, k.Refresh, k.Help, k.Quit}
}

func (k detailHelp) FullHelp() [][]key.Binding {
	return [][]key.Binding{{k.Up, k.Down, k.PageUp, k.PageDown}, {k.Back, k.Refresh, k.Help, k.Quit}}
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
