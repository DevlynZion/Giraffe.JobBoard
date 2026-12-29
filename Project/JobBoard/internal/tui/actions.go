package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

var errReadOnly = errors.New("changes are disabled until JobBoard is reachable again")

var priorities = []string{"urgent", "high", "medium", "low"}

type notice struct {
	text string
	bad  bool
}

type target struct {
	id, column string
}

type sendFunc func(ctx context.Context, api API, opts ...client.WriteOption) (done string, err error)

type change struct {
	id      string
	column  string
	send    sendFunc
	refused func(err error) tea.Cmd
}

type (
	savedMsg struct {
		change change
		done   string
		err    error
	}
	ticketReadMsg struct {
		ticket client.Ticket
		err    error
		then   func(client.Ticket) tea.Cmd
		failed func(error) tea.Cmd
	}
	stepUpMsg struct {
		prompt *prompt
		change change
		id     string
		status string
		err    error
	}
)

func (m *model) say(text string) {
	m.notice = notice{text: text}
}

func (m *model) complain(err error) tea.Cmd {
	m.notice = notice{text: refusalText(err, m.now()), bad: true}
	return nil
}

func (m *model) act(msg tea.KeyPressMsg) (cmd tea.Cmd, handled bool) {
	action := m.actionFor(msg)
	switch {
	case action == nil:
		return nil, false
	case m.busy:
		return m.complain(errors.New("wait until the last action is finished")), true
	case !m.live.writable():
		return m.complain(errReadOnly), true
	}
	return action(), true
}

func (m *model) actionFor(msg tea.KeyPressMsg) func() tea.Cmd {
	switch {
	case key.Matches(msg, m.keys.New):
		return m.askNew
	case key.Matches(msg, m.keys.Filter) && m.detail == nil:
		return m.askFilter
	}
	for _, a := range []struct {
		binding key.Binding
		do      func(target) tea.Cmd
	}{
		{m.keys.Edit, m.askEdit},
		{m.keys.Move, m.askMove},
		{m.keys.MoveLeft, func(t target) tea.Cmd { return m.moveBy(t, -1) }},
		{m.keys.MoveRight, func(t target) tea.Cmd { return m.moveBy(t, 1) }},
		{m.keys.Comment, m.askComment},
		{m.keys.Assign, m.askAssignee},
		{m.keys.Priority, m.askPriority},
		{m.keys.Close, m.askClose},
	} {
		if key.Matches(msg, a.binding) {
			return func() tea.Cmd {
				t := m.target()
				if t.id == "" {
					return m.complain(errors.New("choose a ticket first"))
				}
				return a.do(t)
			}
		}
	}
	return nil
}

func (m *model) selected() string {
	if m.cursor.row == onHeading {
		return ""
	}
	return m.sections()[m.cursor.group].rows[m.cursor.row].id
}

func (m *model) target() target {
	t := target{id: m.selected()}
	if m.detail != nil {
		t = target{id: m.detail.id, column: m.detail.ticket.Column}
	}
	if at, ok := m.find(t.id); ok {
		t.column = m.groups[at.group].column
	}
	return t
}

func (m *model) askMove(t target) tea.Cmd {
	p := &prompt{title: "Move " + t.id + " to"}
	for i, g := range m.groups {
		if g.column != t.column {
			p.choices = append(p.choices, choice{fmt.Sprint(i + 1), columnTitles[g.column], func() tea.Cmd { return m.moveTo(t, g.column) }})
		}
	}
	return m.open(p.cancellable())
}

func (m *model) moveBy(t target, by int) tea.Cmd {
	at := slices.IndexFunc(m.groups, func(g group) bool { return g.column == t.column })
	if at < 0 {
		return m.complain(errors.New(t.id + " is not loaded yet"))
	}
	if at+by < 0 || at+by >= len(m.groups) {
		m.say(t.id + " cannot go further: it is in " + columnTitles[t.column] + ".")
		return nil
	}
	return m.moveTo(t, m.groups[at+by].column)
}

