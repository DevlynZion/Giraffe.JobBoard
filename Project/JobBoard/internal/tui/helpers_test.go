package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

var (
	testNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	errIdle = errors.New("no event is queued")
	lost    = &client.Error{Code: contract.ConnectionError, Message: "cannot reach the instance"}
)

func answered(status int, code contract.Code) *client.Error {
	return &client.Error{Code: code, Status: status, Message: string(code)}
}

type fakeAPI struct {
	mu      sync.Mutex
	tickets []client.ListedTicket
	epics   []client.EpicSummary
	details map[string]client.Ticket
	history []client.HistoryEntry
	pages   int
	fail    map[string]error
	seen    []string
	stream  *fakeStream
	stepUps []string
}

type fakeStream struct {
	mu     sync.Mutex
	events []client.BoardEvent
	err    error
	wait   chan struct{}
	closed bool
}

func (s *fakeStream) Next() (client.BoardEvent, error) {
	for {
		s.mu.Lock()
		if len(s.events) > 0 {
			next := s.events[0]
			s.events = s.events[1:]
			s.mu.Unlock()
			return next, nil
		}
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return client.BoardEvent{}, err
		}
		if s.wait == nil {
			return client.BoardEvent{}, errIdle
		}
		if _, open := <-s.wait; !open {
			return client.BoardEvent{}, context.Canceled
		}
	}
}

func (s *fakeStream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed && s.wait != nil {
		close(s.wait)
	}
	s.closed = true
}

func (f *fakeAPI) request(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen = append(f.seen, name)
	return f.fail[strings.Fields(name)[0]]
}

func (f *fakeAPI) Board(_ context.Context, key string) (client.Board, error) {
	return client.Board{Key: key, Name: "Giraffe"}, f.request("board")
}

