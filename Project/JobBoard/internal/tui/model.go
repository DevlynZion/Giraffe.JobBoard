package tui

import (
	"context"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const clockInterval = 30 * time.Second

type clockMsg struct{}

type model struct {
	ctx      context.Context
	api      API
	board    client.Board
	instance string
	marks    marks
	now      func() time.Time
	random   func(limit time.Duration) time.Duration
	after    func(delay time.Duration, msg tea.Msg) tea.Cmd
	editor   func(text string, done func(text string, err error) tea.Msg) tea.Cmd

	width, height int
	help          help.Model
	keys          keyMap

	groups []group
	epics  epicGrouping
	cursor position
	top    int
	detail *detail
	filter string

	prompt   *prompt
	notice   notice
	busy     bool
	quitting bool

	live liveState
}

func newModel(ctx context.Context, opts Options) *model {
	m := &model{
		ctx:      ctx,
		api:      opts.API,
		board:    opts.Board,
		instance: opts.Instance,
		marks:    marksFor(opts.ASCII),
		now:      time.Now,
		random:   randomUpTo,
		after:    sendAfter,
		editor:   openEditor,
		width:    80,
		height:   24,
		keys:     newKeyMap(opts.ASCII),
		groups:   newGroups(),
		epics:    epicGrouping{folded: map[string]bool{}},
		cursor:   position{row: onHeading},
	}
	m.help = newHelp(m.marks)
	m.help.SetWidth(m.width)
	return m
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(m.connect(), m.after(clockInterval, clockMsg{}))
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	return m, m.handle(msg)
}

func (m *model) handle(msg tea.Msg) tea.Cmd {
	if _, pressed := msg.(tea.KeyPressMsg); !pressed && m.detail != nil {
		m.detail.drawn = false
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.help.SetWidth(m.width)
		if m.prompt != nil && m.prompt.input != nil {
			m.fit(m.prompt.input)
		}
	case tea.KeyPressMsg:
		return m.press(msg)
	case clockMsg:
		return m.after(clockInterval, clockMsg{})
	case streamOpenedMsg:
		return m.streamOpened(msg)
	case eventMsg:
		return m.eventArrived(msg)
	case lostMsg:
		if msg.gen == m.live.gen {
			return m.disconnected(msg.err)
		}
	case retryMsg:
		if msg.gen == m.live.gen {
			return m.connect()
		}
	case flushMsg:
		return m.flush(msg)
	case boardLoadedMsg:
		return m.boardLoaded(msg)
	case detailLoadedMsg:
		return m.detailLoaded(msg)
	case savedMsg:
		return m.saved(msg)
	case ticketReadMsg:
		return m.ticketRead(msg)
	case editedMsg:
		return m.edited(msg)
	case stepUpMsg:
		return m.stepUpDecided(msg)
	default:
		return m.passToInput(msg)
	}
	return nil
}

func (m *model) press(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keys.Interrupt) {
		return m.quit()
	}
	if m.prompt != nil {
		return m.pressInPrompt(msg)
	}
	if !m.busy {
		m.notice = notice{}
	}
	if cmd, handled := m.act(msg); handled {
		return cmd
	}
	switch {
	case key.Matches(msg, m.keys.Quit):
		return m.quitWhenSaved()
	case key.Matches(msg, m.keys.Help):
		m.help.ShowAll = !m.help.ShowAll
		return nil
	case key.Matches(msg, m.keys.Refresh):
		return m.refresh()
	}
	if m.detail != nil {
		if key.Matches(msg, m.keys.Back) {
			m.detail = nil
			return nil
		}
		m.layoutDetail()
		m.detail.pane, _ = m.detail.pane.Update(msg)
		return nil
	}
	return m.pressOnBoard(msg)
}

func (m *model) pressOnBoard(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, m.keys.Up):
		m.step(-1)
	case key.Matches(msg, m.keys.Down):
		m.step(1)
	case key.Matches(msg, m.keys.PageUp):
		m.step(-m.pageSize())
	case key.Matches(msg, m.keys.PageDown):
		m.step(m.pageSize())
	case key.Matches(msg, m.keys.First):
		m.step(-m.lineCount())
	case key.Matches(msg, m.keys.Last):
		m.step(m.lineCount())
	case key.Matches(msg, m.keys.PreviousGroup):
		m.previousGroup()
	case key.Matches(msg, m.keys.NextGroup):
		m.nextGroup()
	case key.Matches(msg, m.keys.GroupByEpic):
		return m.toggleEpics()
	case key.Matches(msg, m.keys.Open):
		if m.cursor.row == onHeading {
			return m.toggleGroup()
		}
		return m.openDetail(m.selected())
	}
	return nil
}
