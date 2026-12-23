package claim

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionAcquire = "claim.acquire"
	ActionRelease = "claim.release"
)

const WarningBranchMismatch = "branch_mismatch"

const (
	KindClaim      = "claim"
	KindReviewHold = "review_hold"
	KindReview     = "review"
)

const (
	EndReleased  = "released"
	EndDone      = "done"
	EndApproved  = "approved"
	EndTakenOver = "taken_over"
	EndReview    = "review"
	EndChanges   = "changes_requested"
)

const (
	FieldProcessID        = "process_id"
	FieldProcessStartedAt = "process_started_at"
)

type Options struct {
	Branch           string
	ProcessID        int64
	ProcessStartedAt time.Time
}

type Claimed struct {
	Ticket            ticket.Ticket
	SessionID         string
	HeartbeatInterval time.Duration
	Note              string
	Warnings          []string
}

type Service struct {
	Metrics *metrics.Registry

	store    *store.Store
	pipeline *write.Pipeline
	tickets  *ticket.Service
	itime    func() int64
	waiters  *events.Waiters
}

type holder struct {
	Kind   string `json:"kind"`
	Holder string `json:"holder"`
}

func New(st *store.Store, p *write.Pipeline, tickets *ticket.Service, itime func() int64) *Service {
	s := &Service{store: st, pipeline: p, tickets: tickets, itime: itime}
	tickets.OnLeave(s.endHolds)
	tickets.TouchClaims(s)
	return s
}

func (s *Service) Claim(ctx context.Context, a ticket.Actor, id string, opts Options) (Claimed, error) {
	opts, err := opts.Clean()
	if err != nil {
		return Claimed{}, err
	}
	c, err := change(ctx, s, a, id, func(w *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (Claimed, error) {
		if err := checkClaim(w, a.Principal, o, t); err != nil {
			return Claimed{}, err
		}
		return take(w, o, a.Principal, t, opts, itime)
	})
	if errors.Is(err, errs.ErrAlreadyClaimed) {
		s.Metrics.LostClaimRace()
	}
	return c, err
}

func (s *Service) Release(ctx context.Context, a ticket.Actor, id, to string) (ticket.Ticket, error) {
	column := ticket.Column(strings.ToLower(strings.TrimSpace(to)))
	if column == "" {
		column = ticket.Ready
	}
	switch column {
	case ticket.Ready, ticket.Backlog, ticket.Done:
	default:
		return ticket.Ticket{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldTo, Reason: "must be ready, backlog or done"})
	}
	return change(ctx, s, a, id, func(_ *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (ticket.Ticket, error) {
		if t.Claim == nil || t.Claim.Kind != KindClaim {
			return ticket.Ticket{}, errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: t.Ref + " has no claim to release"})
		}
		if err := o.Can(authz.Release); err != nil {
			return ticket.Ticket{}, err
		}
		if err := o.StopWork(column, itime); err != nil {
			return ticket.Ticket{}, err
		}
		return o.Load()
	})
}

func (s *Service) Touch(w *write.W, ticketID, accountID, itime int64) error {
	at := sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true}
	err := w.Queries().TouchClaim(w.Context(), db.TouchClaimParams{Itime: itime, SeenAt: at, TicketID: ticketID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("claim: touch the claim: %w", err)
	}
	err = w.Queries().TouchReviewClaim(w.Context(), db.TouchReviewClaimParams{Itime: itime, SeenAt: at, TicketID: ticketID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("claim: touch the review claim: %w", err)
	}
	return nil
}

func (o Options) Clean() (Options, error) {
	o.Branch = strings.TrimSpace(o.Branch)
	return o, o.check()
}

func (o Options) check() error {
	if o.Branch != "" {
		if err := validate.BranchName(ticket.FieldBranch, o.Branch); err != nil {
			return err
		}
	}
	if o.ProcessID < 0 {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldProcessID, Reason: "must be a positive number"})
	}
	if (o.ProcessID == 0) != o.ProcessStartedAt.IsZero() {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldProcessStartedAt, Reason: "process_id and process_started_at identify the process together; give both or neither"})
	}
	return nil
}

