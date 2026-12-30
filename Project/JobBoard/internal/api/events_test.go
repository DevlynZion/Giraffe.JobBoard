package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const testAccountHeader = "X-Test-Account"

type headerAuthenticator struct{}

func (headerAuthenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	id, err := strconv.ParseInt(r.Header.Get(testAccountHeader), 10, 64)
	if err != nil {
		return auth.Principal{}, errs.ErrIdentityNotResolved
	}
	return auth.Principal{AccountID: id, Kind: auth.KindHuman, Scope: auth.ScopeFull}, nil
}

type streamAuthenticator struct {
	credentials Authenticator
}

func (a streamAuthenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	if r.Header.Get(testAccountHeader) == "" {
		return a.credentials.Authenticate(r)
	}
	p, err := headerAuthenticator{}.Authenticate(r)
	p.TokenID = p.AccountID
	return p, err
}

type eventsFixture struct {
	store    *store.Store
	pipeline *write.Pipeline
	hub      *events.Hub
	server   *httptest.Server
	sessions *session.Service
	tokens   *token.Service
	ahead    atomic.Int64
}

func newEventsFixture(t *testing.T, opts EventStreamOptions) *eventsFixture {
	t.Helper()
	return newHubEventsFixture(t, opts, events.HubOptions{})
}

func newHubEventsFixture(t *testing.T, opts EventStreamOptions, hubOpts events.HubOptions) *eventsFixture {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, q := range []string{
		`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`,
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'mallory', 'mallory', 'human', 1)`,
		`INSERT INTO api_token (id, account_id, token_hash, hint, created_at) VALUES (1, 1, x'01', 'aaaa', 1), (2, 2, x'02', 'bbbb', 1)`,
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1)`,
		`INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (10, 1, 42, 'Answer', 'a', 1, 1), (11, 1, 43, 'Other', 'b', 1, 1)`,
	} {
		if _, err := s.Task.Writer.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	p := write.New(s, nil)
	hubOpts.Logger = quietLogger()
	hub := events.NewHub(hubOpts)
	hub.Attach(p)
	f := &eventsFixture{store: s, pipeline: p, hub: hub, sessions: session.NewService(s, func() int64 { return 42 }), tokens: token.NewService(s, func() int64 { return 42 })}
	now := func() time.Time { return time.Now().Add(time.Duration(f.ahead.Load())) }
	f.sessions.Now, f.tokens.Now = now, now
	f.sessions.Logger, f.tokens.Logger = quietLogger(), quietLogger()
	f.server = httptest.NewUnstartedServer(nil)
	deps := Deps{Events: events.NewFeed(s, hub), Origins: []string{"http://" + f.server.Listener.Addr().String()}, EventStreams: opts, WebSessions: f.sessions, Tokens: f.tokens}
	h, err := buildHandler(quietLogger(), deps, registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = streamAuthenticator{credentials: NewAuthenticator(f.tokens, f.sessions)}
	f.server.Config.Handler = h
	f.server.Start()
	t.Cleanup(f.server.Close)
	return f
}

func (f *eventsFixture) write(t *testing.T, entity write.Entity, id int64, fields map[string]any) {
	t.Helper()
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		return write.Result{}, w.Event(1, entity, id, fields)
	})
	if err != nil {
		t.Fatalf("write: %v", err)
	}
}

type sseFrame struct {
	event   string
	id      string
	data    string
	retry   string
	comment string
}

type sseClient struct {
	resp   *http.Response
	frames chan sseFrame
	cancel context.CancelFunc
}

func (f *eventsFixture) get(t *testing.T, target string, headers map[string]string) *http.Response {
	t.Helper()
	resp, _ := f.open(t, target, headers)
	return resp
}

func (f *eventsFixture) open(t *testing.T, target string, headers map[string]string) (*http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.server.URL+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.server.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
	})
	return resp, cancel
}

func (f *eventsFixture) stream(t *testing.T, target string, headers map[string]string) *sseClient {
	t.Helper()
	all := map[string]string{testAccountHeader: "1"}
	for k, v := range headers {
		all[k] = v
	}
	resp, cancel := f.open(t, target, all)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
	c := &sseClient{resp: resp, frames: make(chan sseFrame, 64), cancel: cancel}
	go c.read()
	return c
}

