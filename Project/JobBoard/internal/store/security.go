package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const HighWaterBlock = 100

type CredentialKind string

const (
	CredentialToken      CredentialKind = "token"
	CredentialPasskey    CredentialKind = "passkey"
	CredentialEnrollment CredentialKind = "enrollment"
	CredentialInvitation CredentialKind = "invitation"
)

type AccountStatus string

const (
	AccountActive   AccountStatus = "active"
	AccountDisabled AccountStatus = "disabled"
)

type CounterKind string

const (
	CounterTicket CounterKind = "ticket"
	CounterEpic   CounterKind = "epic"
)

var ErrMissingTime = errors.New("store: security record needs a time")

type SecurityEvent struct {
	ID          int64
	At          time.Time
	Event       string
	AccountID   int64
	AccountName string
	TokenID     int64
	SessionID   int64
	Interface   string
	SourceIP    string
	BoardKey    string
	Details     json.RawMessage
}

type SecurityEventKey struct {
	At int64
	ID int64
}

type SecurityEventQuery struct {
	Event       string
	AccountName string
	BoardKey    string
	Since       int64
	Before      SecurityEventKey
	MaxRows     int
}

type RevokedCredential struct {
	Kind      CredentialKind
	Ref       []byte
	RevokedAt time.Time
}

type AccountState struct {
	AccountName string
	State       AccountStatus
	Reason      string
	ChangedAt   time.Time
}

type CounterHighWater struct {
	BoardKey  string
	Kind      CounterKind
	HighWater int64
}

type Security struct {
	q *Queries
}

func (s *Store) SecurityWrite(ctx context.Context, fn func(sec *Security) error) error {
	return s.SecurityWriteTx(ctx, func(q *Queries) error { return fn(&Security{q: q}) })
}

func (s *Store) SecurityRead(ctx context.Context, fn func(sec *Security) error) error {
	return s.SecurityReadTx(ctx, func(q *Queries) error { return fn(&Security{q: q}) })
}

func (s *Store) WriteSecurityThenTask(ctx context.Context, security func(sec *Security) error, task func(q *Queries) error) error {
	if err := s.SecurityWrite(ctx, security); err != nil {
		return err
	}
	return s.WriteTx(ctx, task)
}

func (sec *Security) AppendEvent(ctx context.Context, ev SecurityEvent) error {
	if ev.At.IsZero() {
		return ErrMissingTime
	}
	err := sec.q.InsertSecurityEvent(ctx, db.InsertSecurityEventParams{
		At:          ev.At.UnixMilli(),
		Event:       ev.Event,
		AccountID:   nullInt(ev.AccountID),
		AccountName: nullString(ev.AccountName),
		TokenID:     nullInt(ev.TokenID),
		SessionID:   nullInt(ev.SessionID),
		Interface:   nullString(ev.Interface),
		SourceIp:    nullString(ev.SourceIP),
		BoardKey:    nullString(ev.BoardKey),
		Details:     nullString(string(ev.Details)),
	})
	if err != nil {
		return fmt.Errorf("store: append security event %q: %w", ev.Event, err)
	}
	return nil
}

func (sec *Security) Events(ctx context.Context) ([]SecurityEvent, error) {
	rows, err := sec.q.ListSecurityEvents(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list security events: %w", err)
	}
	return securityEvents(rows), nil
}

func (sec *Security) EventPage(ctx context.Context, query SecurityEventQuery) ([]SecurityEvent, error) {
	rows, err := sec.q.ListSecurityEventPage(ctx, db.ListSecurityEventPageParams{
		BeforeAt:    query.Before.At,
		BeforeID:    query.Before.ID,
		Since:       query.Since,
		Event:       query.Event,
		AccountName: query.AccountName,
		BoardKey:    query.BoardKey,
		MaxRows:     int64(query.MaxRows),
	})
	if err != nil {
		return nil, fmt.Errorf("store: list a page of security events: %w", err)
	}
	return securityEvents(rows), nil
}

func securityEvents(rows []db.SecurityEvent) []SecurityEvent {
	events := make([]SecurityEvent, 0, len(rows))
	for _, row := range rows {
		ev := SecurityEvent{
			ID:          row.ID,
			At:          fromMillis(row.At),
			Event:       row.Event,
			AccountID:   row.AccountID.Int64,
			AccountName: row.AccountName.String,
			TokenID:     row.TokenID.Int64,
			SessionID:   row.SessionID.Int64,
			Interface:   row.Interface.String,
			SourceIP:    row.SourceIp.String,
			BoardKey:    row.BoardKey.String,
		}
		if row.Details.Valid {
			ev.Details = json.RawMessage(row.Details.String)
		}
		events = append(events, ev)
	}
	return events
}

func (sec *Security) PruneEvents(ctx context.Context, before time.Time, maxRows int) (int64, error) {
	deleted, err := sec.q.PruneSecurityEvents(ctx, db.PruneSecurityEventsParams{BeforeAt: before.UnixMilli(), MaxRows: int64(maxRows)})
	if err != nil {
		return 0, fmt.Errorf("store: prune security events: %w", err)
	}
	return deleted, nil
}