func change[T any](ctx context.Context, s *Service, a ticket.Actor, id string, fn func(w *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (T, error)) (T, error) {
	return commit(ctx, s, a, func(w *write.W, itime int64) (T, error) {
		o, t, err := s.open(w, a.Principal, id)
		if err != nil {
			var none T
			return none, err
		}
		return fn(w, o, t, itime)
	})
}

func (s *Service) open(w *write.W, p auth.Principal, id string) (*ticket.Opened, ticket.Ticket, error) {
	o, err := s.tickets.Open(w, p, id)
	if err != nil {
		return nil, ticket.Ticket{}, err
	}
	t, err := o.Load()
	return o, t, err
}

func commit[T any](ctx context.Context, s *Service, a ticket.Actor, fn func(w *write.W, itime int64) (T, error)) (T, error) {
	var out T
	if a.Principal.AccountID == 0 {
		return out, errs.ErrIdentityNotResolved
	}
	itime := s.itime()
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		changed, err := fn(w, itime)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(changed)
		if err != nil {
			return write.Result{}, fmt.Errorf("claim: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(result.Response, &out); err != nil {
		return out, fmt.Errorf("claim: decode result: %w", err)
	}
	return out, nil
}

func checkClaim(w *write.W, p auth.Principal, o *ticket.Opened, t ticket.Ticket) error {
	if err := o.Can(authz.Claim); err != nil {
		return err
	}
	if t.Claim != nil && t.Claim.Kind == KindClaim {
		return errs.With(errs.ErrAlreadyClaimed, errs.Details{Holder: t.Claim.Holder, Since: t.Claim.ClaimedAt})
	}
	if err := checkColumn(p, t); err != nil {
		return err
	}
	if t.Blocked() {
		return blocked(t)
	}
	if p.Kind == auth.KindHuman {
		return nil
	}
	if err := checkAttention(w, t); err != nil {
		return err
	}
	return CheckLimit(w, p, ticket.BoardRef{ID: t.BoardID, Key: t.BoardKey})
}

func checkColumn(p auth.Principal, t ticket.Ticket) error {
	if t.Closed {
		return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: t.Ref + " is closed; reopen it before claiming it"})
	}
	if t.Column == ticket.Ready {
		return nil
	}
	if p.Kind != auth.KindHuman {
		return errs.With(errs.ErrConflict, errs.Details{Field: ticket.FieldColumn, Reason: fmt.Sprintf("%s is in %s; agents may claim only tickets in ready", t.Ref, t.Column)})
	}
	if t.Column == ticket.Backlog || t.Column == ticket.Review {
		return nil
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: ticket.FieldColumn, Reason: fmt.Sprintf("%s is in %s; only tickets in backlog, ready or review can be claimed", t.Ref, t.Column)})
}

func blocked(t ticket.Ticket) error {
	d := errs.Details{}
	var refs []string
	for _, b := range t.BlockedBy {
		if !b.Finished {
			d.Blockers = append(d.Blockers, b.Number)
			refs = append(refs, b.Ref)
		}
	}
	d.Reason = fmt.Sprintf("%s waits for %s", t.Ref, strings.Join(refs, ", "))
	return errs.With(errs.ErrBlocked, d)
}

func checkAttention(w *write.W, t ticket.Ticket) error {
	if !t.Attention {
		return nil
	}
	allowed, err := setting[bool](w, t.BoardID, settings.AllowAgentStaleTakeover)
	if err != nil {
		return err
	}
	if !allowed {
		return errs.With(errs.ErrForbidden, errs.Details{Reason: fmt.Sprintf("%s has the attention flag, and on this board only a human may claim it (%s is off)", t.Ref, settings.AllowAgentStaleTakeover)})
	}
	return nil
}

func CheckLimit(w *write.W, p auth.Principal, b ticket.BoardRef) error {
	limit, err := setting[int64](w, b.ID, settings.MaxActiveClaimsPerAgent)
	if err != nil {
		return err
	}
	active, err := w.Queries().CountActiveClaims(w.Context(), db.CountActiveClaimsParams{AccountID: p.AccountID, BoardID: b.ID})
	if err != nil {
		return fmt.Errorf("claim: count the active claims of %s: %w", p.Name, err)
	}
	if active >= limit {
		return errs.With(errs.ErrClaimLimit, errs.Details{Reason: fmt.Sprintf("%s holds %d active claims on board %s, and the limit is %d; finish or release one first", p.Name, active, b.Key, limit)})
	}
	return nil
}

