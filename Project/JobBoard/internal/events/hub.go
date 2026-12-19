package events

import (
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	DefaultSubscriberBuffer = 1024
	DefaultReorderHold      = time.Second
)

type Event = write.Event

type Filter struct {
	Entity write.Entity
	ID     int64
}

func (f Filter) IsZero() bool {
	return f.Entity == "" && f.ID == 0
}

func (f Filter) Matches(e Event) bool {
	return f.matches(e, func() references { return referencesOf(e.Change) })
}

func (f Filter) matches(e Event, refsOf func() references) bool {
	if f.IsZero() {
		return true
	}
	if e.Entity == f.Entity && e.EntityID == f.ID {
		return true
	}
	refs := refsOf()
	switch f.Entity {
	case write.EntityTicket:
		return refs.TicketID == f.ID
	case write.EntityEpic:
		return refs.EpicID == f.ID
	}
	return false
}

type references struct {
	TicketID int64 `json:"ticket_id"`
	EpicID   int64 `json:"epic_id"`
}

func referencesOf(change json.RawMessage) references {
	var refs references
	if len(change) == 0 || change[0] != '{' {
		return refs
	}
	_ = json.Unmarshal(change, &refs)
	return refs
}

type HubOptions struct {
	Buffer      int
	ReorderHold time.Duration
	Logger      *slog.Logger
}

type Hub struct {
	mu     sync.Mutex
	boards map[int64]map[*subscriber]struct{}
	order  map[int64]*boardOrder
	buffer int
	hold   time.Duration
	logger *slog.Logger
}

type boardOrder struct {
	next  int64
	held  map[int64]Event
	timer *time.Timer
	gen   int
}

type subscriber struct {
	ch     chan Event
	filter Filter
}

func NewHub(opts HubOptions) *Hub {
	buffer := opts.Buffer
	if buffer <= 0 {
		buffer = DefaultSubscriberBuffer
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	hold := opts.ReorderHold
	if hold <= 0 {
		hold = DefaultReorderHold
	}
	return &Hub{boards: map[int64]map[*subscriber]struct{}{}, order: map[int64]*boardOrder{}, buffer: buffer, hold: hold, logger: logger}
}

func (h *Hub) Attach(p *write.Pipeline) {
	p.AfterCommit(h.Publish)
}

func (h *Hub) Subscribe(boardID int64, filter Filter) (<-chan Event, func()) {
	sub := &subscriber{ch: make(chan Event, h.buffer), filter: filter}
	h.mu.Lock()
	subs := h.boards[boardID]
	if subs == nil {
		subs = map[*subscriber]struct{}{}
		h.boards[boardID] = subs
	}
	subs[sub] = struct{}{}
	h.mu.Unlock()
	return sub.ch, func() { h.remove(boardID, sub) }
}

func (h *Hub) Subscribers(boardID int64) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.boards[boardID])
}

func (h *Hub) remove(boardID int64, sub *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dropLocked(boardID, sub)
}

func (h *Hub) dropLocked(boardID int64, sub *subscriber) {
	subs := h.boards[boardID]
	if _, ok := subs[sub]; !ok {
		return
	}
	delete(subs, sub)
	close(sub.ch)
	if len(subs) == 0 {
		delete(h.boards, boardID)
	}
}

func (h *Hub) Publish(events []Event) {
	defer func() {
		if p := recover(); p != nil {
			h.logger.Error("event hub publish failed", slog.Any("panic", p))
		}
	}()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range events {
		h.orderLocked(e)
	}
}

func (h *Hub) observeHead(boardID, head int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.order[boardID] == nil {
		h.order[boardID] = &boardOrder{next: head + 1}
	}
}

func (h *Hub) orderLocked(e Event) {
	o := h.order[e.BoardID]
	if o == nil {
		o = &boardOrder{next: e.Seq}
		h.order[e.BoardID] = o
	}
	if e.Seq < o.next {
		h.deliverLocked(e)
		return
	}
	if o.held == nil {
		o.held = map[int64]Event{}
	}
	o.held[e.Seq] = e
	for {
		ready, ok := o.held[o.next]
		if !ok {
			break
		}
		delete(o.held, o.next)
		o.next++
		h.deliverLocked(ready)
	}
	switch {
	case len(o.held) == 0 && o.timer != nil:
		o.timer.Stop()
		o.timer = nil
	case len(o.held) > 0 && o.timer == nil:
		boardID := e.BoardID
		o.gen++
		gen := o.gen
		o.timer = time.AfterFunc(h.hold, func() { h.releaseHeld(boardID, o, gen) })
	}
}

func (h *Hub) releaseHeld(boardID int64, o *boardOrder, gen int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if o.gen != gen || o.timer == nil {
		return
	}
	o.timer = nil
	if len(o.held) == 0 {
		return
	}
	seqs := make([]int64, 0, len(o.held))
	for seq := range o.held {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	h.logger.Warn("live updates released past a missing board sequence number", slog.Int64("board_id", boardID), slog.Int64("missing", o.next))
	for _, seq := range seqs {
		e := o.held[seq]
		delete(o.held, seq)
		o.next = seq + 1
		h.deliverLocked(e)
	}
}

func (h *Hub) deliverLocked(e Event) {
	refsOf := lazyReferences(e.Change)
	for sub := range h.boards[e.BoardID] {
		if !sub.filter.matches(e, refsOf) {
			continue
		}
		select {
		case sub.ch <- e:
		default:
			h.dropLocked(e.BoardID, sub)
			h.logger.Warn("live update subscriber dropped: too slow", slog.Int64("board_id", e.BoardID))
		}
	}
}

func lazyReferences(change json.RawMessage) func() references {
	var refs references
	parsed := false
	return func() references {
		if !parsed {
			refs, parsed = referencesOf(change), true
		}
		return refs
	}
}
