package events

import (
	"context"
	"testing"
	"time"
)

const waitersBoard = 1

func (ws *Waiters) offerAll(fresh ...int64) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	b := ws.lines[line{boardID: waitersBoard}]
	b.add(fresh)
	b.handOut()
}

func (ws *Waiters) keepOnly(still ...int64) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	b := ws.lines[line{boardID: waitersBoard}]
	b.withdraw(still)
	b.handOut()
}

func parkedWaiters(ws *Waiters, n int) []*Waiter {
	out := make([]*Waiter, n)
	for i := range out {
		out[i] = ws.Join(waitersBoard, 0)
		out[i].park()
	}
	return out
}

func wantOffer(t *testing.T, w *Waiter, ticketID int64) {
	t.Helper()
	var got int64
	if w.offer != nil {
		got = w.offer.ticketID
	}
	if got != ticketID {
		t.Errorf("offered ticket %d, want %d", got, ticketID)
	}
}

func TestEachNewTicketWakesTheNextWaiterInLine(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := parkedWaiters(ws, 3)
	ws.offerAll(10, 11)
	wantOffer(t, w[0], 10)
	wantOffer(t, w[1], 11)
	wantOffer(t, w[2], 0)
	if n := ws.Parked(waitersBoard); n != 1 {
		t.Errorf("parked = %d, want 1", n)
	}
	ws.offerAll(10)
	wantOffer(t, w[2], 0)
}

func TestATicketNobodyTookGoesDownTheLineOnce(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := parkedWaiters(ws, 2)
	ws.offerAll(10)
	if !w[0].try() {
		t.Fatal("the woken waiter has nothing to try")
	}
	w[0].park()
	wantOffer(t, w[0], 0)
	wantOffer(t, w[1], 10)
	if !w[1].try() {
		t.Fatal("the second waiter has nothing to try")
	}
	w[1].park()
	wantOffer(t, w[0], 0)
	wantOffer(t, w[1], 0)
	ws.offerAll(10)
	wantOffer(t, w[0], 10)
}

func TestWaitersThatTakeEachOthersTicketsWakeNobodyElse(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := parkedWaiters(ws, 3)
	ws.offerAll(10)
	if !w[0].try() {
		t.Fatal("the first waiter has nothing to try")
	}
	ws.offerAll(11)
	if !w[1].try() {
		t.Fatal("the second waiter has nothing to try")
	}
	ws.keepOnly(11)
	wantOffer(t, w[0], 0)
	w[1].Leave()
	wantOffer(t, w[0], 11)
	wantOffer(t, w[2], 0)
	w[0].park()
	wantOffer(t, w[0], 11)
	wantOffer(t, w[2], 0)
}

func TestAWaiterWhoseTicketIsGoneParksWithoutATry(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := parkedWaiters(ws, 1)
	ws.offerAll(10)
	ws.keepOnly()
	if w[0].try() || ws.Parked(waitersBoard) != 1 {
		t.Error("the waiter was told to try for a ticket that is gone")
	}
	ws.offerAll(11)
	wantOffer(t, w[0], 11)
}

func TestATicketThatArrivesDuringATryIsNotLost(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := ws.Join(waitersBoard, 0)
	ws.offerAll(10)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !w.Park(ctx) {
		t.Fatal("the waiter slept through a ticket that arrived during its try")
	}
	wantOffer(t, w, 10)
	w.Leave()
	w.Leave()
	if len(ws.lines) != 0 {
		t.Error("the board stays after its last waiter left")
	}
}

func TestLeavingPassesTheWakeUpOn(t *testing.T) {
	ws := NewWaiters(nil, nil)
	w := parkedWaiters(ws, 2)
	ws.offerAll(10)
	w[0].Leave()
	wantOffer(t, w[1], 10)
}

func TestOnlyChangesThatMayFreeWorkAreAnnounced(t *testing.T) {
	for _, c := range []struct {
		change string
		want   workChanges
	}{
		{`{"column":"ready","rank":"b"}`, workChanges{tickets: []int64{1}, moved: []int64{1}, reviews: []int64{1}}},
		{`{"closed":false,"column":"ready"}`, workChanges{tickets: []int64{1}, moved: []int64{1}, reviews: []int64{1}}},
		{`{"closed":true}`, workChanges{tickets: []int64{1}, closed: []int64{1}, reviews: []int64{1}}},
		{`{"blocked_by":[]}`, workChanges{tickets: []int64{1}}},
		{`{"priority":"high"}`, workChanges{tickets: []int64{1}}},
		{`{"ai_agent":null}`, workChanges{tickets: []int64{1}}},
		{`{"epic":"GJ-E1"}`, workChanges{tickets: []int64{1}}},
		{`{"claim":null}`, workChanges{tickets: []int64{1}, reviews: []int64{1}}},
		{`{"review_claim":null}`, workChanges{reviews: []int64{1}}},
		{`{"rank":"b"}`, workChanges{}},
		{`{"title":"New"}`, workChanges{}},
		{`null`, workChanges{}},
	} {
		var got workChanges
		got.add(Event{EntityID: 1, Change: []byte(c.change)})
		if len(got.tickets) != len(c.want.tickets) || len(got.moved) != len(c.want.moved) || len(got.closed) != len(c.want.closed) || len(got.reviews) != len(c.want.reviews) {
			t.Errorf("%s = %+v, want %+v", c.change, got, c.want)
		}
	}
}

func (ws *Waiters) giveBackTo(accountID int64) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.lines[line{boardID: waitersBoard}].giveBack([]int64{accountID})
}

func TestReturnedWorkWakesItsAuthorAndNobodyElse(t *testing.T) {
	ws := NewWaiters(nil, nil)
	other, author := ws.Join(waitersBoard, 1), ws.Join(waitersBoard, 2)
	other.park()
	author.park()
	ws.giveBackTo(2)
	if other.state != waiterParked || author.state != waiterWoken {
		t.Errorf("states = %d and %d, want parked and woken", other.state, author.state)
	}
	if !author.try() {
		t.Error("the author did not try again")
	}
	author.park()
	if author.state != waiterParked {
		t.Error("one returned ticket woke the author twice")
	}
}

func TestReturnedWorkDuringATryIsNotMissed(t *testing.T) {
	ws := NewWaiters(nil, nil)
	author := ws.Join(waitersBoard, 2)
	ws.giveBackTo(2)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if !author.Park(ctx) {
		t.Error("the author waited although its work came back during its try")
	}
}

func TestAnAuthorWithReturnedWorkPassesItsOfferOn(t *testing.T) {
	ws := NewWaiters(nil, nil)
	author, other := ws.Join(waitersBoard, 2), ws.Join(waitersBoard, 1)
	author.park()
	other.park()
	ws.offerAll(10)
	ws.giveBackTo(2)
	wantOffer(t, author, 10)
	if !author.try() {
		t.Fatal("the author did not try again")
	}
	author.Leave()
	wantOffer(t, other, 10)
}
