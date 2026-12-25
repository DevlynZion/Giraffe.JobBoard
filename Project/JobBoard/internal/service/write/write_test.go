package write

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var fixedNow = time.UnixMilli(1_700_000_000_000).UTC()

type recorder struct {
	calls  int
	events []Event
}

func (r *recorder) listen(events []Event) {
	r.calls++
	r.events = append(r.events, events...)
}

func setup(t *testing.T) (*store.Store, *Pipeline, *recorder) {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	exec(t, s, `INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1)`)
	exec(t, s, `INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (2, 'bob', 'bob', 'human', 1)`)
	exec(t, s, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'AB', 'Alpha', 1, 1), (2, 'CD', 'Gamma', 1, 1)`)
	exec(t, s, `INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (1, 1, 1, 'First', 'a', 1, 1)`)
	p := New(s, func() time.Time { return fixedNow })
	r := &recorder{}
	p.AfterCommit(r.listen)
	return s, p, r
}

func exec(t *testing.T, s *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := s.Task.Writer.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func count(t *testing.T, s *store.Store, table string) int {
	t.Helper()
	var n int
	if err := s.Task.Reader.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func eventSeq(t *testing.T, s *store.Store, boardID int64) int64 {
	t.Helper()
	var seq int64
	if err := s.Task.Reader.QueryRowContext(context.Background(), "SELECT event_seq FROM board WHERE id = ?", boardID).Scan(&seq); err != nil {
		t.Fatalf("event_seq: %v", err)
	}
	return seq
}

func userMeta(key string, hash []byte) Meta {
	return Meta{ActorID: 1, Interface: InterfaceAPI, RequestKey: key, RequestHash: hash}
}

func fullWrite(w *W) (Result, error) {
	if err := w.Activity(ActivityEntry{BoardID: 1, TicketID: 1, Action: "ticket.edit", Field: "title", OldValue: "First", NewValue: "Second"}); err != nil {
		return Result{}, err
	}
	if _, err := w.BumpRevision(1); err != nil {
		return Result{}, err
	}
	if err := w.Event(1, EntityTicket, 1, map[string]any{"title": "Second"}); err != nil {
		return Result{}, err
	}
	return Result{Status: 200, Response: json.RawMessage(`{"ok":true}`)}, nil
}

func TestDoCommitsActivityEventRevisionAndKey(t *testing.T) {
	s, p, r := setup(t)
	result, err := p.Do(context.Background(), userMeta("k1", RequestHash("POST", "/x", []byte("{}"))), fullWrite)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if result.Status != 200 || string(result.Response) != `{"ok":true}` {
		t.Fatalf("result = %+v", result)
	}
	if got := count(t, s, "activity"); got != 1 {
		t.Fatalf("activity rows = %d, want 1", got)
	}
	if got := count(t, s, "board_event"); got != 1 {
		t.Fatalf("board_event rows = %d, want 1", got)
	}
	if got := count(t, s, "idempotency_key"); got != 1 {
		t.Fatalf("idempotency_key rows = %d, want 1", got)
	}
	var revision int64
	if err := s.Task.Reader.QueryRow("SELECT revision FROM ticket WHERE id = 1").Scan(&revision); err != nil || revision != 2 {
		t.Fatalf("revision = %d (%v), want 2", revision, err)
	}
	var actor sql.NullInt64
	var iface, oldValue, newValue string
	var at int64
	row := s.Task.Reader.QueryRow("SELECT actor_id, interface, old_value, new_value, at FROM activity")
	if err := row.Scan(&actor, &iface, &oldValue, &newValue, &at); err != nil {
		t.Fatalf("activity: %v", err)
	}
	if actor.Int64 != 1 || iface != "api" || oldValue != `"First"` || newValue != `"Second"` || at != fixedNow.UnixMilli() {
		t.Fatalf("activity = %v %s %s %s %d", actor, iface, oldValue, newValue, at)
	}
	if r.calls != 1 || len(r.events) != 1 {
		t.Fatalf("listener calls = %d events = %d, want 1 and 1", r.calls, len(r.events))
	}
	ev := r.events[0]
	if ev.BoardID != 1 || ev.Seq != 1 || ev.Entity != EntityTicket || ev.EntityID != 1 || string(ev.Change) != `{"title":"Second"}` || !ev.At.Equal(fixedNow) {
		t.Fatalf("event = %+v", ev)
	}
}

func TestDoErrorKeepsNothing(t *testing.T) {
	s, p, r := setup(t)
	boom := errors.New("boom")
	_, err := p.Do(context.Background(), userMeta("k1", RequestHash("POST", "/x", nil)), func(w *W) (Result, error) {
		if _, err := fullWrite(w); err != nil {
			return Result{}, err
		}
		if _, err := w.PutText("long text"); err != nil {
			return Result{}, err
		}
		return Result{}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
	for _, table := range []string{"activity", "board_event", "idempotency_key", "text_blob"} {
		if got := count(t, s, table); got != 0 {
			t.Fatalf("%s rows = %d, want 0", table, got)
		}
	}
	if got := eventSeq(t, s, 1); got != 0 {
		t.Fatalf("event_seq = %d, want 0", got)
	}
	if r.calls != 0 {
		t.Fatalf("listener calls = %d, want 0", r.calls)
	}
}

func TestDoSameKeySameHashReturnsStoredResult(t *testing.T) {
	s, p, r := setup(t)
	hash := RequestHash("POST", "/x", []byte(`{"a":1}`))
	first, err := p.Do(context.Background(), userMeta("k1", hash), fullWrite)
	if err != nil {
		t.Fatalf("first Do: %v", err)
	}
	called := false
	second, err := p.Do(context.Background(), userMeta("k1", hash), func(*W) (Result, error) {
		called = true
		return Result{Status: 500}, nil
	})
	if err != nil {
		t.Fatalf("second Do: %v", err)
	}
	if called {
		t.Fatal("fn ran for a repeated request key")
	}
	if second.Status != first.Status || string(second.Response) != string(first.Response) {
		t.Fatalf("second = %+v, want %+v", second, first)
	}
	if got := count(t, s, "activity"); got != 1 {
		t.Fatalf("activity rows = %d, want 1", got)
	}
	if r.calls != 1 {
		t.Fatalf("listener calls = %d, want 1", r.calls)
	}
}

func TestDoSameKeyDifferentHashIsRejected(t *testing.T) {
	_, p, _ := setup(t)
	if _, err := p.Do(context.Background(), userMeta("k1", RequestHash("POST", "/x", []byte("a"))), fullWrite); err != nil {
		t.Fatalf("first Do: %v", err)
	}
	called := false
	_, err := p.Do(context.Background(), userMeta("k1", RequestHash("POST", "/x", []byte("b"))), func(*W) (Result, error) {
		called = true
		return Result{}, nil
	})
	if called {
		t.Fatal("fn ran for a reused request key")
	}
	if contract.CodeOf(err) != contract.InvalidInput || !strings.Contains(err.Error(), "request key reused") {
		t.Fatalf("err = %v, want invalid_input request key reused", err)
	}
}

func TestDoKeysAreKeptPerAccount(t *testing.T) {
	s, p, _ := setup(t)
	meta := userMeta("k1", RequestHash("POST", "/x", nil))
	if _, err := p.Do(context.Background(), meta, fullWrite); err != nil {
		t.Fatalf("alice Do: %v", err)
	}
	meta.ActorID = 2
	meta.RequestHash = RequestHash("POST", "/y", nil)
	if _, err := p.Do(context.Background(), meta, fullWrite); err != nil {
		t.Fatalf("bob Do: %v", err)
	}
	if got := count(t, s, "idempotency_key"); got != 2 {
		t.Fatalf("idempotency_key rows = %d, want 2", got)
	}
}

func TestDoWithoutKeyRunsEveryTime(t *testing.T) {
	s, p, _ := setup(t)
	for range 2 {
		if _, err := p.Do(context.Background(), Meta{ActorID: 1, Interface: InterfaceCLI}, fullWrite); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := count(t, s, "activity"); got != 2 {
		t.Fatalf("activity rows = %d, want 2", got)
	}
	if got := count(t, s, "idempotency_key"); got != 0 {
		t.Fatalf("idempotency_key rows = %d, want 0", got)
	}
}

func TestDoKeyWithoutActorIsRejected(t *testing.T) {
	_, p, _ := setup(t)
	_, err := p.Do(context.Background(), Meta{RequestKey: "k1"}, fullWrite)
	if contract.CodeOf(err) != contract.InvalidInput {
		t.Fatalf("err = %v, want invalid_input", err)
	}
}

func TestSystemWriteHasNoActor(t *testing.T) {
	s, p, _ := setup(t)
	if _, err := p.Do(context.Background(), Meta{}, fullWrite); err != nil {
		t.Fatalf("Do: %v", err)
	}
	var actor sql.NullInt64
	var iface string
	if err := s.Task.Reader.QueryRow("SELECT actor_id, interface FROM activity").Scan(&actor, &iface); err != nil {
		t.Fatalf("activity: %v", err)
	}
	if actor.Valid || iface != "system" {
		t.Fatalf("actor = %v interface = %s, want NULL and system", actor, iface)
	}
}

func TestEventSeqIncrementsPerBoardWithoutGaps(t *testing.T) {
	s, p, r := setup(t)
	failed := errors.New("failed")
	for i := range 3 {
		_, err := p.Do(context.Background(), Meta{ActorID: 1}, func(w *W) (Result, error) {
			if err := w.Event(1, EntityTicket, 1, map[string]int{"n": i}); err != nil {
				return Result{}, err
			}
			if err := w.Event(2, EntityBoard, 2, map[string]int{"n": i}); err != nil {
				return Result{}, err
			}
			if err := w.Event(1, EntityTicket, 1, map[string]int{"n": i}); err != nil {
				return Result{}, err
			}
			return Result{}, nil
		})
		if err != nil {
			t.Fatalf("Do %d: %v", i, err)
		}
		_, err = p.Do(context.Background(), Meta{ActorID: 1}, func(w *W) (Result, error) {
			if err := w.Event(1, EntityTicket, 1, map[string]int{}); err != nil {
				return Result{}, err
			}
			return Result{}, failed
		})
		if !errors.Is(err, failed) {
			t.Fatalf("failing Do %d: %v", i, err)
		}
	}
	want := map[int64]int64{1: 0, 2: 0}
	for _, ev := range r.events {
		want[ev.BoardID]++
		if ev.Seq != want[ev.BoardID] {
			t.Fatalf("board %d event seq = %d, want %d", ev.BoardID, ev.Seq, want[ev.BoardID])
		}
	}
	if want[1] != 6 || want[2] != 3 {
		t.Fatalf("events per board = %v, want 6 and 3", want)
	}
	if eventSeq(t, s, 1) != 6 || eventSeq(t, s, 2) != 3 {
		t.Fatalf("event_seq = %d, %d, want 6, 3", eventSeq(t, s, 1), eventSeq(t, s, 2))
	}
	var maxSeq, rows int64
	if err := s.Task.Reader.QueryRow("SELECT max(seq), count(*) FROM board_event WHERE board_id = 1").Scan(&maxSeq, &rows); err != nil || maxSeq != 6 || rows != 6 {
		t.Fatalf("board 1 events max = %d count = %d (%v), want 6 and 6", maxSeq, rows, err)
	}
}

func TestEventOnMissingBoardIsNotFound(t *testing.T) {
	_, p, _ := setup(t)
	_, err := p.Do(context.Background(), Meta{}, func(w *W) (Result, error) {
		return Result{}, w.Event(99, EntityBoard, 99, map[string]any{})
	})
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestBumpRevisionOnMissingTicketIsNotFound(t *testing.T) {
	_, p, _ := setup(t)
	_, err := p.Do(context.Background(), Meta{}, func(w *W) (Result, error) {
		_, err := w.BumpRevision(99)
		return Result{}, err
	})
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("err = %v, want not found", err)
	}
}

func TestPutTextStoresIdenticalTextOnce(t *testing.T) {
	s, p, _ := setup(t)
	var hashes [][]byte
	for range 2 {
		_, err := p.Do(context.Background(), Meta{}, func(w *W) (Result, error) {
			for range 2 {
				hash, err := w.PutText("A long description")
				if err != nil {
					return Result{}, err
				}
				hashes = append(hashes, hash)
			}
			return Result{}, nil
		})
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if got := count(t, s, "text_blob"); got != 1 {
		t.Fatalf("text_blob rows = %d, want 1", got)
	}
	for _, hash := range hashes {
		if string(hash) != string(TextHash("A long description")) {
			t.Fatalf("hash = %x, want SHA-256 of the text", hash)
		}
	}
}

func TestPutTextTooLarge(t *testing.T) {
	_, p, _ := setup(t)
	_, err := p.Do(context.Background(), Meta{}, func(w *W) (Result, error) {
		_, err := w.PutText(strings.Repeat("x", MaxTextBytes+1))
		return Result{}, err
	})
	if !errors.Is(err, errs.ErrTooLarge) {
		t.Fatalf("err = %v, want too large", err)
	}
}

func TestActivityStoresLongTextAsBlobReference(t *testing.T) {
	s, p, _ := setup(t)
	_, err := p.Do(context.Background(), Meta{ActorID: 1}, func(w *W) (Result, error) {
		hash, err := w.PutText("Description body")
		if err != nil {
			return Result{}, err
		}
		return Result{}, w.Activity(ActivityEntry{BoardID: 1, TicketID: 1, Action: "ticket.edit", Field: "description", NewValue: Blob(hash)})
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	var oldValue sql.NullString
	var newValue string
	if err := s.Task.Reader.QueryRow("SELECT old_value, new_value FROM activity").Scan(&oldValue, &newValue); err != nil {
		t.Fatalf("activity: %v", err)
	}
	want := `{"blob":"` + Blob(TextHash("Description body")).Blob + `"}`
	if oldValue.Valid || newValue != want {
		t.Fatalf("old = %v new = %s, want NULL and %s", oldValue, newValue, want)
	}
}

func TestRequestHashCoversMethodPathAndBody(t *testing.T) {
	base := RequestHash("POST", "/a", []byte("b"))
	for _, other := range [][]byte{
		RequestHash("PUT", "/a", []byte("b")),
		RequestHash("POST", "/ab", nil),
		RequestHash("POST", "/a", []byte("c")),
	} {
		if string(other) == string(base) {
			t.Fatal("different requests share a hash")
		}
	}
	if len(base) != 32 {
		t.Fatalf("hash length = %d, want 32", len(base))
	}
}

func TestDoKeyNeedsSHA256Hash(t *testing.T) {
	s, p, _ := setup(t)
	for _, hash := range [][]byte{nil, {}, []byte("short")} {
		called := false
		_, err := p.Do(context.Background(), userMeta("k1", hash), func(*W) (Result, error) {
			called = true
			return Result{}, nil
		})
		if contract.CodeOf(err) != contract.InvalidInput || !errors.Is(err, errs.ErrInvalidInput) {
			t.Fatalf("hash %q: err = %v, want invalid_input", hash, err)
		}
		if called {
			t.Fatalf("hash %q: fn ran", hash)
		}
	}
	if got := count(t, s, "idempotency_key"); got != 0 {
		t.Fatalf("idempotency_key rows = %d, want 0", got)
	}
}

func TestKeyedResultWithoutResponseIsStoredAsNull(t *testing.T) {
	s, p, _ := setup(t)
	meta := userMeta("k1", RequestHash("POST", "/x", nil))
	if _, err := p.Do(context.Background(), meta, func(*W) (Result, error) { return Result{Status: 204}, nil }); err != nil {
		t.Fatalf("Do: %v", err)
	}
	var response string
	if err := s.Task.Reader.QueryRow("SELECT response FROM idempotency_key").Scan(&response); err != nil || response != "null" {
		t.Fatalf("response = %q (%v), want null", response, err)
	}
	replay, err := p.Do(context.Background(), meta, func(*W) (Result, error) { return Result{}, errors.New("ran") })
	if err != nil || replay.Status != 204 || replay.Response != nil {
		t.Fatalf("replay = %+v (%v), want status 204 and no response", replay, err)
	}
}

func TestPanickingListenerDoesNotStopOthers(t *testing.T) {
	_, p, r := setup(t)
	p.AfterCommit(func([]Event) { panic("listener failed") })
	second := &recorder{}
	p.AfterCommit(second.listen)
	if _, err := p.Do(context.Background(), Meta{ActorID: 1}, fullWrite); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if r.calls != 1 || second.calls != 1 {
		t.Fatalf("listener calls = %d, %d, want 1 and 1", r.calls, second.calls)
	}
}

func TestListenersGetTheirOwnEvents(t *testing.T) {
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	exec(t, s, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'AB', 'Alpha', 1, 1)`)
	p := New(s, nil)
	p.AfterCommit(func(events []Event) {
		events[0].Seq = 99
		events[0].BoardID = 99
	})
	second := &recorder{}
	p.AfterCommit(second.listen)
	_, err = p.Do(context.Background(), Meta{}, func(w *W) (Result, error) {
		return Result{}, w.Event(1, EntityBoard, 1, map[string]any{"name": "Alpha"})
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if len(second.events) != 1 || second.events[0].Seq != 1 || second.events[0].BoardID != 1 {
		t.Fatalf("second listener events = %+v, want board 1 seq 1", second.events)
	}
}
