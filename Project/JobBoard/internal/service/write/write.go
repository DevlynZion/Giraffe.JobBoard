package write

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const MaxTextBytes = 65536

type Interface string

const (
	InterfaceCLI    Interface = "cli"
	InterfaceTUI    Interface = "tui"
	InterfaceWeb    Interface = "web"
	InterfaceAPI    Interface = "api"
	InterfaceHelper Interface = "helper"
	InterfaceSystem Interface = "system"
)

type Entity string

const (
	EntityTicket      Entity = "ticket"
	EntityEpic        Entity = "epic"
	EntityBoard       Entity = "board"
	EntityComment     Entity = "comment"
	EntityClaim       Entity = "claim"
	EntityPullRequest Entity = "pull_request"
)

type Meta struct {
	ActorID     int64
	Interface   Interface
	TokenID     int64
	SessionID   int64
	RequestKey  string
	RequestHash []byte
}

type Result struct {
	Status   int
	Response json.RawMessage
}

type ActivityEntry struct {
	BoardID  int64
	TicketID int64
	EpicID   int64
	Action   string
	Field    string
	OldValue any
	NewValue any
	Message  string
}

type BlobRef struct {
	Blob string `json:"blob"`
}

type Event struct {
	BoardID  int64
	Seq      int64
	At       time.Time
	Entity   Entity
	EntityID int64
	Change   json.RawMessage
}

type Listener func(events []Event)

type Pipeline struct {
	store     *store.Store
	now       func() time.Time
	mu        sync.RWMutex
	listeners []Listener
}

type W struct {
	ctx    context.Context
	q      *store.Queries
	meta   Meta
	at     time.Time
	events []Event
}

var (
	ErrRequestKeyReused     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "request_key", Reason: "request key reused"})
	ErrRequestKeyNeedsActor = errs.With(errs.ErrInvalidInput, errs.Details{Field: "request_key", Reason: "request key needs an account"})
	ErrRequestHashInvalid   = errs.With(errs.ErrInvalidInput, errs.Details{Field: "request_hash", Reason: "request key needs a SHA-256 request hash"})
)

func New(s *store.Store, now func() time.Time) *Pipeline {
	if now == nil {
		now = time.Now
	}
	return &Pipeline{store: s, now: now}
}

func RequestHash(method, path string, body []byte) []byte {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(body)
	return h.Sum(nil)
}

func TextHash(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

func Blob(hash []byte) BlobRef {
	return BlobRef{Blob: hex.EncodeToString(hash)}
}

func (p *Pipeline) AfterCommit(l Listener) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listeners = append(p.listeners, l)
}

