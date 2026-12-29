package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

const (
	keyCancel  = "esc"
	keyConfirm = "enter"
)

type prompt struct {
	title   string
	text    string
	input   *textinput.Model
	confirm string
	enter   func(text string) tea.Cmd
	choices []choice
}

type choice struct {
	key   string
	label string
	do    func() tea.Cmd
}

func (p *prompt) cancellable() *prompt {
	p.choices = append(p.choices, choice{key: keyCancel, label: "cancel"})
	return p
}

func (m *model) open(p *prompt) tea.Cmd {
	m.prompt, m.notice = p, notice{}
	if p.input == nil {
		return nil
	}
	p.cancellable()
	return p.input.Focus()
}

func (m *model) newInput(text string) *textinput.Model {
	in := textinput.New()
	styles := in.Styles()
	styles.Cursor.Blink = false
	in.SetStyles(styles)
	m.fit(&in)
	in.SetValue(text)
	return &in
}

func (m *model) fit(in *textinput.Model) {
	in.SetWidth(max(m.width-len(in.Prompt)-1, 1))
	in.SetCursor(in.Position())
}

func (m *model) pressInPrompt(msg tea.KeyPressMsg) tea.Cmd {
	p, pressed := m.prompt, msg.String()
	for _, c := range p.choices {
		if c.key != pressed {
			continue
		}
		m.prompt = nil
		if c.do == nil {
			return nil
		}
		return c.do()
	}
	if p.input != nil && pressed == keyConfirm {
		m.prompt = nil
		return p.enter(p.input.Value())
	}
	return m.passToInput(msg)
}

func (m *model) passToInput(msg tea.Msg) tea.Cmd {
	if m.prompt == nil || m.prompt.input == nil {
		return nil
	}
	in, cmd := m.prompt.input.Update(msg)
	*m.prompt.input = in
	return cmd
}

func (m *model) promptLines() []string {
	p := m.prompt
	head := m.wrapped(p.title, 0)
	for i, line := range head {
		head[i] = strong.Render(line)
	}
	var tail []string
	var keys []string
	if p.input != nil {
		tail = append(tail, p.input.View())
		keys = append(keys, "["+keyConfirm+"] "+p.confirm)
	}
	for _, c := range p.choices {
		keys = append(keys, "["+c.key+"] "+c.label)
	}
	tail = append(tail, m.wrapped(strings.Join(keys, "  "), 0)...)
	body := m.textLines(p.text, 2)
	if room := max(m.height-len(m.header())-len(head)-len(tail)-1, 1); len(body) > room {
		body = append(body[:room-1:room-1], fmt.Sprintf("  %s %d more lines", m.marks.ellipsis, len(body)-room+1))
	}
	return append(append(head, body...), tail...)
}
