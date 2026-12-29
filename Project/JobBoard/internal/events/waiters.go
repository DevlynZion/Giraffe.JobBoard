package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const availabilityTimeout = 5 * time.Second

type Waiters struct {
	store      *store.Store
	logger     *slog.Logger
	announcing sync.Mutex
	mu         sync.Mutex
	lines      map[line]*waitingLine
	pulls      map[*PullRequestWaiter]struct{}
}

type line struct {
	boardID int64
	reviews bool
}

type waiterState int

const (
	waiterTrying waiterState = iota
	waiterParked
	waiterWoken
)

type Waiter struct {
	waiters   *Waiters
	line      line
	accountID int64
	wake      chan struct{}
	state     waiterState
	tried     int64
	offer     *opening
	robbed    bool
	returned  bool
}

type opening struct {
	ticketID  int64
	announced int64
	holder    *Waiter
}

type waitingLine struct {
	clock    int64
	queue    []*Waiter
	openings []*opening
}

type workChanges struct {
	tickets []int64
	claimed []int64
	moved   []int64
	closed  []int64
	reviews []int64
}

type supply struct {
	fresh, still, returned []int64
}

func NewWaiters(s *store.Store, logger *slog.Logger) *Waiters {
	if logger == nil {
		logger = slog.Default()
	}
	return &Waiters{store: s, logger: logger, lines: map[line]*waitingLine{}, pulls: map[*PullRequestWaiter]struct{}{}}
}

func (ws *Waiters) Attach(p *write.Pipeline) {
	p.AfterCommit(ws.Committed)
}

func (ws *Waiters) Join(boardID, accountID int64) *Waiter {
	return ws.join(line{boardID: boardID}, accountID)
}

func (ws *Waiters) JoinReviews(boardID, accountID int64) *Waiter {
	return ws.join(line{boardID: boardID, reviews: true}, accountID)
}

func (ws *Waiters) join(l line, accountID int64) *Waiter {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	b := ws.lines[l]
	if b == nil {
		b = &waitingLine{}
		ws.lines[l] = b
	}
	w := &Waiter{waiters: ws, line: l, accountID: accountID, wake: make(chan struct{}, 1), state: waiterTrying, tried: b.clock}
	b.queue = append(b.queue, w)
	return w
}

func (ws *Waiters) Parked(boardID int64) int {
	return ws.parked(line{boardID: boardID})
}

func (ws *Waiters) ParkedReviews(boardID int64) int {
	return ws.parked(line{boardID: boardID, reviews: true})
}

func (ws *Waiters) parked(l line) int {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	b := ws.lines[l]
	if b == nil {
		return 0
	}
	return b.parked()
}

func (b *waitingLine) parked() int {
	parked := 0
	for _, w := range b.queue {
		if w.state == waiterParked {
			parked++
		}
	}
	return parked
}

func (w *Waiter) Park(ctx context.Context) bool {
	w.park()
	for {
		select {
		case <-w.wake:
			if w.try() {
				return true
			}
		case <-ctx.Done():
			select {
			case <-w.wake:
				return w.try()
			default:
				return false
			}
		}
	}
}

func (w *Waiter) Leave() {
	w.waiters.mu.Lock()
	defer w.waiters.mu.Unlock()
	b := w.waiters.lines[w.line]
	if b == nil {
		return
	}
	i := slices.Index(b.queue, w)
	if i < 0 {
		return
	}
	b.queue = slices.Delete(b.queue, i, i+1)
	w.letGo()
	if len(b.queue) == 0 {
		delete(w.waiters.lines, w.line)
		return
	}
	b.handOut()
}

func (w *Waiter) park() {
	w.waiters.mu.Lock()
	defer w.waiters.mu.Unlock()
	w.letGo()
	w.state = waiterParked
	if w.returned {
		w.rouse()
	}
	w.waiters.lines[w.line].handOut()
}

func (w *Waiter) try() bool {
	w.waiters.mu.Lock()
	defer w.waiters.mu.Unlock()
	b := w.waiters.lines[w.line]
	if w.offer == nil && !w.returned {
		w.letGo()
		w.state = waiterParked
		b.handOut()
		return false
	}
	w.state = waiterTrying
	w.tried = b.clock
	w.returned = false
	return true
}

func (w *Waiter) rouse() {
	w.state = waiterWoken
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Waiter) letGo() {
	if w.offer != nil {
		w.offer.holder = nil
		w.offer = nil
	}
	w.robbed = false
}

func (ws *Waiters) Committed(events []Event) {
	changes := map[int64]*workChanges{}
	var order []int64
	for _, e := range events {
		if e.Entity == write.EntityPullRequest {
			ws.pullRequestChanged(e)
		}
		if e.Entity != write.EntityTicket && e.Entity != write.EntityClaim {
			continue
		}
		c := changes[e.BoardID]
		if c == nil {
			c = &workChanges{}
			changes[e.BoardID] = c
			order = append(order, e.BoardID)
		}
		c.add(e)
	}
	for _, boardID := range order {
		if err := ws.announce(boardID, *changes[boardID]); err != nil {
			ws.logger.Error("waiting requests were not told about new work", slog.Int64("board_id", boardID), slog.Any("error", err))
		}
	}
}

