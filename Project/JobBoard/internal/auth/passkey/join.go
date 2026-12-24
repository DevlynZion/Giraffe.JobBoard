package passkey

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func (s *Service) BeginJoin(ctx context.Context, code, name, displayName string, c Client) (Ceremony, error) {
	if s.Pipeline == nil {
		return Ceremony{}, errNoJoiningWriter
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	now := s.Now()
	j := joining{
		name:        strings.TrimSpace(name),
		displayName: strings.TrimSpace(displayName),
		codeHash:    invite.Hash(strings.TrimSpace(code)),
	}
	var nextID int64
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		pending, err := invite.Open(ctx, q, j.codeHash, now)
		if err != nil {
			return err
		}
		if j.name == "" {
			j.name = pending.SuggestedName
		}
		if j.displayName == "" {
			j.displayName = j.name
		}
		if err := account.CheckHuman(ctx, q, j.name, j.displayName); err != nil {
			return err
		}
		nextID, err = q.NextAccountID(ctx)
		if err != nil {
			return fmt.Errorf("passkey: next account id: %w", err)
		}
		return nil
	})
	if invite.Refused(err) {
		return Ceremony{}, s.codeRefused(ctx, now, c, invite.EventFail, "", err)
	}
	if err != nil {
		return Ceremony{}, err
	}
	return s.beginJoining(wa, kindJoin, nextID, j, c)
}

func (s *Service) FinishJoin(ctx context.Context, ceremonyID, label string, credential []byte, c Client) (SignIn, error) {
	if s.Pipeline == nil {
		return SignIn{}, errNoJoiningWriter
	}
	name, err := passkeyName(label)
	if err != nil {
		return SignIn{}, err
	}
	now := s.Now()
	cer, cred, err := s.finishJoining(now, ceremonyID, kindJoin, credential)
	if err != nil {
		return SignIn{}, err
	}
	var in SignIn
	_, err = s.Pipeline.Do(ctx, write.Meta{Interface: write.InterfaceWeb}, func(w *write.W) (write.Result, error) {
		pending, err := invite.Open(w.Context(), w.Queries(), cer.join.codeHash, now)
		if err != nil {
			return write.Result{}, err
		}
		in, err = s.createJoined(w, now, cer, cred, name, pending.ID, c)
		if err != nil {
			return write.Result{}, err
		}
		if err := invite.Use(w, pending.ID, in.Session.AccountID, now); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, s.recordJoin(w.Context(), now, cer.join, in, pending.ID, name, c)
	})
	if invite.Refused(err) {
		return SignIn{}, s.codeRefused(ctx, now, c, invite.EventFail, cer.join.name, err)
	}
	if err != nil {
		return SignIn{}, err
	}
	return in, nil
}

func (s *Service) recordJoin(ctx context.Context, now time.Time, j *joining, in SignIn, invitationID int64, label string, c Client) error {
	details, err := json.Marshal(struct {
		InvitationID int64  `json:"invitation_id"`
		Passkey      string `json:"passkey"`
		DisplayName  string `json:"display_name"`
	}{InvitationID: invitationID, Passkey: label, DisplayName: j.displayName})
	if err != nil {
		return fmt.Errorf("passkey: event details: %w", err)
	}
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		if err := sec.RecordRevoked(ctx, store.CredentialInvitation, j.codeHash, now); err != nil {
			return err
		}
		for _, event := range []string{invite.EventUse, EventAdd} {
			err := sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       event,
				AccountID:   in.Session.AccountID,
				AccountName: in.AccountName,
				SessionID:   in.Session.ID,
				Interface:   interfaceWeb,
				SourceIP:    c.SourceIP,
				Details:     details,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}