func (m *model) moveTo(t target, column string) tea.Cmd {
	putBack := m.shift(t.id, column)
	c := change{id: t.id, column: column, refused: func(err error) tea.Cmd {
		putBack()
		return m.complain(err)
	}}
	c.send = func(ctx context.Context, api API, opts ...client.WriteOption) (string, error) {
		_, err := api.MoveTicket(ctx, t.id, client.TicketMove{To: column}, opts...)
		return "Moved " + t.id + " to " + columnTitles[column] + ".", err
	}
	if column == columnInProgress {
		c.send = func(ctx context.Context, api API, opts ...client.WriteOption) (string, error) {
			got, err := api.ClaimTicket(ctx, t.id, client.ClaimOptions{}, opts...)
			return strings.TrimSpace("You claimed " + t.id + ". " + sanitize.Line(got.Data.Note)), err
		}
	}
	return m.save(c)
}

func (m *model) shift(id, column string) (putBack func()) {
	from, found := m.find(id)
	if !found || m.groups[from.group].column == column {
		return func() {}
	}
	moved := m.groups[from.group].rows[from.row]
	m.rearrange(func() {
		m.takeOut(id)
		to := &m.groups[slices.IndexFunc(m.groups, func(g group) bool { return g.column == column })]
		if !to.wanted() {
			return
		}
		level := slices.Index(priorities, moved.priority)
		at := slices.IndexFunc(to.rows, func(r row) bool { return slices.Index(priorities, r.priority) > level })
		if at < 0 {
			at = len(to.rows)
		}
		to.rows = slices.Insert(to.rows, at, moved)
	})
	return func() {
		m.rearrange(func() {
			m.takeOut(id)
			g := &m.groups[from.group]
			g.rows = slices.Insert(g.rows, min(from.row, len(g.rows)), moved)
		})
	}
}

func (m *model) rearrange(change func()) {
	before := anchor{ticket: m.selected(), group: m.sections()[m.cursor.group].name()}
	change()
	m.keepCursor(before)
}

func (m *model) takeOut(id string) {
	for i := range m.groups {
		g := &m.groups[i]
		g.rows = slices.DeleteFunc(g.rows, func(r row) bool { return r.id == id })
	}
}

func (m *model) askPriority(t target) tea.Cmd {
	p := &prompt{title: "Priority of " + t.id}
	for i, priority := range priorities {
		p.choices = append(p.choices, choice{fmt.Sprint(i + 1), priority, func() tea.Cmd {
			return m.save(change{id: t.id, refused: m.complain, send: func(ctx context.Context, api API, opts ...client.WriteOption) (string, error) {
				_, err := api.EditTicket(ctx, t.id, client.TicketEdit{Priority: &priority}, opts...)
				return "The priority of " + t.id + " is " + priority + " now.", err
			}})
		}})
	}
	return m.open(p.cancellable())
}

func (m *model) askFilter() tea.Cmd {
	return m.open(&prompt{
		title:   "Filter by words in the title, description and comments (empty shows all tickets)",
		input:   m.newInput(m.filter),
		enter:   m.applyFilter,
		confirm: "apply",
	})
}

func (m *model) applyFilter(text string) tea.Cmd {
	m.filter = strings.TrimSpace(text)
	m.markColumns()
	return m.load()
}

func (m *model) filterRefused(err error) bool {
	var known *client.Error
	if m.filter == "" || !errors.As(err, &known) || known.Details.Field != "q" {
		return false
	}
	m.filter = ""
	m.notice = notice{text: "The filter is not used: it " + sanitize.Line(known.Details.Reason) + ".", bad: true}
	return true
}

func (m *model) save(c change, opts ...client.WriteOption) tea.Cmd {
	if !m.live.writable() {
		return c.refused(errReadOnly)
	}
	m.busy = true
	m.say("Saving" + m.marks.ellipsis)
	ctx, api := m.ctx, m.api
	return func() tea.Msg {
		done, err := c.send(ctx, api, opts...)
		return savedMsg{change: c, done: done, err: err}
	}
}