func (c *sseClient) read() {
	defer close(c.frames)
	sc := bufio.NewScanner(c.resp.Body)
	var fr sseFrame
	empty := true
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if !empty {
				c.frames <- fr
			}
			fr, empty = sseFrame{}, true
			continue
		}
		empty = false
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "":
			fr.comment = value
		case "event":
			fr.event = value
		case "id":
			fr.id = value
		case "data":
			fr.data = value
		case "retry":
			fr.retry = value
		}
	}
}

func (c *sseClient) next(t *testing.T) sseFrame {
	t.Helper()
	select {
	case fr, ok := <-c.frames:
		if !ok {
			t.Fatal("stream ended")
		}
		return fr
	case <-time.After(3 * time.Second):
		t.Fatal("no frame")
	}
	return sseFrame{}
}

func (c *sseClient) nextEvent(t *testing.T) sseFrame {
	t.Helper()
	for {
		if fr := c.next(t); fr.event != "" {
			return fr
		}
	}
}

func (c *sseClient) expectQuiet(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case fr, ok := <-c.frames:
			if !ok {
				t.Fatal("stream ended")
			}
			if fr.event != "" {
				t.Fatalf("unexpected event %+v", fr)
			}
		case <-deadline:
			return
		}
	}
}

func decodeChange(t *testing.T, fr sseFrame) eventMessage {
	t.Helper()
	if fr.event != "change" {
		t.Fatalf("frame = %+v, want a change event", fr)
	}
	var m eventMessage
	if err := json.Unmarshal([]byte(fr.data), &m); err != nil {
		t.Fatalf("data %q: %v", fr.data, err)
	}
	if fr.id != "" && strconv.FormatInt(m.Seq, 10) != fr.id {
		t.Fatalf("id %q does not match seq %d", fr.id, m.Seq)
	}
	return m
}

func waitSubscribed(t *testing.T, c *sseClient) {
	t.Helper()
	if fr := c.next(t); fr.retry == "" {
		t.Fatalf("first frame = %+v, want the retry hint", fr)
	}
}

func TestEventStreamDeliversLiveChanges(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 20 * time.Millisecond})
	c := f.stream(t, "/api/v1/boards/GJ/events", nil)
	first := c.next(t)
	retry, err := strconv.Atoi(first.retry)
	if err != nil || retry < 1000 || retry > 5000 {
		t.Fatalf("retry hint = %q, want 1000..5000 ms", first.retry)
	}
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "New"})
	m := decodeChange(t, c.nextEvent(t))
	if m.Seq != 1 || m.Entity != "ticket" || m.EntityID != 10 || string(m.Change) != `{"title":"New"}` {
		t.Fatalf("message = %+v change %s", m, m.Change)
	}
	if _, err := time.Parse(time.RFC3339Nano, m.At); err != nil {
		t.Fatalf("at = %q: %v", m.At, err)
	}
}

func TestEventStreamCoalescesBursts(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 300 * time.Millisecond})
	c := f.stream(t, "/api/v1/boards/GJ/events", nil)
	waitSubscribed(t, c)
	_, err := f.pipeline.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		for _, fields := range []map[string]any{{"title": "A", "stage": "ready"}, {"title": "B"}, {"priority": "high"}} {
			if err := w.Event(1, write.EntityTicket, 10, fields); err != nil {
				return write.Result{}, err
			}
		}
		return write.Result{}, w.Event(1, write.EntityTicket, 11, map[string]any{"title": "Other"})
	})
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "C"})
	otherFrame, mergedFrame := c.nextEvent(t), c.nextEvent(t)
	if otherFrame.id != "" || mergedFrame.id != "5" {
		t.Fatalf("ids = %q, %q; want only the batch's last message to carry id 5", otherFrame.id, mergedFrame.id)
	}
	other := decodeChange(t, otherFrame)
	merged := decodeChange(t, mergedFrame)
	if other.Seq != 4 || other.EntityID != 11 {
		t.Fatalf("first message = %+v", other)
	}
	if merged.Seq != 5 || merged.EntityID != 10 || string(merged.Change) != `{"priority":"high","stage":"ready","title":"C"}` {
		t.Fatalf("merged message = %+v change %s", merged, merged.Change)
	}
	c.expectQuiet(t, 400*time.Millisecond)
}