func (sec *Security) RecordRevoked(ctx context.Context, kind CredentialKind, ref []byte, at time.Time) error {
	if at.IsZero() {
		return ErrMissingTime
	}
	err := sec.q.InsertRevokedCredential(ctx, db.InsertRevokedCredentialParams{
		Kind:      string(kind),
		Ref:       ref,
		RevokedAt: at.UnixMilli(),
	})
	if err != nil {
		return fmt.Errorf("store: record revoked %s: %w", kind, err)
	}
	return nil
}

func (sec *Security) RevokedCredentials(ctx context.Context) ([]RevokedCredential, error) {
	rows, err := sec.q.ListRevokedCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list revoked credentials: %w", err)
	}
	revoked := make([]RevokedCredential, 0, len(rows))
	for _, row := range rows {
		revoked = append(revoked, RevokedCredential{Kind: CredentialKind(row.Kind), Ref: row.Ref, RevokedAt: fromMillis(row.RevokedAt)})
	}
	return revoked, nil
}

func (sec *Security) RecordAccountState(ctx context.Context, name string, state AccountStatus, reason string, at time.Time) error {
	if at.IsZero() {
		return ErrMissingTime
	}
	err := sec.q.UpsertAccountState(ctx, db.UpsertAccountStateParams{
		AccountName: name,
		State:       string(state),
		ChangedAt:   at.UnixMilli(),
		Reason:      reason,
	})
	if err != nil {
		return fmt.Errorf("store: record account state of %q: %w", name, err)
	}
	return nil
}

func (sec *Security) AccountState(ctx context.Context, name string) (AccountState, bool, error) {
	row, err := sec.q.GetAccountState(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountState{}, false, nil
	}
	if err != nil {
		return AccountState{}, false, fmt.Errorf("store: read account state of %q: %w", name, err)
	}
	return AccountState{
		AccountName: row.AccountName,
		State:       AccountStatus(row.State),
		Reason:      row.Reason,
		ChangedAt:   fromMillis(row.ChangedAt),
	}, true, nil
}

func (sec *Security) AccountStates(ctx context.Context) ([]AccountState, error) {
	rows, err := sec.q.ListAccountStates(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list account states: %w", err)
	}
	states := make([]AccountState, 0, len(rows))
	for _, row := range rows {
		states = append(states, AccountState{
			AccountName: row.AccountName,
			State:       AccountStatus(row.State),
			Reason:      row.Reason,
			ChangedAt:   fromMillis(row.ChangedAt),
		})
	}
	return states, nil
}

func (sec *Security) HighWater(ctx context.Context, boardKey string, kind CounterKind) (int64, error) {
	mark, err := sec.q.GetCounterHighWater(ctx, db.GetCounterHighWaterParams{BoardKey: boardKey, Kind: string(kind)})
	if err != nil {
		return 0, fmt.Errorf("store: read %s high-water mark of %q: %w", kind, boardKey, err)
	}
	return mark, nil
}

func (sec *Security) EnsureHighWater(ctx context.Context, boardKey string, kind CounterKind, number int64) (int64, error) {
	mark, err := sec.HighWater(ctx, boardKey, kind)
	if err != nil {
		return 0, err
	}
	if number <= mark {
		return mark, nil
	}
	next := nextHighWater(number)
	err = sec.q.UpsertCounterHighWater(ctx, db.UpsertCounterHighWaterParams{BoardKey: boardKey, Kind: string(kind), HighWater: next})
	if err != nil {
		return 0, fmt.Errorf("store: raise %s high-water mark of %q: %w", kind, boardKey, err)
	}
	return next, nil
}

func (s *Store) ReserveNumber(ctx context.Context, boardKey string, kind CounterKind, number int64) (int64, error) {
	var mark int64
	err := s.SecurityRead(ctx, func(sec *Security) error {
		var err error
		mark, err = sec.HighWater(ctx, boardKey, kind)
		return err
	})
	if err != nil {
		return 0, err
	}
	if number <= mark {
		return mark, nil
	}
	err = s.SecurityWrite(ctx, func(sec *Security) error {
		var err error
		mark, err = sec.EnsureHighWater(ctx, boardKey, kind, number)
		return err
	})
	if err != nil {
		return 0, err
	}
	return mark, nil
}

func (sec *Security) HighWaters(ctx context.Context) ([]CounterHighWater, error) {
	rows, err := sec.q.ListCounterHighWaters(ctx)
	if err != nil {
		return nil, fmt.Errorf("store: list high-water marks: %w", err)
	}
	marks := make([]CounterHighWater, 0, len(rows))
	for _, row := range rows {
		marks = append(marks, CounterHighWater{BoardKey: row.BoardKey, Kind: CounterKind(row.Kind), HighWater: row.HighWater})
	}
	return marks, nil
}

func nextHighWater(number int64) int64 {
	return (number + HighWaterBlock - 1) / HighWaterBlock * HighWaterBlock
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}

func nullString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

func fromMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}