func (m *model) saved(msg savedMsg) tea.Cmd {
	m.busy, m.notice = false, notice{}
	if msg.err == nil {
		m.say(msg.done)
		if m.quitting {
			return m.quit()
		}
		if msg.change.column != "" && m.detail != nil && m.detail.id == msg.change.id {
			m.detail.ticket.Column = msg.change.column
		}
		return m.reread(msg.change)
	}
	m.quitting = false
	var asked *client.Error
	if errors.As(msg.err, &asked) && asked.Code == contract.StepUpRequired && asked.Details.StepUpID != "" && asked.Details.URL != "" {
		return m.awaitStepUp(msg.change, asked.Details)
	}
	next := msg.change.refused(msg.err)
	if endsSession(msg.err) {
		return tea.Batch(next, m.disconnected(msg.err))
	}
	return tea.Batch(next, m.reread(msg.change))
}

func (m *model) reread(c change) tea.Cmd {
	touched := changedFields{ID: reference(c.id), Column: c.column}
	m.noteTicket(touched)
	m.staleDetail(func(d *detail) bool { return d.concerns(touched) })
	return m.flushSoon()
}

func (m *model) readTicket(id string, then func(client.Ticket) tea.Cmd, failed func(error) tea.Cmd) tea.Cmd {
	m.busy = true
	m.say("Reading " + id + m.marks.ellipsis)
	ctx, api := m.ctx, m.api
	return func() tea.Msg {
		t, err := api.Ticket(ctx, id)
		return ticketReadMsg{ticket: t, err: err, then: then, failed: failed}
	}
}

func (m *model) ticketRead(msg ticketReadMsg) tea.Cmd {
	m.busy, m.notice = false, notice{}
	switch {
	case m.quitting:
		return m.quit()
	case msg.err == nil:
		return msg.then(msg.ticket)
	case endsSession(msg.err):
		return tea.Batch(msg.failed(msg.err), m.disconnected(msg.err))
	}
	return msg.failed(msg.err)
}

func (m *model) awaitStepUp(c change, asked client.Details) tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	p := &prompt{
		title: "Confirm in your browser",
		text:  sanitize.Line(asked.URL) + "\nWaiting until you approve or reject it there.",
		choices: []choice{{keyCancel, "cancel", func() tea.Cmd {
			cancel()
			return c.refused(errors.New("cancelled before it was confirmed"))
		}}},
	}
	api := m.api
	return tea.Batch(m.open(p), func() tea.Msg {
		defer cancel()
		for {
			got, err := api.StepUp(ctx, asked.StepUpID)
			if err != nil || got.Status != client.StepUpPending {
				return stepUpMsg{prompt: p, change: c, id: asked.StepUpID, status: got.Status, err: err}
			}
		}
	})
}

func (m *model) stepUpDecided(msg stepUpMsg) tea.Cmd {
	if m.prompt != msg.prompt {
		return nil
	}
	m.prompt = nil
	switch {
	case msg.err != nil:
		return msg.change.refused(msg.err)
	case msg.status == client.StepUpApproved:
		return m.save(msg.change, client.WithStepUp(msg.id))
	case msg.status == client.StepUpRejected:
		return msg.change.refused(errors.New("it was rejected in the browser"))
	}
	return msg.change.refused(errors.New("the confirmation expired or was already used"))
}

func (m *model) quit() tea.Cmd {
	m.stopLive()
	return tea.Quit
}

func (m *model) quitWhenSaved() tea.Cmd {
	if !m.busy {
		return m.quit()
	}
	m.quitting = true
	m.say("Quitting when the last change is saved" + m.marks.ellipsis)
	return nil
}

func refusalText(err error, now time.Time) string {
	var known *client.Error
	if errors.As(err, &known) {
		d := known.Details
		switch {
		case known.Code == contract.AlreadyClaimed && d.Holder != "":
			return fmt.Sprintf("Claimed by %s %s.", sanitize.Line(d.Holder), sinceText(now.Sub(d.Since)))
		case known.Code == contract.Blocked && d.Reason != "":
			return "Blocked: " + sanitize.Line(d.Reason) + "."
		case known.Code == contract.OutcomeUnknown:
			return "No answer came back, so the change may or may not have been made."
		}
	}
	text := strings.TrimSuffix(sanitize.Line(err.Error()), ".") + "."
	first, size := utf8.DecodeRuneInString(text)
	return string(unicode.ToUpper(first)) + text[size:]
}

func sinceText(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}