func TestEventStreamResumeReplaysExactlyTheMissedEvents(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 20 * time.Millisecond})
	f.write(t, write.EntityTicket, 10, map[string]any{"n": 1})
	f.write(t, write.EntityTicket, 11, map[string]any{"n": 2})
	f.write(t, write.EntityEpic, 99, map[string]any{"n": 3})
	f.write(t, write.EntityBoard, 1, map[string]any{"n": 4})
	c := f.stream(t, "/api/v1/boards/GJ/events", map[string]string{HeaderLastEventID: "2"})
	waitSubscribed(t, c)
	first, second := c.nextEvent(t), c.nextEvent(t)
	if first.id != "" || second.id != "4" {
		t.Fatalf("replay ids = %q, %q; want only the batch's last message to carry id 4", first.id, second.id)
	}
	if m := decodeChange(t, first); m.Seq != 3 || m.Entity != "epic" {
		t.Fatalf("first replayed = %+v", m)
	}
	if m := decodeChange(t, second); m.Seq != 4 || m.Entity != "board" {
		t.Fatalf("second replayed = %+v", m)
	}
	f.write(t, write.EntityTicket, 10, map[string]any{"n": 5})
	live := c.nextEvent(t)
	if m := decodeChange(t, live); m.Seq != 5 || live.id != "5" {
		t.Fatalf("live after replay = %+v id %q", m, live.id)
	}
	c.expectQuiet(t, 100*time.Millisecond)
}

func TestEventStreamCutBatchIsResentWholeOnResume(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 20 * time.Millisecond})
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "A1", "stage": "ready"})
	f.write(t, write.EntityTicket, 11, map[string]any{"title": "B"})
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "A3"})
	c := f.stream(t, "/api/v1/boards/GJ/events", map[string]string{HeaderLastEventID: "0"})
	waitSubscribed(t, c)
	cut := c.nextEvent(t)
	if m := decodeChange(t, cut); m.EntityID != 11 || cut.id != "" {
		t.Fatalf("first message of the batch = %+v id %q; want ticket 11 without an id", m, cut.id)
	}
	c.cancel()
	again := f.stream(t, "/api/v1/boards/GJ/events", map[string]string{HeaderLastEventID: "0"})
	waitSubscribed(t, again)
	b, a := decodeChange(t, again.nextEvent(t)), again.nextEvent(t)
	m := decodeChange(t, a)
	if b.EntityID != 11 || m.EntityID != 10 || a.id != "3" || string(m.Change) != `{"stage":"ready","title":"A3"}` {
		t.Fatalf("resent batch = %+v then %+v id %q change %s", b, m, a.id, m.Change)
	}
}

func TestEventStreamKeepsLiveEventsPublishedOutOfSeqOrder(t *testing.T) {
	f := newHubEventsFixture(t, EventStreamOptions{CoalesceWindow: 10 * time.Millisecond}, events.HubOptions{ReorderHold: 20 * time.Millisecond})
	c := f.stream(t, "/api/v1/boards/GJ/events", nil)
	waitSubscribed(t, c)
	ev := func(seq, ticket int64) []events.Event {
		return []events.Event{{BoardID: 1, Seq: seq, Entity: write.EntityTicket, EntityID: ticket, Change: json.RawMessage(`{}`)}}
	}
	f.hub.Publish(ev(2, 11))
	if m := decodeChange(t, c.nextEvent(t)); m.Seq != 2 {
		t.Fatalf("first = %+v, want seq 2 released after the hold", m)
	}
	f.hub.Publish(ev(1, 10))
	if m := decodeChange(t, c.nextEvent(t)); m.Seq != 1 {
		t.Fatalf("late seq 1 was not delivered: %+v", m)
	}
	f.hub.Publish(ev(4, 11))
	f.hub.Publish(ev(3, 10))
	var seqs []int64
	for range 2 {
		seqs = append(seqs, decodeChange(t, c.nextEvent(t)).Seq)
	}
	if len(seqs) != 2 || seqs[0] != 3 || seqs[1] != 4 {
		t.Fatalf("seqs = %v, want 3 then 4", seqs)
	}
	c.expectQuiet(t, 50*time.Millisecond)
}

