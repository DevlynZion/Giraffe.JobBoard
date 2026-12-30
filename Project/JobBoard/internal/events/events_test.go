package events

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fixture struct {
	store    *store.Store
	pipeline *write.Pipeline
	hub      *Hub
	feed     *Feed
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, q := range []string{
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'mallory', 'mallory', 'human', 1)`,
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1), (2, 'XY', 'Other', 1, 1), (3, 'DEL', 'Deleted', 1, 1)`,
		`UPDATE board SET deleted_at = 5 WHERE id = 3`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (2, 2, 1), (3, 1, 1)`,
		`INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (10, 1, 42, 'Answer', 'a', 1, 1), (11, 1, 43, 'Other', 'b', 1, 1)`,
		`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (20, 1, 3, 'Epic', 1, 1)`,
	} {
		if _, err := s.Task.Writer.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	p := write.New(s, nil)
	h := NewHub(HubOptions{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	h.Attach(p)
	return &fixture{store: s, pipeline: p, hub: h, feed: NewFeed(s, h)}
}

type change struct {
	board  int64
	entity write.Entity
	id     int64
	fields any
}

func (f *fixture) write(t *testing.T, changes ...change) {
	t.Helper()
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		for _, c := range changes {
			if err := w.Event(c.board, c.entity, c.id, c.fields); err != nil {
				return write.Result{}, err
			}
		}
		return write.Result{}, nil
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
}

func ticketChange(id int64, fields map[string]any) change {
	return change{board: 1, entity: write.EntityTicket, id: id, fields: fields}
}

func receive(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("channel closed")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

func expectNone(t *testing.T, ch <-chan Event) {
	t.Helper()
	select {
	case e, ok := <-ch:
		if ok {
			t.Fatalf("unexpected event %+v", e)
		}
		t.Fatal("channel closed")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCommittedWritesFanOutToBoardSubscribers(t *testing.T) {
	f := newFixture(t)
	gj, cancelGJ := f.hub.Subscribe(1, Filter{})
	defer cancelGJ()
	other, cancelOther := f.hub.Subscribe(2, Filter{})
	defer cancelOther()
	f.write(t, ticketChange(10, map[string]any{"title": "New"}))
	e := receive(t, gj)
	if e.BoardID != 1 || e.Seq != 1 || e.Entity != write.EntityTicket || e.EntityID != 10 || string(e.Change) != `{"title":"New"}` {
		t.Fatalf("event = %+v", e)
	}
	expectNone(t, other)
}

func TestRolledBackWritesPublishNothing(t *testing.T) {
	f := newFixture(t)
	ch, cancel := f.hub.Subscribe(1, Filter{})
	defer cancel()
	boom := errors.New("boom")
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		if err := w.Event(1, write.EntityTicket, 10, map[string]any{"title": "Lost"}); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	expectNone(t, ch)
	f.write(t, ticketChange(10, map[string]any{"title": "Kept"}))
	if e := receive(t, ch); e.Seq != 1 || string(e.Change) != `{"title":"Kept"}` {
		t.Fatalf("event after rollback = %+v", e)
	}
}

func TestFilterLimitsToEntityAndItsReferences(t *testing.T) {
	f := newFixture(t)
	ticket, cancelTicket := f.hub.Subscribe(1, Filter{Entity: write.EntityTicket, ID: 10})
	defer cancelTicket()
	epic, cancelEpic := f.hub.Subscribe(1, Filter{Entity: write.EntityEpic, ID: 20})
	defer cancelEpic()
	f.write(t,
		ticketChange(11, map[string]any{"title": "Not this one"}),
		ticketChange(10, map[string]any{"title": "This one"}),
		change{board: 1, entity: write.EntityComment, id: 5, fields: map[string]any{"ticket_id": 10, "body": "hi"}},
		change{board: 1, entity: write.EntityTicket, id: 11, fields: map[string]any{"epic_id": 20}},
		change{board: 1, entity: write.EntityEpic, id: 20, fields: map[string]any{"title": "Renamed"}},
	)
	if e := receive(t, ticket); e.EntityID != 10 || e.Entity != write.EntityTicket {
		t.Fatalf("ticket stream first = %+v", e)
	}
	if e := receive(t, ticket); e.Entity != write.EntityComment || e.EntityID != 5 {
		t.Fatalf("ticket stream second = %+v", e)
	}
	expectNone(t, ticket)
	if e := receive(t, epic); e.Entity != write.EntityTicket || e.EntityID != 11 || e.Seq != 4 {
		t.Fatalf("epic stream first = %+v", e)
	}
	if e := receive(t, epic); e.Entity != write.EntityEpic || e.EntityID != 20 {
		t.Fatalf("epic stream second = %+v", e)
	}
	expectNone(t, epic)
}

func TestSlowSubscriberIsDropped(t *testing.T) {
	h := NewHub(HubOptions{Buffer: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	slow, cancelSlow := h.Subscribe(1, Filter{})
	defer cancelSlow()
	fast, cancelFast := h.Subscribe(1, Filter{})
	defer cancelFast()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range fast {
		}
	}()
	for seq := int64(1); seq <= 3; seq++ {
		h.Publish([]Event{{BoardID: 1, Seq: seq, Entity: write.EntityTicket, EntityID: 1, Change: json.RawMessage(`{}`)}})
		time.Sleep(10 * time.Millisecond)
	}
	var got []int64
	for e := range slow {
		got = append(got, e.Seq)
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("slow subscriber got %v before being dropped", got)
	}
	if n := h.Subscribers(1); n != 1 {
		t.Fatalf("subscribers = %d, want 1", n)
	}
	cancelFast()
	<-done
	if n := h.Subscribers(1); n != 0 {
		t.Fatalf("subscribers after cancel = %d", n)
	}
	cancelFast()
}

func TestPublishReturnsWithoutBlockingOnFullSubscribers(t *testing.T) {
	h := NewHub(HubOptions{Buffer: 1, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for range 50 {
		_, cancel := h.Subscribe(1, Filter{})
		defer cancel()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for seq := int64(1); seq <= 100; seq++ {
			h.Publish([]Event{{BoardID: 1, Seq: seq, Entity: write.EntityBoard, EntityID: 1, Change: json.RawMessage(`{}`)}})
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked")
	}
	if n := h.Subscribers(1); n != 0 {
		t.Fatalf("subscribers = %d, want all dropped", n)
	}
}

func TestCoalesceMergesBurstsPerEntity(t *testing.T) {
	at := func(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
	burst := []Event{
		{Seq: 1, At: at(1), Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{"title":"A","stage":"ready"}`)},
		{Seq: 2, At: at(2), Entity: write.EntityEpic, EntityID: 20, Change: json.RawMessage(`{"title":"E"}`)},
		{Seq: 3, At: at(3), Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{"title":"B","priority":"high"}`)},
		{Seq: 4, At: at(4), Entity: write.EntityTicket, EntityID: 11, Change: json.RawMessage(`{"title":"Other"}`)},
	}
	got := Coalesce(burst)
	if len(got) != 3 {
		t.Fatalf("messages = %+v", got)
	}
	want := []struct {
		seq    int64
		entity write.Entity
		id     int64
		change string
	}{
		{2, write.EntityEpic, 20, `{"title":"E"}`},
		{3, write.EntityTicket, 10, `{"priority":"high","stage":"ready","title":"B"}`},
		{4, write.EntityTicket, 11, `{"title":"Other"}`},
	}
	for i, w := range want {
		m := got[i]
		if m.Seq != w.seq || m.Entity != w.entity || m.EntityID != w.id || string(m.Change) != w.change {
			t.Errorf("message %d = %+v change %s, want %+v", i, m, m.Change, w)
		}
	}
	if !got[1].At.Equal(at(3)) {
		t.Errorf("merged message time = %v", got[1].At)
	}
}

func TestCoalesceNonObjectChangeReplaces(t *testing.T) {
	got := Coalesce([]Event{
		{Seq: 1, Entity: write.EntityBoard, EntityID: 1, Change: json.RawMessage(`{"name":"A"}`)},
		{Seq: 2, Entity: write.EntityBoard, EntityID: 1, Change: json.RawMessage(`null`)},
	})
	if len(got) != 1 || string(got[0].Change) != `null` {
		t.Fatalf("messages = %+v", got)
	}
	if Coalesce(nil) != nil {
		t.Fatal("Coalesce(nil) should be nil")
	}
}

func TestOpenRejectsNonMembersAndUnknownBoards(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name    string
		account int64
		key     string
	}{
		{"non-member", 2, "GJ"},
		{"unknown board", 1, "NOPE"},
		{"deleted board", 1, "DEL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.feed.Open(context.Background(), tc.account, tc.key, Selector{})
			if contract.CodeOf(err) != contract.NotFound {
				t.Fatalf("err = %v, want not_found", err)
			}
		})
	}
	if n := f.hub.Subscribers(1); n != 0 {
		t.Fatalf("rejected opens left %d subscribers", n)
	}
}

func TestOpenResolvesSelectors(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		sel  Selector
		want Filter
		code contract.Code
	}{
		{Selector{}, Filter{}, contract.OK},
		{Selector{Ticket: "GJ-42"}, Filter{Entity: write.EntityTicket, ID: 10}, contract.OK},
		{Selector{Epic: "GJ-E3"}, Filter{Entity: write.EntityEpic, ID: 20}, contract.OK},
		{Selector{Ticket: "GJ-99"}, Filter{}, contract.NotFound},
		{Selector{Epic: "GJ-E9"}, Filter{}, contract.NotFound},
		{Selector{Ticket: "XY-42"}, Filter{}, contract.InvalidInput},
		{Selector{Ticket: "GJ-042"}, Filter{}, contract.InvalidInput},
		{Selector{Ticket: "GJ-E3"}, Filter{}, contract.InvalidInput},
		{Selector{Epic: "GJ-3"}, Filter{}, contract.InvalidInput},
		{Selector{Ticket: "GJ-42", Epic: "GJ-E3"}, Filter{}, contract.InvalidInput},
	}
	for _, tc := range cases {
		s, err := f.feed.Open(context.Background(), 1, "GJ", tc.sel)
		if tc.code != contract.OK {
			if contract.CodeOf(err) != tc.code {
				t.Errorf("%+v: err = %v, want %s", tc.sel, err, tc.code)
			}
			continue
		}
		if err != nil {
			t.Errorf("%+v: %v", tc.sel, err)
			continue
		}
		if s.Filter != tc.want || s.BoardID != 1 || s.BoardKey != "GJ" {
			t.Errorf("%+v: stream = %+v", tc.sel, s)
		}
		s.Close()
	}
}

func TestResumeDecidesReplayOrRefresh(t *testing.T) {
	f := newFixture(t)
	s, err := f.feed.Open(context.Background(), 1, "GJ", Selector{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(last string, want Resume) {
		t.Helper()
		got, err := f.feed.Resume(context.Background(), s, last)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("Resume(%q) = %+v, want %+v", last, got, want)
		}
	}
	check("", Resume{Head: 0})
	check("0", Resume{Head: 0, Replay: true})
	check("1", Resume{Head: 0, Refresh: true})
	for range 5 {
		f.write(t, ticketChange(10, map[string]any{"title": "x"}))
	}
	check("", Resume{Head: 5})
	check("0", Resume{Head: 5, Replay: true})
	check("3", Resume{Head: 5, After: 3, Replay: true})
	check(" 5 ", Resume{Head: 5, After: 5, Replay: true})
	check("6", Resume{Head: 5, Refresh: true})
	check("-1", Resume{Head: 5, Refresh: true})
	check("abc", Resume{Head: 5, Refresh: true})
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE board_id = 1 AND seq <= 2`); err != nil {
		t.Fatal(err)
	}
	check("0", Resume{Head: 5, Refresh: true})
	check("1", Resume{Head: 5, Refresh: true})
	check("2", Resume{Head: 5, After: 2, Replay: true})
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE board_id = 1`); err != nil {
		t.Fatal(err)
	}
	check("4", Resume{Head: 5, Refresh: true})
	check("5", Resume{Head: 5, After: 5, Replay: true})
}

func TestReplayReturnsExactlyTheMissedEvents(t *testing.T) {
	f := newFixture(t)
	f.feed.page = 2
	for i := range 7 {
		f.write(t, ticketChange(10+int64(i%2), map[string]any{"n": i}))
	}
	f.write(t, change{board: 2, entity: write.EntityBoard, id: 2, fields: map[string]any{"name": "other board"}})
	all, err := f.feed.Open(context.Background(), 1, "GJ", Selector{})
	if err != nil {
		t.Fatal(err)
	}
	defer all.Close()
	var seqs []int64
	batches := 0
	err = f.feed.Replay(context.Background(), all, 2, 6, func(batch []Event) error {
		batches++
		for _, e := range batch {
			if e.BoardID != 1 {
				t.Errorf("event from board %d", e.BoardID)
			}
			seqs = append(seqs, e.Seq)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seqs) != 4 || seqs[0] != 3 || seqs[3] != 6 || batches != 2 {
		t.Fatalf("replayed %v in %d batches", seqs, batches)
	}
	only, err := f.feed.Open(context.Background(), 1, "GJ", Selector{Ticket: "GJ-43"})
	if err != nil {
		t.Fatal(err)
	}
	defer only.Close()
	seqs = nil
	err = f.feed.Replay(context.Background(), only, 0, 7, func(batch []Event) error {
		for _, e := range batch {
			seqs = append(seqs, e.Seq)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(seqs) != 3 || seqs[0] != 2 || seqs[1] != 4 || seqs[2] != 6 {
		t.Fatalf("filtered replay = %v", seqs)
	}
	stop := errors.New("stop")
	if err := f.feed.Replay(context.Background(), all, 0, 7, func([]Event) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("callback error = %v", err)
	}
}

func quietHub(hold time.Duration) *Hub {
	return NewHub(HubOptions{ReorderHold: hold, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
}

func seqEvent(seq int64) Event {
	return Event{BoardID: 1, Seq: seq, Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{}`)}
}