func (p *Pipeline) Do(ctx context.Context, meta Meta, fn func(w *W) (Result, error)) (Result, error) {
	if meta.RequestKey != "" && meta.ActorID == 0 {
		return Result{}, ErrRequestKeyNeedsActor
	}
	if meta.RequestKey != "" && len(meta.RequestHash) != sha256.Size {
		return Result{}, ErrRequestHashInvalid
	}
	if meta.Interface == "" {
		meta.Interface = InterfaceSystem
	}
	var result Result
	var events []Event
	err := p.store.WriteTx(ctx, func(q *store.Queries) error {
		w := &W{ctx: ctx, q: q, meta: meta, at: p.now()}
		stored, found, err := w.storedResult()
		if err != nil || found {
			result = stored
			return err
		}
		result, err = fn(w)
		if err != nil {
			return err
		}
		if err := w.storeResult(result); err != nil {
			return err
		}
		events = w.events
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	p.publish(events)
	return result, nil
}

func (p *Pipeline) publish(events []Event) {
	if len(events) == 0 {
		return
	}
	p.mu.RLock()
	listeners := append([]Listener(nil), p.listeners...)
	p.mu.RUnlock()
	for _, l := range listeners {
		notify(l, events)
	}
}

func notify(l Listener, events []Event) {
	defer func() { _ = recover() }()
	l(append([]Event(nil), events...))
}

func (w *W) storedResult() (Result, bool, error) {
	if w.meta.RequestKey == "" {
		return Result{}, false, nil
	}
	row, err := w.q.GetIdempotencyKey(w.ctx, db.GetIdempotencyKeyParams{AccountID: w.meta.ActorID, RequestKey: w.meta.RequestKey})
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, fmt.Errorf("write: read request key: %w", err)
	}
	if !bytes.Equal(row.RequestHash, w.meta.RequestHash) {
		return Result{}, false, ErrRequestKeyReused
	}
	return Result{Status: int(row.Status), Response: storedResponse(row.Response)}, true, nil
}

func (w *W) storeResult(result Result) error {
	if w.meta.RequestKey == "" {
		return nil
	}
	err := w.q.InsertIdempotencyKey(w.ctx, db.InsertIdempotencyKeyParams{
		AccountID:   w.meta.ActorID,
		RequestKey:  w.meta.RequestKey,
		RequestHash: w.meta.RequestHash,
		Status:      int64(result.Status),
		Response:    responseText(result.Response),
		CreatedAt:   w.at.UnixMilli(),
	})
	if err != nil {
		return fmt.Errorf("write: store request key result: %w", err)
	}
	return nil
}

func (w *W) Context() context.Context {
	return w.ctx
}

func (w *W) Queries() *store.Queries {
	return w.q
}

func (w *W) Meta() Meta {
	return w.meta
}

func (w *W) Now() time.Time {
	return w.at
}

func (w *W) Activity(entry ActivityEntry) error {
	oldValue, err := jsonValue(entry.OldValue)
	if err != nil {
		return fmt.Errorf("write: activity %q old value: %w", entry.Action, err)
	}
	newValue, err := jsonValue(entry.NewValue)
	if err != nil {
		return fmt.Errorf("write: activity %q new value: %w", entry.Action, err)
	}
	err = w.q.InsertActivity(w.ctx, db.InsertActivityParams{
		BoardID:   nullInt(entry.BoardID),
		TicketID:  nullInt(entry.TicketID),
		EpicID:    nullInt(entry.EpicID),
		At:        w.at.UnixMilli(),
		ActorID:   nullInt(w.meta.ActorID),
		Interface: string(w.meta.Interface),
		TokenID:   nullInt(w.meta.TokenID),
		SessionID: nullInt(w.meta.SessionID),
		Action:    entry.Action,
		Field:     nullString(entry.Field),
		OldValue:  oldValue,
		NewValue:  newValue,
		Message:   nullString(entry.Message),
	})
	if err != nil {
		return fmt.Errorf("write: append activity %q: %w", entry.Action, err)
	}
	return nil
}

func (w *W) PutText(s string) ([]byte, error) {
	if len(s) > MaxTextBytes {
		return nil, errs.With(errs.ErrTooLarge, errs.Details{Reason: fmt.Sprintf("text is %d bytes, limit %d", len(s), MaxTextBytes)})
	}
	hash := TextHash(s)
	err := w.q.InsertTextBlob(w.ctx, db.InsertTextBlobParams{Hash: hash, Content: s, CreatedAt: w.at.UnixMilli()})
	if err != nil {
		return nil, fmt.Errorf("write: store text: %w", err)
	}
	return hash, nil
}

func (w *W) Event(boardID int64, entity Entity, entityID int64, changedFields any) error {
	change, err := json.Marshal(changedFields)
	if err != nil {
		return fmt.Errorf("write: %s event change: %w", entity, err)
	}
	seq, err := w.q.NextBoardEventSeq(w.ctx, boardID)
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrNotFound, errs.Details{Reason: fmt.Sprintf("board %d", boardID)})
	}
	if err != nil {
		return fmt.Errorf("write: next event sequence of board %d: %w", boardID, err)
	}
	err = w.q.InsertBoardEvent(w.ctx, db.InsertBoardEventParams{
		BoardID:  boardID,
		Seq:      seq,
		At:       w.at.UnixMilli(),
		Entity:   string(entity),
		EntityID: entityID,
		Change:   string(change),
	})
	if err != nil {
		return fmt.Errorf("write: append %s event to board %d: %w", entity, boardID, err)
	}
	w.events = append(w.events, Event{BoardID: boardID, Seq: seq, At: w.at, Entity: entity, EntityID: entityID, Change: change})
	return nil
}

func (w *W) BumpRevision(ticketID int64) (int64, error) {
	revision, err := w.q.BumpTicketRevision(w.ctx, ticketID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errs.With(errs.ErrNotFound, errs.Details{Reason: fmt.Sprintf("ticket %d", ticketID)})
	}
	if err != nil {
		return 0, fmt.Errorf("write: bump revision of ticket %d: %w", ticketID, err)
	}
	return revision, nil
}

func jsonValue(v any) (sql.NullString, error) {
	if v == nil {
		return sql.NullString{}, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return sql.NullString{}, err
	}
	return sql.NullString{String: string(data), Valid: true}, nil
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}

func nullString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

func responseText(response json.RawMessage) string {
	if len(response) == 0 {
		return "null"
	}
	return string(response)
}

func storedResponse(text string) json.RawMessage {
	if text == "null" {
		return nil
	}
	return json.RawMessage(text)
}
