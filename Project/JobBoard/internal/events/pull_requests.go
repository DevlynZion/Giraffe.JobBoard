package events

import (
	"context"
	"encoding/json"
	"slices"
)

type PullRequestWaiter struct {
	waiters  *Waiters
	boardID  int64
	ticketID int64
	wake     chan struct{}
}

func (ws *Waiters) JoinPullRequests(boardID, ticketID int64) *PullRequestWaiter {
	w := &PullRequestWaiter{waiters: ws, boardID: boardID, ticketID: ticketID, wake: make(chan struct{}, 1)}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.pulls[w] = struct{}{}
	return w
}

func (w *PullRequestWaiter) Park(ctx context.Context) bool {
	select {
	case <-w.wake:
		return true
	case <-ctx.Done():
		return false
	}
}

func (w *PullRequestWaiter) Leave() {
	w.waiters.mu.Lock()
	defer w.waiters.mu.Unlock()
	delete(w.waiters.pulls, w)
}

func (ws *Waiters) WakePullRequests() {
	ws.wakePullRequests(func(*PullRequestWaiter) bool { return true })
}

func (ws *Waiters) WakeBoardPullRequests(boardID int64) {
	ws.wakePullRequests(func(w *PullRequestWaiter) bool { return w.boardID == boardID })
}

func (ws *Waiters) pullRequestChanged(e Event) {
	var change struct {
		TicketIDs []int64 `json:"ticket_ids"`
	}
	if err := json.Unmarshal(e.Change, &change); err != nil {
		return
	}
	ws.wakePullRequests(func(w *PullRequestWaiter) bool { return slices.Contains(change.TicketIDs, w.ticketID) })
}

func (ws *Waiters) wakePullRequests(concerns func(*PullRequestWaiter) bool) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	for w := range ws.pulls {
		if !concerns(w) {
			continue
		}
		select {
		case w.wake <- struct{}{}:
		default:
		}
	}
}