func TestHubDeliversOutOfOrderPublishesInSeqOrder(t *testing.T) {
	h := quietHub(time.Hour)
	ch, cancel := h.Subscribe(1, Filter{})
	defer cancel()
	h.observeHead(1, 4)
	h.Publish([]Event{seqEvent(6)})
	expectNone(t, ch)
	h.Publish([]Event{seqEvent(5)})
	for _, want := range []int64{5, 6} {
		if e := receive(t, ch); e.Seq != want {
			t.Fatalf("seq = %d, want %d", e.Seq, want)
		}
	}
	h.Publish([]Event{seqEvent(8), seqEvent(7)})
	for _, want := range []int64{7, 8} {
		if e := receive(t, ch); e.Seq != want {
			t.Fatalf("seq = %d, want %d", e.Seq, want)
		}
	}
	expectNone(t, ch)
}

func TestHubReleasesHeldEventsPastAGapAndStillDeliversLateOnes(t *testing.T) {
	h := quietHub(30 * time.Millisecond)
	ch, cancel := h.Subscribe(1, Filter{})
	defer cancel()
	h.observeHead(1, 0)
	h.Publish([]Event{seqEvent(3), seqEvent(2)})
	for _, want := range []int64{2, 3} {
		if e := receive(t, ch); e.Seq != want {
			t.Fatalf("seq = %d, want %d", e.Seq, want)
		}
	}
	h.Publish([]Event{seqEvent(1)})
	if e := receive(t, ch); e.Seq != 1 {
		t.Fatalf("late seq = %d, want 1", e.Seq)
	}
	h.Publish([]Event{seqEvent(4)})
	if e := receive(t, ch); e.Seq != 4 {
		t.Fatalf("seq after release = %d, want 4", e.Seq)
	}
}

