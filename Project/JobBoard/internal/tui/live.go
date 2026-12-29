package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const (
	collectChanges = 250 * time.Millisecond
	loadInterval   = time.Second
	retryShortest  = time.Second
	retryFirst     = 4 * time.Second
	retryLongest   = 60 * time.Second
	pageLimit      = 200
)

type connection int

const (
	connecting connection = iota
	online
	offline
	refused
)

const (
	staleBanner   = "Connection lost: data may be stale. Changes are disabled until JobBoard is reachable again."
	refusedAdvice = " Changes are disabled. Press r to try again or q to quit."
)

type liveState struct {
	conn     connection
	reason   string
	gen      int
	ctx      context.Context
	cancel   context.CancelFunc
	stream   Stream
	lastID   string
	failures int
	loading  bool
	loadedAt time.Time
	waiting  bool
	requests int
	dirty    changes
}

type changes struct {
	columns map[string]bool
	board   bool
	epics   bool
}

type (
	streamOpenedMsg struct {
		gen    int
		stream Stream
	}
	eventMsg struct {
		gen   int
		event client.BoardEvent
	}
	lostMsg struct {
		gen int
		err error
	}
	retryMsg       struct{ gen int }
	flushMsg       struct{ gen int }
	boardLoadedMsg struct {
		gen     int
		columns []string
		tickets []client.ListedTicket
		board   *client.Board
		epics   *[]client.EpicSummary
		err     error
	}
)

func (l liveState) writable() bool {
	return l.conn == online
}

func (l liveState) label() string {
	switch {
	case l.writable():
		return "live"
	case l.conn == connecting:
		return "connecting, read-only"
	}
	return "read-only"
}

func (l liveState) banner() string {
	switch l.conn {
	case offline:
		return staleBanner
	case refused:
		return l.reason + refusedAdvice
	}
	return ""
}

func (m *model) stopLive() {
	l := &m.live
	l.gen++
	if l.cancel != nil {
		l.cancel()
		l.cancel = nil
	}
	if l.stream != nil {
		l.stream.Close()
		l.stream = nil
	}
	l.loading, l.waiting = false, false
	l.dirty = changes{columns: map[string]bool{}}
	if m.detail != nil {
		m.detail.loading = false
	}
}

func (m *model) connect() tea.Cmd {
	m.stopLive()
	l := &m.live
	l.ctx, l.cancel = context.WithCancel(m.ctx)
	ctx, gen, api, board, lastID := l.ctx, l.gen, m.api, m.board.Key, l.lastID
	return func() tea.Msg {
		stream, err := api.Events(ctx, board, lastID)
		if err != nil {
			return lostMsg{gen: gen, err: err}
		}
		return streamOpenedMsg{gen: gen, stream: stream}
	}
}

func (m *model) streamOpened(msg streamOpenedMsg) tea.Cmd {
	if msg.gen != m.live.gen {
		msg.stream.Close()
		return nil
	}
	m.live.stream = msg.stream
	return tea.Batch(m.nextEvent(), m.reloadAll())
}

func (m *model) nextEvent() tea.Cmd {
	stream, gen := m.live.stream, m.live.gen
	return func() tea.Msg {
		event, err := stream.Next()
		if err != nil {
			return lostMsg{gen: gen, err: err}
		}
		return eventMsg{gen: gen, event: event}
	}
}

func (m *model) disconnected(err error) tea.Cmd {
	m.stopLive()
	l := &m.live
	var known *client.Error
	if !errors.As(err, &known) || !known.ConnectionLost() {
		l.conn, l.reason = refused, m.refusal(err, known)
		return nil
	}
	l.conn = offline
	ceiling := retryLongest
	if l.failures < 4 {
		ceiling = min(retryFirst<<l.failures, retryLongest)
	}
	l.failures++
	delay := retryShortest + m.random(ceiling-retryShortest)
	return m.after(max(delay, time.Duration(known.Details.RetryAfterMS)*time.Millisecond), retryMsg{gen: l.gen})
}

func (m *model) refusal(err error, known *client.Error) string {
	switch {
	case known == nil:
	case known.Code == contract.IdentityNotResolved:
		return `You are no longer signed in: quit, run "jobboard login" and start again.`
	case known.Code == contract.AccountDisabled:
		return "Your account is disabled."
	case known.Code == contract.ClientTooOld:
		return "This version of jobboard is too old for the instance: upgrade it."
	case known.Code == contract.NotFound, known.Code == contract.Forbidden, known.Status == http.StatusGone:
		return "Board " + sanitize.Line(m.board.Key) + " is no longer available to you."
	}
	return "The instance refused to show the board: " + sanitize.Line(err.Error()) + "."
}

func (m *model) refresh() tea.Cmd {
	if m.detail != nil {
		m.detail.gone, m.detail.drawn = "", false
	}
	if m.live.stream == nil {
		return m.connect()
	}
	return m.reloadAll()
}

func (m *model) reloadAll() tea.Cmd {
	m.markAll()
	return tea.Batch(m.load(), m.loadDetail())
}

func (m *model) markAll() {
	m.markColumns()
	m.markEpics()
	m.live.dirty.board = true
	if m.detail != nil {
		m.detail.stale = true
	}
}

func (m *model) markColumns() {
	for _, g := range m.groups {
		if g.wanted() {
			m.live.dirty.columns[g.column] = true
		}
	}
}

func (m *model) eventArrived(msg eventMsg) tea.Cmd {
	if msg.gen != m.live.gen {
		return nil
	}
	if msg.event.ID != "" {
		m.live.lastID = msg.event.ID
	}
	m.note(msg.event)
	return tea.Batch(m.nextEvent(), m.flushSoon())
}