func setting[T any](w *write.W, boardID int64, key string) (T, error) {
	return resolve[T](w.Context(), w.Queries(), boardID, key)
}

func resolve[T any](ctx context.Context, q *store.Queries, boardID int64, key string) (T, error) {
	var zero T
	v, err := settings.Resolve(ctx, q, boardID, key)
	if err != nil {
		return zero, err
	}
	value, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("claim: setting %s holds %T, not %T", key, v, zero)
	}
	return value, nil
}

func take(w *write.W, o *ticket.Opened, p auth.Principal, t ticket.Ticket, opts Options, itime int64) (Claimed, error) {
	if err := o.StartWork(opts.Branch); err != nil {
		return Claimed{}, err
	}
	out, err := acquire(w, p, t, opts, itime)
	if err != nil {
		return Claimed{}, err
	}
	return finish(o, t, opts, out)
}

func finish(o *ticket.Opened, t ticket.Ticket, opts Options, out Claimed) (Claimed, error) {
	if opts.Branch != "" && t.Branch != "" && opts.Branch != t.Branch {
		out.Warnings = append(out.Warnings, WarningBranchMismatch)
	}
	var err error
	out.Ticket, err = o.Load()
	return out, err
}

func acquire(w *write.W, p auth.Principal, t ticket.Ticket, opts Options, itime int64) (Claimed, error) {
	from, err := staleHolder(w, t)
	if err != nil {
		return Claimed{}, err
	}
	out, err := insertClaim(w, p, t, opts, itime, from)
	if err != nil {
		return Claimed{}, err
	}
	out.Note = claimNote(t, from)
	return out, recordAcquire(w, p, t, from)
}

func insertClaim(w *write.W, p auth.Principal, t ticket.Ticket, opts Options, itime int64, from *handoff) (Claimed, error) {
	ctx, q := w.Context(), w.Queries()
	inst, err := q.GetInstance(ctx)
	if err != nil {
		return Claimed{}, fmt.Errorf("claim: read the instance: %w", err)
	}
	now := w.Now().UnixMilli()
	out := Claimed{Warnings: []string{}}
	row := db.InsertClaimParams{TicketID: t.ID, BoardID: t.BoardID, AccountID: p.AccountID, Epoch: inst.Epoch, ClaimedAt: now}
	if from != nil {
		row.TakenOverFrom = sql.NullInt64{Int64: from.accountID, Valid: true}
	}
	if p.Kind != auth.KindHuman {
		if out, row.AgentSessionID, err = startSession(w, p, t, KindClaim, opts); err != nil {
			return Claimed{}, err
		}
		row.LastSeenItime = sql.NullInt64{Int64: itime, Valid: true}
		row.LastSeenAt = sql.NullInt64{Int64: now, Valid: true}
	}
	if err := q.InsertClaim(ctx, row); err != nil {
		return Claimed{}, fmt.Errorf("claim: claim %s: %w", t.Ref, err)
	}
	return out, nil
}

func startSession(w *write.W, p auth.Principal, t ticket.Ticket, kind string, opts Options) (Claimed, sql.NullInt64, error) {
	interval, err := setting[int64](w, 0, settings.HeartbeatInterval)
	if err != nil {
		return Claimed{}, sql.NullInt64{}, err
	}
	out := Claimed{SessionID: rand.Text(), HeartbeatInterval: time.Duration(interval) * time.Millisecond, Warnings: []string{}}
	session := db.InsertAgentSessionParams{PublicID: out.SessionID, AccountID: p.AccountID, TicketID: t.ID, Kind: kind, StartedAt: w.Now().UnixMilli()}
	if opts.ProcessID != 0 {
		session.ProcessID = sql.NullInt64{Int64: opts.ProcessID, Valid: true}
		session.ProcessStartedAt = sql.NullInt64{Int64: opts.ProcessStartedAt.UnixMilli(), Valid: true}
	}
	id, err := w.Queries().InsertAgentSession(w.Context(), session)
	if err != nil {
		return Claimed{}, sql.NullInt64{}, fmt.Errorf("claim: start the agent session on %s: %w", t.Ref, err)
	}
	return out, sql.NullInt64{Int64: id, Valid: true}, nil
}