func TestHubFirstEventOfAnUnseenBoardSetsTheOrder(t *testing.T) {
	h := quietHub(time.Hour)
	ch, cancel := h.Subscribe(1, Filter{})
	defer cancel()
	h.Publish([]Event{seqEvent(10)})
	if e := receive(t, ch); e.Seq != 10 {
		t.Fatalf("seq = %d", e.Seq)
	}
	h.observeHead(1, 3)
	h.Publish([]Event{seqEvent(11)})
	if e := receive(t, ch); e.Seq != 11 {
		t.Fatalf("seq = %d, want 11 (an existing order is kept)", e.Seq)
	}
}

func TestCoalesceMergesInSeqOrderWhateverTheArrivalOrder(t *testing.T) {
	got := Coalesce([]Event{
		{Seq: 3, Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{"title":"new"}`)},
		{Seq: 2, Entity: write.EntityTicket, EntityID: 11, Change: json.RawMessage(`{"title":"B"}`)},
		{Seq: 1, Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{"title":"old","stage":"ready"}`)},
	})
	if len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 3 || string(got[1].Change) != `{"stage":"ready","title":"new"}` {
		t.Fatalf("messages = %+v", got)
	}
}

func TestReplayReportsEventsPrunedWhileItRuns(t *testing.T) {
	for name, tc := range map[string]struct {
		before, during int64
		want           []int64
	}{
		"nothing missed was pruned":            {before: 2, during: 4, want: []int64{3, 4, 5, 6, 7, 8}},
		"pruned after the resume was decided":  {before: 5},
		"all pruned after it was decided":      {before: 8},
		"pruned between two pages":             {during: 5, want: []int64{3, 4}},
		"everything pruned between two pages":  {during: 8, want: []int64{3, 4}},
		"only the next event was pruned early": {before: 3},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.feed.page = 2
			for i := range 8 {
				f.write(t, ticketChange(10, map[string]any{"n": i}))
			}
			prune := func(until int64) {
				t.Helper()
				if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE board_id = 1 AND seq <= ?`, until); err != nil {
					t.Fatal(err)
				}
			}
			s, err := f.feed.Open(context.Background(), 1, "GJ", Selector{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			resume, err := f.feed.Resume(context.Background(), s, "2")
			if err != nil || !resume.Replay {
				t.Fatalf("Resume = %+v, %v; want a replay", resume, err)
			}
			prune(tc.before)
			var got []int64
			err = f.feed.Replay(context.Background(), s, resume.After, resume.Head, func(batch []Event) error {
				for _, e := range batch {
					got = append(got, e.Seq)
				}
				prune(tc.during)
				return nil
			})
			complete := len(tc.want) == 6
			if complete && err != nil || !complete && !errors.Is(err, ErrPruned) {
				t.Errorf("error = %v, want ErrPruned: %v", err, !complete)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("replayed %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFilteredReplayReportsPrunedEvents(t *testing.T) {
	f := newFixture(t)
	for range 4 {
		f.write(t, ticketChange(10, map[string]any{"title": "x"}))
	}
	s, err := f.feed.Open(context.Background(), 1, "GJ", Selector{Ticket: "GJ-43"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	quiet := func([]Event) error { t.Error("an unrelated event was sent"); return nil }
	if err := f.feed.Replay(context.Background(), s, 1, 4, quiet); err != nil {
		t.Errorf("replay without a match = %v", err)
	}
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE seq <= 2`); err != nil {
		t.Fatal(err)
	}
	if err := f.feed.Replay(context.Background(), s, 1, 4, quiet); !errors.Is(err, ErrPruned) {
		t.Errorf("replay after pruning = %v, want ErrPruned", err)
	}
}

func TestCheckMemberFollowsTheMembershipAndTheBoard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	stream, err := f.feed.Open(ctx, 1, "GJ", Selector{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := f.feed.CheckMember(ctx, 1, stream); err != nil {
		t.Fatalf("member: %v", err)
	}
	if err := f.feed.CheckMember(ctx, 2, stream); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("non-member: %v", err)
	}
	if _, err := f.store.Task.Writer.ExecContext(ctx, `UPDATE board SET key = 'NEW' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := f.feed.CheckMember(ctx, 1, stream); err != nil {
		t.Errorf("member after the key changed: %v", err)
	}
	if _, err := f.store.Task.Writer.ExecContext(ctx, `UPDATE board SET deleted_at = 5 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := f.feed.CheckMember(ctx, 1, stream); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("deleted board: %v", err)
	}
	if err := f.store.Task.Reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.feed.CheckMember(ctx, 1, stream); contract.CodeOf(err) != contract.Internal {
		t.Errorf("store failure: %v", err)
	}
}
