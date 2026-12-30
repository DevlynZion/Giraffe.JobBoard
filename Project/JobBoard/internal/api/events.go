package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	HeaderLastEventID = "Last-Event-ID"

	DefaultEventKeepAlive     = 25 * time.Second
	DefaultEventWriteTimeout  = 30 * time.Second
	DefaultEventRetryShortest = time.Second
	DefaultEventRetryLongest  = 5 * time.Second
)

var (
	errEventsNotConfigured = errors.New("api: live updates are not configured")
	errStreamCredential    = errors.New("api: the credential of the event stream cannot be checked again")
)

func init() {
	Register(func(r *Router) {
		r.EventStream(APIPrefix+"/boards/{key}/events", eventsHandler(r.Deps()))
	})
}

type eventMessage struct {
	Seq      int64           `json:"seq"`
	At       string          `json:"at"`
	Entity   string          `json:"entity"`
	EntityID int64           `json:"entity_id"`
	Change   json.RawMessage `json:"change"`
}

type refreshMessage struct {
	Seq int64 `json:"seq"`
}

func (o EventStreamOptions) withDefaults() EventStreamOptions {
	if o.CoalesceWindow <= 0 {
		o.CoalesceWindow = events.DefaultCoalesceWindow
	}
	if o.KeepAlive <= 0 {
		o.KeepAlive = DefaultEventKeepAlive
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = DefaultEventWriteTimeout
	}
	if o.WriteTimeout <= o.KeepAlive {
		o.WriteTimeout = o.KeepAlive + DefaultEventWriteTimeout
	}
	if o.RetryShortest <= 0 {
		o.RetryShortest = DefaultEventRetryShortest
	}
	if o.RetryLongest < o.RetryShortest {
		o.RetryLongest = max(DefaultEventRetryLongest, o.RetryShortest)
	}
	return o
}

func (o EventStreamOptions) retry() time.Duration {
	span := o.RetryLongest - o.RetryShortest
	if span <= 0 {
		return o.RetryShortest
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(span)+1))
	if err != nil {
		return o.RetryShortest
	}
	return o.RetryShortest + time.Duration(n.Int64())
}

func eventsHandler(deps Deps) http.HandlerFunc {
	opts := deps.EventStreams.withDefaults()
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" && !deps.sameOrigin(origin) {
			WriteError(w, r, errs.With(errs.ErrForbidden, errs.Details{Field: "Origin", Reason: "event streams are accepted only from this instance's own origin"}))
			return
		}
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Events == nil {
			WriteError(w, r, errEventsNotConfigured)
			return
		}
		ctx := r.Context()
		query := r.URL.Query()
		stream, err := deps.Events.Open(ctx, principal.AccountID, r.PathValue("key"), events.Selector{Ticket: query.Get("ticket"), Epic: query.Get("epic")})
		if err != nil {
			WriteError(w, r, err)
			return
		}
		defer stream.Close()
		resume, err := deps.Events.Resume(ctx, stream, r.Header.Get(HeaderLastEventID))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		sse := newSSEWriter(w, opts.WriteTimeout)
		if err := sse.start(opts.retry()); err != nil {
			return
		}
		beat := newStreamBeat(opts.KeepAlive, sse, func() error {
			if err := deps.checkCredential(ctx, principal); err != nil {
				return err
			}
			return deps.Events.CheckMember(ctx, principal.AccountID, stream)
		})
		defer beat.stop()
		if err := sendBacklog(r, deps.Events, stream, resume, beat, sse); err != nil {
			logStreamEnd(r, err)
			return
		}
		logStreamEnd(r, streamLive(r, stream, resume.Head, opts, beat, sse))
	}
}

func (d Deps) checkCredential(ctx context.Context, p auth.Principal) error {
	switch {
	case p.SessionID != 0 && d.WebSessions != nil:
		return d.WebSessions.Check(ctx, p.SessionID, p.AccountID)
	case p.TokenID != 0 && d.Tokens != nil:
		return d.Tokens.Check(ctx, p.TokenID, p.AccountID)
	}
	return errStreamCredential
}

type streamBeat struct {
	ticker      *time.Ticker
	sse         *sseWriter
	checkAccess func() error
}

func newStreamBeat(interval time.Duration, sse *sseWriter, checkAccess func() error) *streamBeat {
	return &streamBeat{ticker: time.NewTicker(interval), sse: sse, checkAccess: checkAccess}
}

func (b *streamBeat) stop() {
	b.ticker.Stop()
}