func TestEventStreamTooOldResumeGetsRefresh(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 20 * time.Millisecond})
	for i := range 4 {
		f.write(t, write.EntityTicket, 10, map[string]any{"n": i})
	}
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE seq <= 2`); err != nil {
		t.Fatal(err)
	}
	c := f.stream(t, "/api/v1/boards/GJ/events", map[string]string{HeaderLastEventID: "1"})
	waitSubscribed(t, c)
	fr := c.nextEvent(t)
	if fr.event != "refresh" || fr.id != "4" || fr.data != `{"seq":4}` {
		t.Fatalf("frame = %+v, want one refresh at 4", fr)
	}
	f.write(t, write.EntityTicket, 11, map[string]any{"n": 5})
	if m := decodeChange(t, c.nextEvent(t)); m.Seq != 5 || m.EntityID != 11 {
		t.Fatalf("live after refresh = %+v", m)
	}
}

func TestEventStreamTicketFilter(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{CoalesceWindow: 20 * time.Millisecond})
	c := f.stream(t, "/api/v1/boards/GJ/events?ticket=GJ-43", nil)
	waitSubscribed(t, c)
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "not shown"})
	f.write(t, write.EntityTicket, 11, map[string]any{"title": "shown"})
	if m := decodeChange(t, c.nextEvent(t)); m.Seq != 2 || m.EntityID != 11 {
		t.Fatalf("filtered message = %+v", m)
	}
	c.expectQuiet(t, 100*time.Millisecond)
}

func TestEventStreamKeepAlive(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{KeepAlive: 30 * time.Millisecond})
	c := f.stream(t, "/api/v1/boards/GJ/events", nil)
	waitSubscribed(t, c)
	if fr := c.next(t); fr.comment != "keep-alive" {
		t.Fatalf("frame = %+v, want a keep-alive comment", fr)
	}
}

func TestEventStreamOrigin(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{})
	own := "http://" + f.server.Listener.Addr().String()
	for _, origin := range []string{"http://evil.example", "null", "https://" + f.server.Listener.Addr().String()} {
		resp := f.get(t, "/api/v1/boards/GJ/events", map[string]string{testAccountHeader: "1", "Origin": origin})
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("origin %q: status = %d, want 403", origin, resp.StatusCode)
		}
		var e decodedError
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Error.Code != "forbidden" {
			t.Errorf("origin %q: body code %q err %v", origin, e.Error.Code, err)
		}
	}
	c := f.stream(t, "/api/v1/boards/GJ/events", map[string]string{"Origin": own})
	waitSubscribed(t, c)
}

func TestEventStreamAccess(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{})
	cases := []struct {
		name    string
		target  string
		account string
		status  int
		code    string
	}{
		{"no principal", "/api/v1/boards/GJ/events", "", http.StatusUnauthorized, "identity_not_resolved"},
		{"non-member", "/api/v1/boards/GJ/events", "2", http.StatusNotFound, "not_found"},
		{"unknown board", "/api/v1/boards/NOPE/events", "1", http.StatusNotFound, "not_found"},
		{"unknown ticket", "/api/v1/boards/GJ/events?ticket=GJ-7", "1", http.StatusNotFound, "not_found"},
		{"bad ticket ref", "/api/v1/boards/GJ/events?ticket=nope", "1", http.StatusBadRequest, "invalid_input"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			headers := map[string]string{}
			if tc.account != "" {
				headers[testAccountHeader] = tc.account
			}
			resp := f.get(t, tc.target, headers)
			if resp.StatusCode != tc.status {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			var e decodedError
			if err := json.NewDecoder(resp.Body).Decode(&e); err != nil || e.Error.Code != tc.code {
				t.Fatalf("code = %q (err %v), want %s", e.Error.Code, err, tc.code)
			}
		})
	}
}

func TestEventStreamWithoutFeedIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/boards/GJ/events", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
}

func TestEventStreamClosesWhenSubscriberIsDropped(t *testing.T) {
	f := newHubEventsFixture(t, EventStreamOptions{}, events.HubOptions{Buffer: 1})
	c := f.stream(t, "/api/v1/boards/GJ/events", nil)
	waitSubscribed(t, c)
	burst := make([]events.Event, 1000)
	for i := range burst {
		burst[i] = events.Event{BoardID: 1, Seq: int64(i + 1), Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{}`)}
	}
	f.hub.Publish(burst)
	deadline := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-c.frames:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("stream of a dropped subscriber did not end")
		}
	}
}

