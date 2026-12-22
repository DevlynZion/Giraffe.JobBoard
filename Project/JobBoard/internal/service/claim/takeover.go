package claim

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	ActionTakeover = "claim.takeover"
	EventTakeover  = "takeover"
)

const FieldConfirm = "confirm"

type handoff struct {
	accountID int64
	name      string
	claimedAt time.Time
	inactive  time.Duration
}

type takeoverDetails struct {
	Ticket          string `json:"ticket"`
	From            string `json:"from"`
	FromAccountID   int64  `json:"from_account_id"`
	InactiveMinutes int64  `json:"inactive_minutes"`
}

func (h handoff) minutes() int64 {
	return max(0, int64(h.inactive/time.Minute))
}

func (h handoff) message() string {
	return fmt.Sprintf("Taken over from %s, inactive %d min", h.name, h.minutes())
}

func (h handoff) warning() string {
	return fmt.Sprintf("%s is actively working on this, last heartbeat %d min ago. Take over anyway?", h.name, h.minutes())
}

func (s *Service) Takeover(ctx context.Context, a ticket.Actor, id string, confirm bool) (ticket.Ticket, error) {
	return change(ctx, s, a, id, func(w *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (ticket.Ticket, error) {
		if err := o.Can(authz.TakeOverLiveClaim); err != nil {
			return ticket.Ticket{}, err
		}
		from, err := liveHolder(w, t)
		if err != nil {
			return ticket.Ticket{}, err
		}
		if !confirm {
			return ticket.Ticket{}, errs.With(errs.ErrConflict, errs.Details{Field: FieldConfirm, Holder: from.name, Since: from.claimedAt, Warning: from.warning()})
		}
		if err := o.StartWork(""); err != nil {
			return ticket.Ticket{}, err
		}
		if _, err := insertClaim(w, a.Principal, t, Options{}, itime, from); err != nil {
			return ticket.Ticket{}, err
		}
		if err := recordTakeover(w, a.Principal, t, from); err != nil {
			return ticket.Ticket{}, err
		}
		out, err := o.Load()
		if err != nil {
			return ticket.Ticket{}, err
		}
		return out, s.recordSecurity(w, a.Principal, t, from)
	})
}

func liveHolder(w *write.W, t ticket.Ticket) (*handoff, error) {
	refuse := func(reason string) error {
		return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: reason})
	}
	row, err := w.Queries().GetLiveClaim(w.Context(), t.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refuse(t.Ref + " has no claim to take over; claim it instead")
	}
	if err != nil {
		return nil, fmt.Errorf("claim: read the claim of %s: %w", t.Ref, err)
	}
	if t.Column != ticket.InProgress {
		return nil, refuse(fmt.Sprintf("%s is in %s; only a ticket in in_progress can be taken over", t.Ref, t.Column))
	}
	if row.AccountKind == string(auth.KindHuman) {
		return nil, refuse(fmt.Sprintf("%s is held by %s, and only an agent's claim can be taken over; release the claim first", t.Ref, row.Name))
	}
	seen := row.ClaimedAt
	if row.LastSeenAt.Valid {
		seen = row.LastSeenAt.Int64
	}
	return &handoff{
		accountID: row.AccountID,
		name:      row.Name,
		claimedAt: time.UnixMilli(row.ClaimedAt).UTC(),
		inactive:  w.Now().Sub(time.UnixMilli(seen)),
	}, nil
}

func staleHolder(w *write.W, t ticket.Ticket) (*handoff, error) {
	if !t.Attention {
		return nil, nil
	}
	row, err := w.Queries().GetStaleHolder(w.Context(), sql.NullInt64{Int64: t.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim: read the stale claim of %s: %w", t.Ref, err)
	}
	timeout, err := setting[int64](w, t.BoardID, settings.StaleTimeout)
	if err != nil {
		return nil, err
	}
	inactive := w.Now().Sub(time.UnixMilli(row.StaleAt)) + time.Duration(timeout)*time.Millisecond
	return &handoff{accountID: row.AccountID, name: row.Name, inactive: inactive}, nil
}

func recordTakeover(w *write.W, p auth.Principal, t ticket.Ticket, from *handoff) error {
	err := w.Activity(write.ActivityEntry{
		BoardID:  t.BoardID,
		TicketID: t.ID,
		Action:   ActionTakeover,
		OldValue: holder{Kind: KindClaim, Holder: from.name},
		NewValue: holder{Kind: KindClaim, Holder: p.Name},
		Message:  fmt.Sprintf("%s claimed %s. %s", p.Name, t.Ref, from.message()),
	})
	if err != nil {
		return err
	}
	return claimEvent(w, p, t, w.Now())
}

func (s *Service) recordSecurity(w *write.W, p auth.Principal, t ticket.Ticket, from *handoff) error {
	details, err := json.Marshal(takeoverDetails{Ticket: t.Ref, From: from.name, FromAccountID: from.accountID, InactiveMinutes: from.minutes()})
	if err != nil {
		return fmt.Errorf("claim: takeover event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventTakeover,
			AccountID:   p.AccountID,
			AccountName: p.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			BoardKey:    t.BoardKey,
			Details:     details,
		})
	})
}