func (f *fakeAPI) Tickets(_ context.Context, _ string, filter client.TicketFilter, page client.PageOptions) (client.Page[client.ListedTicket], error) {
	if err := f.request("tickets " + strings.Join(filter.Columns, ",") + quotedText(filter.Text) + page.Cursor); err != nil {
		return client.Page[client.ListedTicket]{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail["filter"]; err != nil && filter.Text != "" {
		return client.Page[client.ListedTicket]{}, err
	}
	var found []client.ListedTicket
	for _, t := range f.tickets {
		if slices.Contains(filter.Columns, t.Column) {
			found = append(found, t)
		}
	}
	if f.pages > 0 && page.Cursor == "" && len(found) > f.pages {
		return client.Page[client.ListedTicket]{Items: found[:f.pages], NextCursor: "+more"}, nil
	}
	if page.Cursor != "" {
		found = found[f.pages:]
	}
	return client.Page[client.ListedTicket]{Items: found}, nil
}

func (f *fakeAPI) Ticket(_ context.Context, id string) (client.Ticket, error) {
	return f.details[id], f.request("ticket " + id)
}

func (f *fakeAPI) Comments(_ context.Context, id string, page client.PageOptions) (client.Page[client.Comment], error) {
	err := f.request("comments " + id + page.Cursor)
	if page.Cursor == "" {
		return client.Page[client.Comment]{Items: []client.Comment{{ID: 1, Author: "alice", Body: "First"}}, NextCursor: "+2"}, err
	}
	return client.Page[client.Comment]{Items: []client.Comment{{ID: 2, Author: "bob", Body: "Second"}}}, err
}

func (f *fakeAPI) History(_ context.Context, id string, _ client.PageOptions) (client.Page[client.HistoryEntry], error) {
	return client.Page[client.HistoryEntry]{Items: f.history}, f.request("history " + id)
}

func (f *fakeAPI) Events(_ context.Context, _, lastID string) (Stream, error) {
	if err := f.request("events " + lastID); err != nil {
		return nil, err
	}
	f.stream = &fakeStream{}
	return f.stream, nil
}

func (f *fakeAPI) write(id, request string, change func(*client.ListedTicket)) (client.Acted[client.Ticket], error) {
	if err := f.request(request); err != nil {
		return client.Acted[client.Ticket]{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.tickets {
		if f.tickets[i].ID == id {
			change(&f.tickets[i])
		}
	}
	return client.Acted[client.Ticket]{Data: client.Ticket{ID: id, Column: "backlog"}}, nil
}

func (f *fakeAPI) CreateTicket(_ context.Context, board string, t client.NewTicket, _ ...client.WriteOption) (client.Acted[client.Ticket], error) {
	return f.write("GJ-9", fmt.Sprintf("create %s %q %v", board, t.Title, t.ConfirmPossibleSecret), nil)
}

func (f *fakeAPI) EditTicket(_ context.Context, id string, edit client.TicketEdit, _ ...client.WriteOption) (client.Acted[client.Ticket], error) {
	request := fmt.Sprintf("edit %s @%d", id, edit.Revision)
	for _, field := range []struct {
		name  string
		value *string
	}{{"title", edit.Title}, {"description", edit.Description}, {"priority", edit.Priority}, {"assignee", edit.Assignee}} {
		if field.value != nil {
			request += fmt.Sprintf(" %s=%q", field.name, *field.value)
		}
	}
	if edit.ConfirmPossibleSecret {
		request += " confirmed"
	}
	return f.write(id, request, func(t *client.ListedTicket) {
		if edit.Title != nil {
			t.Title = *edit.Title
		}
		if edit.Priority != nil {
			t.Priority = *edit.Priority
		}
	})
}

func (f *fakeAPI) MoveTicket(_ context.Context, id string, move client.TicketMove, _ ...client.WriteOption) (client.Acted[client.Ticket], error) {
	return f.write(id, "move "+id+" "+move.To, func(t *client.ListedTicket) { t.Column = move.To })
}

func (f *fakeAPI) ClaimTicket(_ context.Context, id string, _ client.ClaimOptions, _ ...client.WriteOption) (client.Acted[client.ClaimedTicket], error) {
	_, err := f.write(id, "claim "+id, func(t *client.ListedTicket) {
		t.Column, t.Holder = "in_progress", &client.Person{Name: "devlyn", Kind: "human"}
	})
	return client.Acted[client.ClaimedTicket]{Data: client.ClaimedTicket{Note: "Needed attention: tests fail"}}, err
}

func (f *fakeAPI) CloseTicket(_ context.Context, id string, closing client.TicketClosing, _ ...client.WriteOption) (client.Acted[client.Ticket], error) {
	return f.write(id, fmt.Sprintf("close %s %q", id, closing.Reason), func(t *client.ListedTicket) { t.Column = "closed" })
}

func (f *fakeAPI) AddComment(_ context.Context, id string, text client.CommentText, _ ...client.WriteOption) (client.Acted[client.Comment], error) {
	return client.Acted[client.Comment]{}, f.request(fmt.Sprintf("comment %s %q %v", id, text.Body, text.ConfirmPossibleSecret))
}

func (f *fakeAPI) StepUp(_ context.Context, id string) (client.StepUp, error) {
	err := f.request("stepup " + id)
	if err != nil {
		return client.StepUp{}, err
	}
	next := f.stepUps[0]
	f.stepUps = f.stepUps[1:]
	return client.StepUp{ID: id, Status: next}, nil
}

func listed(id, column string) client.ListedTicket {
	return client.ListedTicket{ID: id, Title: "Title of " + id, Column: column, Priority: "medium"}
}

func oneInEach() *fakeAPI {
	return &fakeAPI{
		tickets: []client.ListedTicket{
			listed("GJ-1", "backlog"), listed("GJ-2", "ready"), listed("GJ-3", "in_progress"), listed("GJ-4", "review"), listed("GJ-5", "done"),
		},
		details: map[string]client.Ticket{},
		fail:    map[string]error{},
	}
}

type harness struct {
	t      *testing.T
	m      *model
	api    *fakeAPI
	timers []timer
}

type timer struct {
	delay time.Duration
	msg   tea.Msg
}

type started timer

func newHarness(t *testing.T, api *fakeAPI) *harness {
	t.Helper()
	h := &harness{t: t, api: api}
	h.m = testModel(t, api, false)
	h.m.after = func(delay time.Duration, msg tea.Msg) tea.Cmd {
		return func() tea.Msg { return started{delay, msg} }
	}
	h.run(h.m.Init())
	return h
}

func testModel(t *testing.T, api API, ascii bool) *model {
	t.Helper()
	m := newModel(t.Context(), Options{API: api, Board: client.Board{Key: "GJ", Name: "Giraffe"}, Instance: "Home", ASCII: ascii})
	m.now = func() time.Time { return testNow }
	m.random = func(limit time.Duration) time.Duration { return limit }
	return m
}

func (h *harness) run(cmd tea.Cmd) {
	h.t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			h.run(c)
		}
	case started:
		if _, ok := msg.msg.(clockMsg); !ok {
			h.timers = append(h.timers, timer(msg))
		}
	case lostMsg:
		if !errors.Is(msg.err, errIdle) {
			h.send(msg)
		}
	default:
		h.send(msg)
	}
}

func (h *harness) send(msg tea.Msg) {
	h.t.Helper()
	_, cmd := h.m.Update(msg)
	h.run(cmd)
}

func (h *harness) fire() time.Duration {
	h.t.Helper()
	if len(h.timers) == 0 {
		h.t.Fatal("no timer is waiting")
	}
	next := h.timers[0]
	h.timers = h.timers[1:]
	h.send(next.msg)
	return next.delay
}

func (h *harness) event(entity, change string) {
	h.t.Helper()
	h.arrive(client.BoardEvent{Name: client.EventChange, ID: "7", Entity: entity, Change: []byte(change)})
}

func (h *harness) arrive(e client.BoardEvent) {
	h.t.Helper()
	h.api.stream.events = append(h.api.stream.events, e)
	h.run(h.m.nextEvent())
}

func (h *harness) drop(err error) {
	h.t.Helper()
	h.api.stream.err = err
	h.run(h.m.nextEvent())
}

var namedKeys = map[string]rune{
	"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "enter": tea.KeyEnter, "esc": tea.KeyEscape,
	"home": tea.KeyHome, "end": tea.KeyEnd, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp,
}

func press(name string) tea.KeyPressMsg {
	if code, ok := namedKeys[name]; ok {
		return tea.KeyPressMsg{Code: code}
	}
	if letter, ok := strings.CutPrefix(name, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: rune(letter[0]), Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: rune(name[0]), Text: name}
}

func (h *harness) typed(text string) {
	h.t.Helper()
	h.send(tea.PasteMsg{Content: text})
}

func (h *harness) enter(text string) {
	h.t.Helper()
	h.keys("ctrl+u")
	h.typed(text)
	h.keys("enter")
}

func (h *harness) choose(id string) {
	h.t.Helper()
	at, ok := locate(h.m.sections(), id)
	if !ok {
		h.t.Fatalf("%s is not on the board", id)
	}
	h.m.cursor = at
	h.requests()
}

func (h *harness) keys(names ...string) {
	h.t.Helper()
	for _, name := range names {
		h.send(press(name))
	}
}

func (h *harness) open(id string) {
	h.t.Helper()
	at, ok := locate(h.m.sections(), id)
	if !ok {
		h.t.Fatalf("%s is not on the board", id)
	}
	h.m.cursor = at
	h.keys("enter")
}

func (h *harness) requests() string {
	seen := strings.Join(h.api.seen, "; ")
	h.api.seen = nil
	return seen
}

func (h *harness) wantRequests(want string) {
	h.t.Helper()
	if got := h.requests(); got != want {
		h.t.Errorf("requests = %q, want %q", got, want)
	}
}

func shown(m *model) string {
	var lines []string
	for line := range strings.SplitSeq(ansi.Strip(m.screen()), "\n") {
		lines = append(lines, strings.TrimRight(line, " "))
	}
	return strings.Join(lines, "\n") + "\n"
}

func (h *harness) want(parts ...string) {
	h.t.Helper()
	for _, part := range parts {
		if !strings.Contains(shown(h.m), part) {
			h.t.Errorf("the screen lacks %q:\n%s", part, shown(h.m))
		}
	}
}

func (h *harness) wantNot(parts ...string) {
	h.t.Helper()
	for _, part := range parts {
		if strings.Contains(shown(h.m), part) {
			h.t.Errorf("the screen shows %q:\n%s", part, shown(h.m))
		}
	}
}

func (h *harness) wantWritable(want bool) {
	h.t.Helper()
	if got := h.m.live.writable(); got != want {
		h.t.Errorf("writable = %v, want %v", got, want)
	}
}

func (h *harness) at() string {
	g := h.m.sections()[h.m.cursor.group]
	if h.m.cursor.row == onHeading {
		return g.name()
	}
	return g.rows[h.m.cursor.row].id
}

func (h *harness) wantAt(want string) {
	h.t.Helper()
	if got := h.at(); got != want {
		h.t.Errorf("cursor at %s, want %s", got, want)
	}
}

func many(n int, column string) []client.ListedTicket {
	var tickets []client.ListedTicket
	for i := range n {
		tickets = append(tickets, listed(fmt.Sprintf("GJ-%d", 100+i), column))
	}
	return tickets
}

func quotedText(text string) string {
	if text == "" {
		return ""
	}
	return fmt.Sprintf(" %q", text)
}
