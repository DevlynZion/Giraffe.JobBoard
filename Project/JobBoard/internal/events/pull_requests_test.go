package events

import (
	"context"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func TestPullRequestWaitersWakeForTheirTicketAndBoard(t *testing.T) {
	ws := NewWaiters(nil, nil)
	first, second, other := ws.JoinPullRequests(1, 10), ws.JoinPullRequests(1, 10), ws.JoinPullRequests(2, 20)
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	want := func(when string, w *PullRequestWaiter, woken bool) {
		t.Helper()
		if got := len(w.wake) == 1; got != woken {
			t.Errorf("%s: woken = %v, want %v", when, got, woken)
		}
		if woken && !w.Park(context.Background()) {
			t.Errorf("%s: Park did not return the wake-up", when)
		}
	}
	event := func(entity write.Entity, change string) {
		ws.Committed([]Event{{BoardID: 1, Entity: entity, EntityID: 10, Change: []byte(change)}})
	}
	event(write.EntityPullRequest, `{"checks":"success","ticket_ids":[9,10]}`)
	event(write.EntityPullRequest, `{"checks":"failure","ticket_ids":[10]}`)
	want("a change of the ticket", first, true)
	want("a change of the ticket", second, true)
	want("a change of another ticket", other, false)
	event(write.EntityPullRequest, `{"checks":"success","ticket_ids":[9]}`)
	event(write.EntityPullRequest, `null`)
	event(write.EntityTicket, `{"title":"New","ticket_ids":[10]}`)
	want("no change", first, false)
	if first.Park(ended) {
		t.Error("Park reports a wake-up after the wait ended")
	}
	ws.WakeBoardPullRequests(1)
	want("the board", first, true)
	want("another board", other, false)
	second.Leave()
	<-second.wake
	ws.WakePullRequests()
	want("everyone", first, true)
	want("everyone", other, true)
	want("after leaving", second, false)
	first.Leave()
	other.Leave()
	if len(ws.pulls) != 0 {
		t.Errorf("%d waiters stay after leaving", len(ws.pulls))
	}
}