func TestEventStreamOptionDefaults(t *testing.T) {
	o := EventStreamOptions{}.withDefaults()
	if o.CoalesceWindow != 100*time.Millisecond || o.KeepAlive != 25*time.Second || o.RetryShortest != time.Second || o.RetryLongest != 5*time.Second {
		t.Fatalf("defaults = %+v", o)
	}
	if o.WriteTimeout <= o.KeepAlive {
		t.Fatalf("write timeout %v must exceed keep-alive %v", o.WriteTimeout, o.KeepAlive)
	}
	for range 200 {
		if r := o.retry(); r < time.Second || r > 5*time.Second {
			t.Fatalf("retry = %v", r)
		}
	}
}

func TestLoopbackOrigins(t *testing.T) {
	d := Deps{Origins: LoopbackOrigins(8080)}
	for _, ok := range []string{"http://127.0.0.1:8080", "http://[::1]:8080", "http://localhost:8080", "HTTP://LOCALHOST:8080/"} {
		if !d.sameOrigin(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{"", "null", "http://127.0.0.1:8081", "https://127.0.0.1:8080", "http://127.0.0.1.evil:8080"} {
		if d.sameOrigin(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestEventsPrunedWhileResumingGiveARefresh(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{})
	for i := range 8 {
		f.write(t, write.EntityTicket, 10, map[string]any{"n": i})
	}
	feed := events.NewFeed(f.store, f.hub)
	stream, err := feed.Open(context.Background(), 1, "GJ", events.Selector{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	resume, err := feed.Resume(context.Background(), stream, "2")
	if err != nil || !resume.Replay {
		t.Fatalf("Resume = %+v, %v; want a replay", resume, err)
	}
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_event WHERE seq <= 5`); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/boards/GJ/events", nil)
	sse := newSSEWriter(rec, time.Second)
	beat := newStreamBeat(time.Hour, sse, func() error { return nil })
	defer beat.stop()
	if err := sendBacklog(req, feed, stream, resume, beat, sse); err != nil {
		t.Fatalf("sendBacklog: %v", err)
	}
	if got, want := rec.Body.String(), "event: refresh\nid: 8\ndata: {\"seq\":8}\n\n"; got != want {
		t.Errorf("sent %q, want only %q", got, want)
	}
}

func (f *eventsFixture) exec(t *testing.T, query string) {
	t.Helper()
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (f *eventsFixture) signIn(t *testing.T) (session.Created, map[string]string) {
	t.Helper()
	created, err := f.sessions.Create(context.Background(), 1, session.Client{SourceIP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("sessions.Create: %v", err)
	}
	return created, map[string]string{"Cookie": session.CookieName + "=" + created.Value, testAccountHeader: ""}
}

func (f *eventsFixture) issueToken(t *testing.T) (token.Issued, map[string]string) {
	t.Helper()
	issued, err := f.tokens.Issue(context.Background(), 1, "cli", time.Time{}, 0)
	if err != nil {
		t.Fatalf("tokens.Issue: %v", err)
	}
	return issued, map[string]string{HeaderAuthorization: "Bearer " + issued.Token, testAccountHeader: ""}
}

func (c *sseClient) expectEndWithoutEvents(t *testing.T) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case fr, ok := <-c.frames:
			if !ok {
				return
			}
			if fr.event != "" {
				t.Fatalf("event %+v was sent after the access ended", fr)
			}
		case <-deadline:
			t.Fatal("the stream did not end")
		}
	}
}

func TestEventStreamEndsWhenAccessEnds(t *testing.T) {
	end := func(query string) func(*testing.T, *eventsFixture, int64) {
		return func(t *testing.T, f *eventsFixture, _ int64) { f.exec(t, query) }
	}
	cases := []struct {
		name  string
		token bool
		end   func(t *testing.T, f *eventsFixture, id int64)
	}{
		{"signed out", false, func(t *testing.T, f *eventsFixture, id int64) {
			if err := f.sessions.End(context.Background(), id); err != nil {
				t.Fatal(err)
			}
		}},
		{"session expired", false, end(`UPDATE web_session SET expires_at = created_at + 1`)},
		{"session idle", false, func(_ *testing.T, f *eventsFixture, _ int64) { f.ahead.Store(int64(session.IdleTimeout)) }},
		{"token revoked", true, func(t *testing.T, f *eventsFixture, id int64) {
			if err := f.tokens.Revoke(context.Background(), id, 1); err != nil {
				t.Fatal(err)
			}
		}},
		{"token expired", true, end(`UPDATE api_token SET expires_at = created_at + 1`)},
		{"account of a session disabled", false, end(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = 1`)},
		{"account of a token disabled", true, end(`UPDATE account SET state = 'disabled', disabled_at = 1 WHERE id = 1`)},
		{"membership removed", false, end(`DELETE FROM board_member WHERE account_id = 1`)},
		{"check fails", false, func(t *testing.T, f *eventsFixture, _ int64) {
			if err := f.store.Task.Reader.Close(); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newEventsFixture(t, EventStreamOptions{KeepAlive: 50 * time.Millisecond, CoalesceWindow: time.Second})
			var id int64
			var headers map[string]string
			if tc.token {
				var issued token.Issued
				issued, headers = f.issueToken(t)
				id = issued.ID
			} else {
				var created session.Created
				created, headers = f.signIn(t)
				id = created.ID
			}
			c := f.stream(t, "/api/v1/boards/GJ/events", headers)
			waitSubscribed(t, c)
			if fr := c.next(t); fr.comment != "keep-alive" {
				t.Fatalf("frame = %+v, want a keep-alive comment", fr)
			}
			tc.end(t, f, id)
			f.write(t, write.EntityTicket, 10, map[string]any{"title": "Secret"})
			c.expectEndWithoutEvents(t)
		})
	}
}

func TestBusyEventStreamEndsAfterSignOut(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{KeepAlive: 100 * time.Millisecond, CoalesceWindow: time.Millisecond})
	created, headers := f.signIn(t)
	c := f.stream(t, "/api/v1/boards/GJ/events", headers)
	waitSubscribed(t, c)
	if err := f.sessions.End(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
	every := time.NewTicker(5 * time.Millisecond)
	defer every.Stop()
	deadline := time.After(3 * time.Second)
	for seq := int64(1); ; {
		select {
		case <-every.C:
			f.hub.Publish([]events.Event{{BoardID: 1, Seq: seq, Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{}`)}})
			seq++
		case _, ok := <-c.frames:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("a stream with frequent events did not end after sign-out")
		}
	}
}

func TestEventStreamChecksAreNoActivity(t *testing.T) {
	for _, kind := range []string{"session", "token"} {
		t.Run(kind, func(t *testing.T) {
			f := newEventsFixture(t, EventStreamOptions{KeepAlive: 20 * time.Millisecond, CoalesceWindow: time.Millisecond})
			var headers map[string]string
			if kind == "session" {
				_, headers = f.signIn(t)
			} else {
				_, headers = f.issueToken(t)
			}
			c := f.stream(t, "/api/v1/boards/GJ/events", headers)
			waitSubscribed(t, c)
			seen := func() string {
				var got string
				err := f.store.Task.Reader.QueryRowContext(context.Background(), `SELECT
					ifnull((SELECT group_concat(ifnull(last_seen_at, '-')) FROM web_session), '') || ' ' ||
					(SELECT group_concat(ifnull(last_used_at, '-')) FROM api_token) || ' ' ||
					(SELECT group_concat(ifnull(last_active_at, '-')) FROM account)`).Scan(&got)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			before := seen()
			f.ahead.Store(int64(2 * session.TouchInterval))
			for range 5 {
				if fr := c.next(t); fr.comment != "keep-alive" {
					t.Fatalf("frame = %+v, want a keep-alive comment", fr)
				}
			}
			if after := seen(); after != before {
				t.Fatalf("last seen, used and active = %q, want them unchanged at %q", after, before)
			}
			f.write(t, write.EntityTicket, 10, map[string]any{"title": "New"})
			if m := decodeChange(t, c.nextEvent(t)); m.Seq != 1 {
				t.Fatalf("message = %+v", m)
			}
		})
	}
}

func TestReplayStopsWhenAccessEnds(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{})
	f.write(t, write.EntityTicket, 10, map[string]any{"title": "Secret"})
	feed := events.NewFeed(f.store, f.hub)
	stream, err := feed.Open(context.Background(), 1, "GJ", events.Selector{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	rec := httptest.NewRecorder()
	sse := newSSEWriter(rec, time.Second)
	ended := errors.New("ended")
	beat := newStreamBeat(time.Millisecond, sse, func() error { return ended })
	defer beat.stop()
	time.Sleep(50 * time.Millisecond)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/boards/GJ/events", nil)
	if err := sendBacklog(req, feed, stream, events.Resume{Head: 1, Replay: true}, beat, sse); !errors.Is(err, ended) {
		t.Fatalf("err = %v, want the failed check", err)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("sent %q after the access ended", rec.Body.String())
	}
}

func TestStreamCredentialThatCannotBeCheckedIsRefused(t *testing.T) {
	for _, p := range []auth.Principal{{AccountID: 1}, {AccountID: 1, SessionID: 1}, {AccountID: 1, TokenID: 1}} {
		if err := (Deps{}).checkCredential(context.Background(), p); !errors.Is(err, errStreamCredential) {
			t.Errorf("%+v: err = %v", p, err)
		}
	}
}

func TestEventStreamStaysOpenAfterTheBoardKeyChanges(t *testing.T) {
	f := newEventsFixture(t, EventStreamOptions{KeepAlive: 20 * time.Millisecond, CoalesceWindow: time.Millisecond})
	_, headers := f.signIn(t)
	c := f.stream(t, "/api/v1/boards/GJ/events", headers)
	waitSubscribed(t, c)
	f.exec(t, `DELETE FROM ticket WHERE board_id = 1`)
	f.exec(t, `UPDATE board SET key = 'NEW' WHERE id = 1`)
	for range 5 {
		if fr := c.next(t); fr.comment != "keep-alive" {
			t.Fatalf("frame = %+v, want a keep-alive comment", fr)
		}
	}
	f.write(t, write.EntityBoard, 1, map[string]any{"key": "NEW"})
	if m := decodeChange(t, c.nextEvent(t)); m.Seq != 1 || m.Entity != "board" {
		t.Fatalf("message = %+v", m)
	}
}

type slowRecorder struct {
	*httptest.ResponseRecorder
}

func (r slowRecorder) Write(p []byte) (int, error) {
	time.Sleep(50 * time.Millisecond)
	return r.ResponseRecorder.Write(p)
}

func TestBatchStopsBetweenMessagesWhenAccessEnds(t *testing.T) {
	rec := slowRecorder{httptest.NewRecorder()}
	sse := newSSEWriter(rec, time.Second)
	ended := errors.New("ended")
	beat := newStreamBeat(20*time.Millisecond, sse, func() error {
		if strings.Contains(rec.Body.String(), "event: change") {
			return ended
		}
		return nil
	})
	defer beat.stop()
	msgs := events.Coalesce([]events.Event{
		{BoardID: 1, Seq: 1, Entity: write.EntityTicket, EntityID: 10, Change: json.RawMessage(`{}`)},
		{BoardID: 1, Seq: 2, Entity: write.EntityTicket, EntityID: 11, Change: json.RawMessage(`{}`)},
	})
	if err := sse.messages(msgs, beat.sendIfDue); !errors.Is(err, ended) {
		t.Fatalf("err = %v, want the failed check", err)
	}
	if got := rec.Body.String(); strings.Count(got, "event: change") != 1 || strings.Contains(got, "id: ") {
		t.Fatalf("sent %q, want only the first message, without an id", got)
	}
}
