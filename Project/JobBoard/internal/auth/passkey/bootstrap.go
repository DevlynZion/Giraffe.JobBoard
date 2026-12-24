package passkey

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	EventBootstrapUse  = "bootstrap.use"
	EventBootstrapFail = "bootstrap.fail"
	MaxBootstrapCode   = 256
)

var (
	errBootstrapUsed   = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the bootstrap code has already been used"})
	errBootstrapWrong  = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the bootstrap code is not valid"})
	errJoiningRace     = errs.With(errs.ErrConflict, errs.Details{Reason: "another account was created while the passkey was registered; start again"})
	errNoJoiningWriter = errors.New("passkey: joining has no write pipeline")
)

type joining struct {
	name        string
	displayName string
	codeHash    []byte
	revokeOld   bool
}

func (s *Service) BeginBootstrap(ctx context.Context, code, name, displayName string, c Client) (Ceremony, error) {
	if s.Pipeline == nil {
		return Ceremony{}, errNoJoiningWriter
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	now := s.Now()
	code = strings.TrimSpace(code)
	name = strings.TrimSpace(name)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = name
	}
	hash := sha256.Sum256([]byte(code))
	var nextID int64
	var codeErr error
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		row, err := q.GetBootstrapCode(ctx)
		if err != nil {
			return fmt.Errorf("passkey: read bootstrap code: %w", err)
		}
		codeErr = checkBootstrapCode(row, code, hash[:])
		if codeErr != nil {
			return nil
		}
		if err := account.CheckHuman(ctx, q, name, displayName); err != nil {
			return err
		}
		nextID, err = q.NextAccountID(ctx)
		if err != nil {
			return fmt.Errorf("passkey: next account id: %w", err)
		}
		return nil
	})
	if err != nil {
		return Ceremony{}, err
	}
	if codeErr != nil {
		return Ceremony{}, s.codeRefused(ctx, now, c, EventBootstrapFail, "", codeErr)
	}
	return s.beginJoining(wa, kindBootstrap, nextID, joining{name: name, displayName: displayName, codeHash: hash[:]}, c)
}

func (s *Service) beginJoining(wa *webauthn.WebAuthn, kind ceremonyKind, nextID int64, j joining, c Client) (Ceremony, error) {
	u := &user{id: nextID, name: j.name, displayName: j.displayName}
	creation, data, err := wa.BeginRegistration(u, webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired))
	if err != nil {
		return Ceremony{}, fmt.Errorf("passkey: begin joining registration: %w", err)
	}
	return s.begin(ceremony{kind: kind, source: c.SourceIP, accountID: nextID, data: *data, join: &j}, creation)
}

func checkBootstrapCode(row db.GetBootstrapCodeRow, code string, hash []byte) error {
	if len(row.BootstrapCodeHash) == 0 {
		return errBootstrapUsed
	}
	if code == "" || len(code) > MaxBootstrapCode || subtle.ConstantTimeCompare(row.BootstrapCodeHash, hash) != 1 {
		return errBootstrapWrong
	}
	return nil
}

func (s *Service) FinishBootstrap(ctx context.Context, ceremonyID, label string, credential []byte, c Client) (SignIn, error) {
	if s.Pipeline == nil {
		return SignIn{}, errNoJoiningWriter
	}
	name, err := passkeyName(label)
	if err != nil {
		return SignIn{}, err
	}
	now := s.Now()
	cer, cred, err := s.finishJoining(now, ceremonyID, kindBootstrap, credential)
	if err != nil {
		return SignIn{}, err
	}
	details, err := json.Marshal(struct {
		Passkey     string `json:"passkey"`
		DisplayName string `json:"display_name"`
	}{Passkey: name, DisplayName: cer.join.displayName})
	if err != nil {
		return SignIn{}, fmt.Errorf("passkey: event details: %w", err)
	}
	err = s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		for _, event := range []string{EventBootstrapUse, EventAdd} {
			err := sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       event,
				AccountID:   cer.accountID,
				AccountName: cer.join.name,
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
	if err != nil {
		return SignIn{}, err
	}
	in, err := s.useBootstrapCode(ctx, now, cer, cred, name, c)
	if err != nil {
		if errors.Is(err, errBootstrapUsed) {
			return SignIn{}, s.codeRefused(ctx, now, c, EventBootstrapFail, cer.join.name, err)
		}
		s.codeEvent(ctx, now, c, EventBootstrapFail, cer.join.name, "not completed: "+string(contract.CodeOf(err)))
		return SignIn{}, err
	}
	if s.BootstrapUsed != nil {
		s.BootstrapUsed()
	}
	return in, nil
}

func (s *Service) finishJoining(now time.Time, ceremonyID string, kind ceremonyKind, credential []byte) (ceremony, *webauthn.Credential, error) {
	cer, ok := s.ceremonies.take(now, ceremonyID, kind)
	if !ok || cer.join == nil {
		return ceremony{}, nil, errNoCeremony
	}
	wa, err := s.relyingParty()
	if err != nil {
		return ceremony{}, nil, err
	}
	parsed, err := parseCreation(credential)
	if err != nil {
		return ceremony{}, nil, err
	}
	u := &user{id: cer.accountID, name: cer.join.name, displayName: cer.join.displayName}
	cred, err := wa.CreateCredential(u, cer.data, parsed)
	if err != nil {
		return ceremony{}, nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "the passkey could not be registered: " + protocolReason(err)})
	}
	return cer, cred, nil
}