type changedFields struct {
	ID        reference       `json:"id"`
	Ticket    string          `json:"ticket"`
	Key       string          `json:"key"`
	Column    string          `json:"column"`
	Closed    *bool           `json:"closed"`
	Epic      json.RawMessage `json:"epic"`
	BlockedBy []string        `json:"blocked_by"`
}

type reference string

func (r *reference) UnmarshalJSON(raw []byte) error {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		*r = reference(name)
	}
	return nil
}

func (m *model) note(e client.BoardEvent) {
	if e.Name != client.EventChange {
		if e.Name == client.EventRefresh {
			m.markAll()
		}
		return
	}
	var change changedFields
	if err := json.Unmarshal(e.Change, &change); err != nil {
		m.markAll()
		return
	}
	switch e.Entity {
	case "ticket", "claim":
		m.noteTicket(change)
		m.staleDetail(func(d *detail) bool { return d.concerns(change) })
	case "comment":
		if m.filter != "" {
			m.markColumns()
		}
		m.staleDetail(func(d *detail) bool { return d.id == change.Ticket })
	case "epic":
		m.markEpics()
		m.staleDetail(func(d *detail) bool { return d.loading || d.inEpic(string(change.ID)) })
	case "board":
		if change.Key != "" {
			m.board.Key = change.Key
		}
		m.markAll()
	default:
		m.markColumns()
		m.staleDetail(func(*detail) bool { return true })
	}
}

func (m *model) noteTicket(change changedFields) {
	at, found := m.find(string(change.ID))
	mayUnblock := change.Closed != nil || change.Epic != nil || change.Column == columnDone
	if !found || mayUnblock || change.Column != "" {
		m.markEpics()
	}
	if !found || mayUnblock || change.Column != "" && m.groups[at.group].column == columnDone {
		m.markColumns()
		return
	}
	m.live.dirty.columns[m.groups[at.group].column] = true
	if change.Column != "" {
		m.live.dirty.columns[change.Column] = true
	}
}

func (m *model) staleDetail(concerned func(*detail) bool) {
	if m.detail != nil && concerned(m.detail) {
		m.detail.stale = true
	}
}

func (m *model) flushSoon() tea.Cmd {
	if m.live.waiting || !m.live.dirty.any() && (m.detail == nil || !m.detail.stale) {
		return nil
	}
	m.live.waiting = true
	delay := max(collectChanges, loadInterval-m.now().Sub(m.live.loadedAt))
	return m.after(delay, flushMsg{gen: m.live.gen})
}

func (m *model) flush(msg flushMsg) tea.Cmd {
	if msg.gen != m.live.gen {
		return nil
	}
	m.live.waiting = false
	return tea.Batch(m.load(), m.loadDetail())
}

func (c changes) any() bool {
	return c.board || c.epics || len(c.columns) > 0
}

func (m *model) load() tea.Cmd {
	l := &m.live
	if l.stream == nil || l.loading || !l.dirty.any() {
		return nil
	}
	var columns []string
	for _, g := range m.groups {
		if g.wanted() && l.dirty.columns[g.column] {
			columns = append(columns, g.column)
		}
	}
	withBoard, withEpics := l.dirty.board, l.dirty.epics
	l.dirty = changes{columns: map[string]bool{}}
	if len(columns) == 0 && !withBoard && !withEpics {
		return nil
	}
	l.loading, l.loadedAt = true, m.now()
	ctx, gen, api, key := l.ctx, l.gen, m.api, m.board.Key
	filter := client.TicketFilter{Columns: columns, Text: m.filter}
	return func() tea.Msg {
		return readBoard(ctx, api, gen, key, filter, withBoard, withEpics)
	}
}

func readBoard(ctx context.Context, api API, gen int, key string, filter client.TicketFilter, withBoard, withEpics bool) tea.Msg {
	msg := boardLoadedMsg{gen: gen, columns: filter.Columns}
	if withBoard {
		board, err := api.Board(ctx, key)
		if err != nil {
			return boardLoadedMsg{gen: gen, err: err}
		}
		msg.board = &board
	}
	if withEpics {
		epics, err := readEpics(ctx, api, key)
		if err != nil {
			return boardLoadedMsg{gen: gen, err: err}
		}
		msg.epics = &epics
	}
	if len(filter.Columns) == 0 {
		return msg
	}
	tickets, err := allPages(func(page client.PageOptions) (client.Page[client.ListedTicket], error) {
		return api.Tickets(ctx, key, filter, page)
	})
	msg.tickets, msg.err = tickets, err
	return msg
}

func allPages[T any](read func(client.PageOptions) (client.Page[T], error)) ([]T, error) {
	var items []T
	options := client.PageOptions{Limit: pageLimit}
	for {
		page, err := read(options)
		if err != nil {
			return nil, err
		}
		items = append(items, page.Items...)
		if page.NextCursor == "" || page.NextCursor == options.Cursor {
			return items, nil
		}
		options.Cursor = page.NextCursor
	}
}

func (m *model) boardLoaded(msg boardLoadedMsg) tea.Cmd {
	if msg.gen != m.live.gen {
		return nil
	}
	if m.filterRefused(msg.err) {
		m.live.loading = false
		return m.reloadAll()
	}
	if msg.err != nil {
		return m.disconnected(msg.err)
	}
	m.live.loading = false
	if msg.board != nil {
		m.board = *msg.board
	}
	if msg.epics != nil {
		m.replaceEpics(*msg.epics)
	}
	if len(msg.columns) > 0 {
		m.replaceColumns(slices.Clone(msg.columns), msg.tickets)
		m.keepPulls()
	}
	return m.settled()
}

func (m *model) settled() tea.Cmd {
	l := &m.live
	if !l.loading && (m.detail == nil || !m.detail.loading) {
		l.conn, l.failures = online, 0
	}
	return m.flushSoon()
}
