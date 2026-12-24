package passkey

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type revokedPasskey struct {
	id           int64
	name         string
	credentialID []byte
}

func (s *Service) BeginRecovery(ctx context.Context, code string, revokeOld bool, c Client) (Ceremony, error) {
	if s.Pipeline == nil {
		return Ceremony{}, errNoJoiningWriter
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	now := s.Now()
	codeHash := recovery.Hash(strings.TrimSpace(code))
	var pending recovery.Pending
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		pending, err = recovery.Open(ctx, q, codeHash, now)
		return err
	})
	if recovery.Refused(err) {
		return Ceremony{}, s.codeRefused(ctx, now, c, recovery.EventFail, "", err)
	}
	if err != nil {
		return Ceremony{}, err
	}
	u, err := s.loadUser(ctx, pending.AccountID)
	if err != nil {
		return Ceremony{}, err
	}
	options := []webauthn.RegistrationOption{webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired)}
	if !revokeOld {
		options = append(options, webauthn.WithExclusions(u.descriptors()))
	}
	creation, data, err := wa.BeginRegistration(u, options...)
	if err != nil {
		return Ceremony{}, fmt.Errorf("passkey: begin recovery: %w", err)
	}
	return s.begin(ceremony{
		kind:      kindRecovery,
		source:    c.SourceIP,
		accountID: u.id,
		data:      *data,
		join:      &joining{name: u.name, displayName: u.displayName, codeHash: codeHash, revokeOld: revokeOld},
	}, creation)
}

func (s *Service) FinishRecovery(ctx context.Context, ceremonyID, label string, credential []byte, c Client) (SignIn, error) {
	if s.Pipeline == nil {
		return SignIn{}, errNoJoiningWriter
	}
	name, err := passkeyName(label)
	if err != nil {
		return SignIn{}, err
	}
	now := s.Now()
	cer, cred, err := s.finishJoining(now, ceremonyID, kindRecovery, credential)
	if err != nil {
		return SignIn{}, err
	}
	var in SignIn
	_, err = s.Pipeline.Do(ctx, write.Meta{ActorID: cer.accountID, Interface: write.InterfaceWeb}, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		pending, err := recovery.Open(ctx, q, cer.join.codeHash, now)
		if err != nil {
			return write.Result{}, err
		}
		if err := recovery.Use(w, pending.ID, now); err != nil {
			return write.Result{}, err
		}
		var revoked []revokedPasskey
		if cer.join.revokeOld {
			if revoked, err = revokeAll(ctx, q, cer.accountID, now); err != nil {
				return write.Result{}, err
			}
		}
		in, err = s.addPasskeyAndSignIn(ctx, q, now, cer.accountID, cer.join.name, cred, name, c)
		if err != nil {
			return write.Result{}, err
		}
		err = w.Activity(write.ActivityEntry{Action: recovery.EventUse, Message: fmt.Sprintf("Recovered the account with a one-time code; %d old passkeys revoked", len(revoked))})
		if err != nil {
			return write.Result{}, err
		}
		return write.Result{}, s.recordRecovery(ctx, now, cer, in, pending.ID, name, revoked, c)
	})
	if recovery.Refused(err) {
		return SignIn{}, s.codeRefused(ctx, now, c, recovery.EventFail, cer.join.name, err)
	}
	if err != nil {
		return SignIn{}, err
	}
	return in, nil
}

func revokeAll(ctx context.Context, q *store.Queries, accountID int64, now time.Time) ([]revokedPasskey, error) {
	rows, err := q.ListAccountPasskeys(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("passkey: list old passkeys: %w", err)
	}
	var revoked []revokedPasskey
	for _, row := range rows {
		if row.RevokedAt.Valid {
			continue
		}
		_, err := q.RevokePasskey(ctx, db.RevokePasskeyParams{
			RevokedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
			RevokedBy: sql.NullInt64{Int64: accountID, Valid: true},
			ID:        row.ID,
		})
		if err != nil {
			return nil, fmt.Errorf("passkey: revoke old passkey: %w", err)
		}
		revoked = append(revoked, revokedPasskey{id: row.ID, name: row.Name, credentialID: row.CredentialID})
	}
	return revoked, nil
}

func (s *Service) recordRecovery(ctx context.Context, now time.Time, cer ceremony, in SignIn, recoveryID int64, label string, revoked []revokedPasskey, c Client) error {
	used, err := json.Marshal(struct {
		RecoveryID      int64  `json:"recovery_id"`
		Passkey         string `json:"passkey"`
		RevokedPasskeys int    `json:"revoked_passkeys"`
	}{RecoveryID: recoveryID, Passkey: label, RevokedPasskeys: len(revoked)})
	if err != nil {
		return fmt.Errorf("passkey: event details: %w", err)
	}
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		appendEvent := func(event string, details json.RawMessage) error {
			return sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       event,
				AccountID:   cer.accountID,
				AccountName: in.AccountName,
				SessionID:   in.Session.ID,
				Interface:   interfaceWeb,
				SourceIP:    c.SourceIP,
				Details:     details,
			})
		}
		if err := sec.RecordRevoked(ctx, store.CredentialInvitation, cer.join.codeHash, now); err != nil {
			return err
		}
		if err := appendEvent(recovery.EventUse, used); err != nil {
			return err
		}
		for _, old := range revoked {
			if err := sec.RecordRevoked(ctx, store.CredentialPasskey, old.credentialID, now); err != nil {
				return err
			}
			details, err := json.Marshal(struct {
				PasskeyID int64  `json:"passkey_id"`
				Name      string `json:"name"`
				RevokedBy int64  `json:"revoked_by"`
			}{PasskeyID: old.id, Name: old.name, RevokedBy: cer.accountID})
			if err != nil {
				return fmt.Errorf("passkey: event details: %w", err)
			}
			if err := appendEvent(EventRevoke, details); err != nil {
				return err
			}
		}
		return appendEvent(EventAdd, used)
	})
}