func claimNote(t ticket.Ticket, from *handoff) string {
	var parts []string
	if t.Attention {
		parts = append(parts, strings.TrimSuffix("Needed attention: "+strings.TrimRight(t.AttentionReason, ". "), ": "))
	}
	if from != nil {
		parts = append(parts, from.message())
	}
	return strings.Join(parts, ". ")
}

func recordAcquire(w *write.W, p auth.Principal, t ticket.Ticket, from *handoff) error {
	message := fmt.Sprintf("%s claimed %s", p.Name, t.Ref)
	if t.Attention {
		message += "; cleared the attention flag"
		if t.AttentionReason != "" {
			message += ": " + t.AttentionReason
		}
	}
	if from != nil {
		message += ". " + from.message()
	}
	err := w.Activity(write.ActivityEntry{
		BoardID:  t.BoardID,
		TicketID: t.ID,
		Action:   ActionAcquire,
		Field:    ticket.FieldColumn,
		OldValue: t.Column,
		NewValue: ticket.InProgress,
		Message:  message,
	})
	if err != nil {
		return err
	}
	return claimEvent(w, p, t, w.Now())
}

func claimEvent(w *write.W, p auth.Principal, t ticket.Ticket, claimedAt time.Time) error {
	event := map[string]any{
		"id":        t.Ref,
		"ticket_id": t.ID,
		"claim": map[string]any{
			"kind":       KindClaim,
			"holder":     p.Name,
			"claimed_at": claimedAt.UTC().Format(time.RFC3339Nano),
		},
	}
	if t.Epic != nil {
		event["epic_id"] = t.Epic.ID
	}
	return w.Event(t.BoardID, write.EntityClaim, t.ID, event)
}

func (s *Service) endHolds(w *write.W, l ticket.Leave) error {
	switch {
	case l.AgentApproved:
		return endApprovedReview(w, l)
	case l.To == ticket.Review && !l.Closed:
		return holdForReview(w, l)
	case l.SentBack && l.To == ticket.InProgress:
		return returnToAuthor(w, l)
	}
	event := map[string]any{"id": l.Ref, "ticket_id": l.TicketID}
	c, err := w.Queries().DeleteClaim(w.Context(), l.TicketID)
	switch {
	case err == nil:
		event["claim"] = nil
		if err := endHold(w, l, c.Kind, c.AccountID, c.AgentSessionID); err != nil {
			return err
		}
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("claim: end the claim of %s: %w", l.Ref, err)
	}
	if err := endReviewClaim(w, l, event); err != nil {
		return err
	}
	if len(event) == 2 {
		return nil
	}
	if l.EpicID != 0 {
		event["epic_id"] = l.EpicID
	}
	return w.Event(l.BoardID, write.EntityClaim, l.TicketID, event)
}

func endHold(w *write.W, l ticket.Leave, kind string, accountID int64, session sql.NullInt64) error {
	if err := endSession(w, l, session, endReason(l, kind)); err != nil {
		return err
	}
	name, err := w.Queries().GetTicketAccountName(w.Context(), accountID)
	if err != nil {
		return fmt.Errorf("claim: read account %d: %w", accountID, err)
	}
	return w.Activity(write.ActivityEntry{
		BoardID:  l.BoardID,
		TicketID: l.TicketID,
		Action:   ActionRelease,
		OldValue: holder{Kind: kind, Holder: name},
		Message:  fmt.Sprintf("Ended the %s of %s on %s", kindName(kind), name, l.Ref),
	})
}

func endReason(l ticket.Leave, kind string) string {
	switch {
	case l.Closed:
		return EndReleased
	case l.SentBack:
		return EndChanges
	case l.To == ticket.InProgress:
		return EndTakenOver
	case l.AgentApproved, l.To == ticket.Done && kind == KindReview:
		return EndApproved
	case l.To == ticket.Done:
		return EndDone
	}
	return EndReleased
}

func kindName(kind string) string {
	switch kind {
	case KindReviewHold:
		return "review hold"
	case KindReview:
		return "review claim"
	}
	return kind
}
