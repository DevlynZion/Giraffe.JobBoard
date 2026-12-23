package events

import "testing"

func TestParkedClaimNextCountsEveryBoardButNoReviews(t *testing.T) {
	ws := NewWaiters(nil, nil)
	for _, w := range []*Waiter{ws.Join(1, 1), ws.Join(2, 1), ws.JoinReviews(1, 1)} {
		w.park()
	}
	ws.Join(1, 2)
	if n := ws.ParkedClaimNext(); n != 2 {
		t.Errorf("parked = %d, want 2", n)
	}
}
