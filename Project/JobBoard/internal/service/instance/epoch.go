package instance

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionRestore = "instance.restore"
	EventRestore  = "restore"
	fieldEpoch    = "epoch"
)

var errNoHumanLeft = errs.With(errs.ErrConflict, errs.Details{Reason: "every human account that is active in this backup was disabled later, and a restore keeps that, so nobody could sign in; restore a newer backup"})

type Epochs struct {
	store     *store.Store
	pipeline  *write.Pipeline
	endClaims func(w *write.W, epoch int64) error
}

type Epoch struct {
	Number     int64
	RestoredAt time.Time
}

type Reapplied struct {
	Credentials int64
	Accounts    int64
}

type restoreDetails struct {
	Backup string `json:"backup"`
	Epoch  int64  `json:"epoch"`
}

type securityFacts struct {
	revoked  []store.RevokedCredential
	accounts []store.AccountState
	marks    []store.CounterHighWater
}

func NewEpochs(st *store.Store, p *write.Pipeline, endClaims func(w *write.W, epoch int64) error) *Epochs {
	return &Epochs{store: st, pipeline: p, endClaims: endClaims}
}

func (e *Epochs) Start(ctx context.Context, backup string) (Epoch, error) {
	facts, err := e.facts(ctx)
	if err != nil {
		return Epoch{}, err
	}
	var out Epoch
	_, err = e.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceCLI}, func(w *write.W) (write.Result, error) {
		row, err := instanceRow(w.Context(), w.Queries())
		if err != nil {
			return write.Result{}, err
		}
		at := w.Now().UnixMilli()
		epoch, err := w.Queries().StartInstanceEpoch(w.Context(), sql.NullInt64{Int64: at, Valid: true})
		if err != nil {
			return write.Result{}, fmt.Errorf("instance: start the epoch: %w", err)
		}
		if err := e.endClaims(w, epoch); err != nil {
			return write.Result{}, err
		}
		if err := reapplyKeepingAHuman(w, facts); err != nil {
			return write.Result{}, err
		}
		if err := raiseCounters(w, facts.marks); err != nil {
			return write.Result{}, err
		}
		err = w.Activity(write.ActivityEntry{Action: ActionRestore, Field: fieldEpoch, OldValue: row.Epoch, NewValue: epoch, Message: "Restored the instance from the backup " + backup})
		if err != nil {
			return write.Result{}, err
		}
		out = Epoch{Number: epoch, RestoredAt: time.UnixMilli(at).UTC()}
		return write.Result{}, e.record(w, restoreDetails{Backup: backup, Epoch: epoch})
	})
	if err != nil {
		return Epoch{}, err
	}
	return out, nil
}

func (e *Epochs) Reapply(ctx context.Context) (Reapplied, error) {
	facts, err := e.facts(ctx)
	if err != nil {
		return Reapplied{}, err
	}
	var out Reapplied
	_, err = e.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		var err error
		out, err = reapply(w, facts)
		return write.Result{}, err
	})
	if err != nil {
		return Reapplied{}, err
	}
	return out, nil
}

func (e *Epochs) facts(ctx context.Context) (securityFacts, error) {
	var out securityFacts
	err := e.store.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		if out.revoked, err = sec.RevokedCredentials(ctx); err != nil {
			return err
		}
		if out.accounts, err = sec.AccountStates(ctx); err != nil {
			return err
		}
		out.marks, err = sec.HighWaters(ctx)
		return err
	})
	return out, err
}

func (e *Epochs) record(w *write.W, details restoreDetails) error {
	body, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("instance: restore event details: %w", err)
	}
	ctx := w.Context()
	return e.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{At: w.Now(), Event: EventRestore, Interface: string(w.Meta().Interface), Details: body})
	})
}

func reapplyKeepingAHuman(w *write.W, facts securityFacts) error {
	before, err := w.Queries().CountActiveHumans(w.Context())
	if err != nil {
		return fmt.Errorf("instance: count active humans: %w", err)
	}
	if _, err := reapply(w, facts); err != nil {
		return err
	}
	after, err := w.Queries().CountActiveHumans(w.Context())
	if err != nil {
		return fmt.Errorf("instance: count active humans: %w", err)
	}
	if before > 0 && after == 0 {
		return errNoHumanLeft
	}
	return nil
}

func reapply(w *write.W, facts securityFacts) (Reapplied, error) {
	var out Reapplied
	for _, r := range facts.revoked {
		changed, err := revoke(w, r)
		if err != nil {
			return Reapplied{}, fmt.Errorf("instance: revoke a %s again: %w", r.Kind, err)
		}
		out.Credentials += changed
	}
	for _, fact := range facts.accounts {
		changed, err := account.Reapply(w, fact)
		if err != nil {
			return Reapplied{}, err
		}
		if changed {
			out.Accounts++
		}
	}
	return out, nil
}

func revoke(w *write.W, r store.RevokedCredential) (int64, error) {
	ctx, q := w.Context(), w.Queries()
	at := sql.NullInt64{Int64: r.RevokedAt.UnixMilli(), Valid: true}
	switch r.Kind {
	case store.CredentialToken:
		return q.ReapplyTokenRevocation(ctx, db.ReapplyTokenRevocationParams{RevokedAt: at, TokenHash: r.Ref})
	case store.CredentialPasskey:
		return q.ReapplyPasskeyRevocation(ctx, db.ReapplyPasskeyRevocationParams{RevokedAt: at, CredentialID: r.Ref})
	case store.CredentialEnrollment:
		return q.ReapplyEnrollmentRevocation(ctx, db.ReapplyEnrollmentRevocationParams{RevokedAt: at, SecretHash: r.Ref})
	case store.CredentialInvitation:
		return q.ReapplyInvitationRevocation(ctx, db.ReapplyInvitationRevocationParams{RevokedAt: at, CodeHash: r.Ref})
	}
	return 0, fmt.Errorf("unknown kind of credential %q", r.Kind)
}

func raiseCounters(w *write.W, marks []store.CounterHighWater) error {
	ctx, q := w.Context(), w.Queries()
	for _, m := range marks {
		var err error
		if m.Kind == store.CounterEpic {
			err = q.RaiseNextEpicNumber(ctx, db.RaiseNextEpicNumberParams{HighWater: m.HighWater, Key: m.BoardKey})
		} else {
			err = q.RaiseNextTicketNumber(ctx, db.RaiseNextTicketNumberParams{HighWater: m.HighWater, Key: m.BoardKey})
		}
		if err != nil {
			return fmt.Errorf("instance: move the %s counter of %s: %w", m.Kind, m.BoardKey, err)
		}
	}
	return nil
}