func (b *streamBeat) send() error {
	if err := b.checkAccess(); err != nil {
		return fmt.Errorf("access check: %w", err)
	}
	if err := b.sse.comment("keep-alive"); err != nil {
		return err
	}
	return b.sse.flush()
}

func (b *streamBeat) sendIfDue() error {
	select {
	case <-b.ticker.C:
		return b.send()
	default:
		return nil
	}
}

func sendBacklog(r *http.Request, feed *events.Feed, stream *events.Stream, resume events.Resume, beat *streamBeat, sse *sseWriter) error {
	switch {
	case resume.Refresh:
		if err := sse.refresh(resume.Head); err != nil {
			return err
		}
	case resume.Replay:
		err := feed.Replay(r.Context(), stream, resume.After, resume.Head, func(batch []events.Event) error {
			return sse.messages(events.Coalesce(batch), beat.sendIfDue)
		})
		if errors.Is(err, events.ErrPruned) {
			err = sse.refresh(resume.Head)
		}
		if err != nil {
			return err
		}
	}
	return sse.flush()
}

func streamLive(r *http.Request, stream *events.Stream, replayedUpTo int64, opts EventStreamOptions, beat *streamBeat, sse *sseWriter) error {
	window := time.NewTimer(opts.CoalesceWindow)
	window.Stop()
	defer window.Stop()
	var pending []events.Event
	var windowC <-chan time.Time
	for {
		select {
		case <-r.Context().Done():
			return nil
		case e, ok := <-stream.Live:
			if !ok {
				return errStreamDropped
			}
			if e.Seq <= replayedUpTo {
				continue
			}
			pending = append(pending, e)
			if windowC == nil {
				window.Reset(opts.CoalesceWindow)
				windowC = window.C
			}
		case <-windowC:
			windowC = nil
			batch := pending
			pending = nil
			if err := sse.messages(events.Coalesce(batch), beat.sendIfDue); err != nil {
				return err
			}
			if err := sse.flush(); err != nil {
				return err
			}
		case <-beat.ticker.C:
			if err := beat.send(); err != nil {
				return err
			}
		}
	}
}

var errStreamDropped = errors.New("subscriber too slow: dropped")

func logStreamEnd(r *http.Request, err error) {
	if err == nil || r.Context().Err() != nil {
		return
	}
	loggerFrom(r).InfoContext(r.Context(), "event stream ended", slog.String("path", r.URL.Path), slog.Any("reason", err))
}

type sseWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
}

func newSSEWriter(w http.ResponseWriter, timeout time.Duration) *sseWriter {
	return &sseWriter{w: w, rc: http.NewResponseController(w), timeout: timeout}
}

func (s *sseWriter) start(retry time.Duration) error {
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	s.w.WriteHeader(http.StatusOK)
	if err := s.write(fmt.Sprintf("retry: %d\n\n", retry.Milliseconds())); err != nil {
		return err
	}
	return s.flush()
}

func (s *sseWriter) messages(msgs []events.Message, beforeEach func() error) error {
	for i, m := range msgs {
		if err := beforeEach(); err != nil {
			return err
		}
		data, err := json.Marshal(eventMessage{
			Seq:      m.Seq,
			At:       m.At.UTC().Format(time.RFC3339Nano),
			Entity:   string(m.Entity),
			EntityID: m.EntityID,
			Change:   m.Change,
		})
		if err != nil {
			return err
		}
		id := ""
		if i == len(msgs)-1 {
			id = strconv.FormatInt(maxSeq(msgs), 10)
		}
		if err := s.event("change", id, data); err != nil {
			return err
		}
	}
	return nil
}

func maxSeq(msgs []events.Message) int64 {
	var top int64
	for _, m := range msgs {
		top = max(top, m.Seq)
	}
	return top
}

func (s *sseWriter) refresh(head int64) error {
	data, err := json.Marshal(refreshMessage{Seq: head})
	if err != nil {
		return err
	}
	return s.event("refresh", strconv.FormatInt(head, 10), data)
}

func (s *sseWriter) event(name, id string, data []byte) error {
	frame := "event: " + name + "\n"
	if id != "" {
		frame += "id: " + id + "\n"
	}
	return s.write(frame + "data: " + string(data) + "\n\n")
}

func (s *sseWriter) comment(text string) error {
	return s.write(": " + text + "\n\n")
}

func (s *sseWriter) write(chunk string) error {
	_ = s.rc.SetWriteDeadline(time.Now().Add(s.timeout))
	_, err := s.w.Write([]byte(chunk))
	return err
}

func (s *sseWriter) flush() error {
	err := s.rc.Flush()
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}