func (s *Service) useBootstrapCode(ctx context.Context, now time.Time, cer ceremony, cred *webauthn.Credential, label string, c Client) (SignIn, error) {
	var in SignIn
	_, err := s.Pipeline.Do(ctx, write.Meta{Interface: write.InterfaceWeb}, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		used, err := q.UseBootstrapCode(ctx, db.UseBootstrapCodeParams{
			BootstrapUsedAt:   sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
			BootstrapCodeHash: cer.join.codeHash,
		})
		if err != nil {
			return write.Result{}, fmt.Errorf("passkey: use bootstrap code: %w", err)
		}
		if used != 1 {
			return write.Result{}, errBootstrapUsed
		}
		in, err = s.createJoined(w, now, cer, cred, label, 0, c)
		return write.Result{}, err
	})
	return in, err
}

func (s *Service) createJoined(w *write.W, now time.Time, cer ceremony, cred *webauthn.Credential, label string, invitationID int64, c Client) (SignIn, error) {
	created, err := account.CreateHumanIn(w, cer.join.name, cer.join.displayName, invitationID)
	if err != nil {
		return SignIn{}, err
	}
	if created.ID != cer.accountID {
		return SignIn{}, errJoiningRace
	}
	return s.addPasskeyAndSignIn(w.Context(), w.Queries(), now, created.ID, created.Name, cred, label, c)
}

func (s *Service) addPasskeyAndSignIn(ctx context.Context, q *store.Queries, now time.Time, accountID int64, accountName string, cred *webauthn.Credential, label string, c Client) (SignIn, error) {
	n, err := q.CountPasskeysWithCredential(ctx, cred.ID)
	if err != nil {
		return SignIn{}, fmt.Errorf("passkey: check credential: %w", err)
	}
	if n > 0 {
		return SignIn{}, errs.With(errs.ErrConflict, errs.Details{Field: "credential", Reason: "this passkey is already registered"})
	}
	passkeyID, err := q.InsertPasskey(ctx, db.InsertPasskeyParams{
		AccountID:    accountID,
		CredentialID: cred.ID,
		PublicKey:    cred.PublicKey,
		SignCount:    int64(cred.Authenticator.SignCount),
		Flags:        int64(cred.Flags.ProtocolValue()),
		Name:         label,
		CreatedAt:    now.UnixMilli(),
	})
	if err != nil {
		return SignIn{}, fmt.Errorf("passkey: insert: %w", err)
	}
	sess, err := s.sessions.CreateIn(ctx, q, accountID, session.Client{SourceIP: c.SourceIP, UserAgent: c.UserAgent})
	if err != nil {
		return SignIn{}, err
	}
	return SignIn{Session: sess, AccountName: accountName, PasskeyID: passkeyID}, nil
}

func (s *Service) codeRefused(ctx context.Context, now time.Time, c Client, event, name string, reason error) error {
	if s.Lockout != nil {
		if locked := s.Lockout.CheckSource(c.SourceIP); locked != nil {
			s.codeEvent(ctx, now, c, event, name, "refused while locked out")
			return locked
		}
	}
	d, _ := errs.DetailsOf(reason)
	s.codeEvent(ctx, now, c, event, name, d.Reason)
	if s.Failures != nil {
		s.Failures.RecordFailure(c.SourceIP, now)
	}
	return reason
}

func (s *Service) codeEvent(ctx context.Context, now time.Time, c Client, event, name, reason string) {
	details, _ := json.Marshal(struct {
		Name   string `json:"name,omitempty"`
		Reason string `json:"reason"`
	}{Name: name, Reason: reason})
	ev := store.SecurityEvent{At: now, Event: event, Interface: interfaceWeb, SourceIP: c.SourceIP, Details: details}
	err := s.store.SecurityWrite(ctx, func(sec *store.Security) error { return sec.AppendEvent(ctx, ev) })
	if err != nil && s.Logger != nil {
		s.Logger.WarnContext(ctx, "security log write failed", slog.String("event", event), slog.Any("error", err))
	}
}
