package events

import (
	"encoding/json"
	"log/slog"
	"sync"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const DefaultSubscriberBuffer = 256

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
	Buffer int
	Logger *slog.Logger
}

type Hub struct {
	mu     sync.Mutex
	boards map[int64]map[*subscriber]struct{}
	buffer int
	logger *slog.Logger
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
	return &Hub{boards: map[int64]map[*subscriber]struct{}{}, buffer: buffer, logger: logger}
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