func (c *workChanges) add(e Event) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(e.Change, &fields); err != nil {
		return
	}
	for _, name := range []string{"column", "closed", "blocked_by", "priority", "ai_agent", "epic", "attention", "claim"} {
		if _, ok := fields[name]; ok {
			c.tickets = append(c.tickets, e.EntityID)
			break
		}
	}
	for _, name := range []string{"column", "closed", "claim", "review_claim"} {
		if _, ok := fields[name]; ok {
			c.reviews = append(c.reviews, e.EntityID)
			break
		}
	}
	if claim, ok := fields["claim"]; ok && string(claim) != "null" {
		c.claimed = append(c.claimed, e.EntityID)
	}
	if _, ok := fields["column"]; ok {
		c.moved = append(c.moved, e.EntityID)
	} else if _, ok := fields["closed"]; ok {
		c.closed = append(c.closed, e.EntityID)
	}
}

func (ws *Waiters) announce(boardID int64, c workChanges) error {
	return errors.Join(
		ws.restock(line{boardID: boardID}, len(c.tickets), func(ctx context.Context, q *store.Queries, open []int64) (supply, error) {
			return freeTickets(ctx, q, boardID, c, open)
		}),
		ws.restock(line{boardID: boardID, reviews: true}, len(c.reviews), func(ctx context.Context, q *store.Queries, open []int64) (supply, error) {
			return freeReviews(ctx, q, boardID, c, open)
		}),
	)
}

func freeTickets(ctx context.Context, q *store.Queries, boardID int64, c workChanges, open []int64) (supply, error) {
	var s supply
	var err error
	if len(c.claimed) > 0 {
		s.returned, err = q.ListReturnedAuthors(ctx, db.ListReturnedAuthorsParams{BoardID: boardID, TicketIds: c.claimed})
		if err != nil {
			return supply{}, err
		}
	}
	s.fresh, err = q.ListAvailableTickets(ctx, db.ListAvailableTicketsParams{BoardID: boardID, TicketIds: c.tickets, MovedIds: c.moved, ClosedIds: c.closed})
	if err != nil || len(open) == 0 {
		return s, err
	}
	s.still, err = q.ListAvailableTickets(ctx, db.ListAvailableTicketsParams{BoardID: boardID, TicketIds: open})
	return s, err
}

func freeReviews(ctx context.Context, q *store.Queries, boardID int64, c workChanges, open []int64) (supply, error) {
	model, err := settings.Resolve(ctx, q, boardID, settings.ReviewModel)
	if err != nil {
		return supply{}, err
	}
	params := db.ListAvailableReviewsParams{BoardID: boardID, TicketIds: c.reviews}
	if model == string(authz.ReviewAgent) {
		params.IncludeAgentApproved = 1
	}
	var s supply
	s.fresh, err = q.ListAvailableReviews(ctx, params)
	if err != nil || len(open) == 0 {
		return s, err
	}
	params.TicketIds = open
	s.still, err = q.ListAvailableReviews(ctx, params)
	return s, err
}

func (ws *Waiters) restock(l line, changed int, find func(ctx context.Context, q *store.Queries, open []int64) (supply, error)) error {
	if changed == 0 {
		return nil
	}
	ws.announcing.Lock()
	defer ws.announcing.Unlock()
	open, waiting := ws.open(l)
	if !waiting {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), availabilityTimeout)
	defer cancel()
	var s supply
	err := ws.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		s, err = find(ctx, q, open)
		return err
	})
	if err != nil {
		return fmt.Errorf("events: find the available tickets: %w", err)
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if b := ws.lines[l]; b != nil {
		b.giveBack(s.returned)
		b.withdraw(s.still)
		b.add(s.fresh)
		b.handOut()
	}
	return nil
}

func (ws *Waiters) open(l line) (ticketIDs []int64, waiting bool) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	b := ws.lines[l]
	if b == nil {
		return nil, false
	}
	for _, o := range b.openings {
		ticketIDs = append(ticketIDs, o.ticketID)
	}
	return ticketIDs, true
}

func (b *waitingLine) giveBack(authors []int64) {
	for _, w := range b.queue {
		if !slices.Contains(authors, w.accountID) {
			continue
		}
		w.returned = true
		if w.state == waiterParked {
			w.rouse()
		}
	}
}

func (b *waitingLine) withdraw(still []int64) {
	b.openings = slices.DeleteFunc(b.openings, func(o *opening) bool {
		if slices.Contains(still, o.ticketID) {
			return false
		}
		if o.holder != nil {
			o.holder.offer = nil
			o.holder.robbed = true
		}
		return true
	})
}

func (b *waitingLine) add(fresh []int64) {
	for _, id := range fresh {
		b.clock++
		i := slices.IndexFunc(b.openings, func(o *opening) bool { return o.ticketID == id })
		if i >= 0 {
			b.openings[i].announced = b.clock
			continue
		}
		b.openings = append(b.openings, &opening{ticketID: id, announced: b.clock})
	}
}

func (b *waitingLine) handOut() {
	b.openings = slices.DeleteFunc(b.openings, func(o *opening) bool {
		if o.holder != nil {
			return false
		}
		w := b.taker(o)
		if w == nil {
			return !b.mayStillBeWanted(o)
		}
		w.offer, o.holder, w.robbed = o, w, false
		if w.state == waiterParked {
			w.rouse()
		}
		return false
	})
}

func (b *waitingLine) taker(o *opening) *Waiter {
	for _, w := range b.queue {
		if w.robbed {
			return w
		}
	}
	for _, w := range b.queue {
		if w.state == waiterParked && w.tried < o.announced {
			return w
		}
	}
	return nil
}

func (b *waitingLine) mayStillBeWanted(o *opening) bool {
	return slices.ContainsFunc(b.queue, func(w *Waiter) bool {
		return w.state == waiterTrying && w.tried < o.announced
	})
}
