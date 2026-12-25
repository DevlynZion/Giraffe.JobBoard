package passkey

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	DefaultRPID        = "localhost"
	RPDisplayName      = "JobBoard"
	DefaultName        = "Passkey"
	MaxNameRunes       = 100
	MaxCredentialBytes = 64 * 1024
	EventSignInOK      = "signin.ok"
	EventSignInFail    = "signin.fail"
	EventAdd           = "passkey.add"
	EventRename        = "passkey.rename"
	EventRevoke        = "passkey.revoke"
	interfaceWeb       = "web"
	accountStateActive = "active"
)

var (
	errSignInFailed    = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the passkey was not accepted"})
	errNoCeremony      = errs.With(errs.ErrInvalidInput, errs.Details{Field: "ceremony_id", Reason: "the ceremony is unknown, already used or expired; start again"})
	errHumansOnly      = errs.With(errs.ErrForbidden, errs.Details{Field: "account", Reason: "passkeys are for human accounts only"})
	errAccountDisabled = errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "the account is disabled"})
	errNeedsSession    = errs.With(errs.ErrForbidden, errs.Details{Field: "web_session", Reason: "this needs a signed-in web session"})
	errBusy            = errs.With(errs.ErrRateLimited, errs.Details{RetryAfter: time.Minute, Reason: "too many passkey ceremonies in progress"})
	ErrNoPasskey       = errs.With(errs.ErrNotFound, errs.Details{Field: "passkey", Reason: "no such passkey"})
	errNotConfigured   = errors.New("passkey: no relying party origin is configured")
)

type Client struct {
	SourceIP  string
	UserAgent string
}

type Ceremony struct {
	ID      string
	Options any
}

type Passkey struct {
	ID         int64
	Name       string
	CreatedAt  time.Time
	LastUsedAt time.Time
	RevokedAt  time.Time
}

type SignIn struct {
	Session     session.Created
	AccountName string
	PasskeyID   int64
}

type Service struct {
	Now      func() time.Time
	RPID     string
	Origins  []string
	Failures auth.FailureRecorder
	Lockout  auth.SourceLockout
	Logger   *slog.Logger
	Pipeline *write.Pipeline

	BootstrapUsed func()

	store      *store.Store
	sessions   *session.Service
	ceremonies *ceremonies
}

func New(st *store.Store, sessions *session.Service) *Service {
	return &Service{
		Now:        time.Now,
		RPID:       DefaultRPID,
		Failures:   auth.NewFailureCounter(),
		Logger:     slog.Default(),
		store:      st,
		sessions:   sessions,
		ceremonies: newCeremonies(),
	}
}

func LocalOrigin(port int) string {
	return "http://" + net.JoinHostPort(DefaultRPID, strconv.Itoa(port))
}

func UserHandle(accountID int64) []byte {
	return []byte(strconv.FormatInt(accountID, 10))
}

func AccountFromHandle(handle []byte) (int64, bool) {
	id, err := strconv.ParseInt(string(handle), 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != string(handle) {
		return 0, false
	}
	return id, true
}

func storedFlags(v int64) protocol.AuthenticatorFlags {
	if v < 0 || v > math.MaxUint8 {
		return 0
	}
	return protocol.AuthenticatorFlags(v)
}

func storedSignCount(v int64) uint32 {
	if v < 0 || v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

type user struct {
	id          int64
	name        string
	displayName string
	credentials []webauthn.Credential
	passkeyIDs  map[string]int64
}

func (u *user) WebAuthnID() []byte                         { return UserHandle(u.id) }
func (u *user) WebAuthnName() string                       { return u.name }
func (u *user) WebAuthnDisplayName() string                { return u.displayName }
func (u *user) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func (u *user) descriptors() []protocol.CredentialDescriptor {
	return webauthn.Credentials(u.credentials).CredentialDescriptors()
}

func (s *Service) relyingParty() (*webauthn.WebAuthn, error) {
	if len(s.Origins) == 0 {
		return nil, errNotConfigured
	}
	rpid := s.RPID
	if rpid == "" {
		rpid = DefaultRPID
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:                  rpid,
		RPDisplayName:         RPDisplayName,
		RPOrigins:             s.Origins,
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			RequireResidentKey: protocol.ResidentKeyRequired(),
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			UserVerification:   protocol.VerificationRequired,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("passkey: relying party: %w", err)
	}
	return wa, nil
}

func (s *Service) loadUser(ctx context.Context, accountID int64) (*user, error) {
	var account db.GetPasskeyAccountRow
	var rows []db.ListAccountPasskeysRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if account, err = q.GetPasskeyAccount(ctx, accountID); err != nil {
			return err
		}
		rows, err = q.ListAccountPasskeys(ctx, accountID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	}
	if err != nil {
		return nil, fmt.Errorf("passkey: read account: %w", err)
	}
	if account.Kind != string(auth.KindHuman) {
		return nil, errHumansOnly
	}
	if account.State != accountStateActive {
		return nil, errAccountDisabled
	}
	u := &user{id: account.ID, name: account.Name, displayName: account.Name, passkeyIDs: map[string]int64{}}
	if account.DisplayName.Valid && strings.TrimSpace(account.DisplayName.String) != "" {
		u.displayName = account.DisplayName.String
	}
	for _, row := range rows {
		if row.RevokedAt.Valid {
			continue
		}
		u.credentials = append(u.credentials, webauthn.Credential{
			ID:            row.CredentialID,
			PublicKey:     row.PublicKey,
			Flags:         webauthn.NewCredentialFlags(storedFlags(row.Flags)),
			Authenticator: webauthn.Authenticator{SignCount: storedSignCount(row.SignCount)},
		})
		u.passkeyIDs[string(row.CredentialID)] = row.ID
	}
	return u, nil
}

func (s *Service) BeginRegistration(ctx context.Context, p auth.Principal, c Client) (Ceremony, error) {
	if p.SessionID == 0 {
		return Ceremony{}, errNeedsSession
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	u, err := s.loadUser(ctx, p.AccountID)
	if err != nil {
		return Ceremony{}, err
	}
	creation, data, err := wa.BeginRegistration(u,
		webauthn.WithExclusions(u.descriptors()),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
	)
	if err != nil {
		return Ceremony{}, fmt.Errorf("passkey: begin registration: %w", err)
	}
	return s.begin(ceremony{kind: kindRegister, source: c.SourceIP, accountID: p.AccountID, sessionID: p.SessionID, data: *data}, creation)
}

func (s *Service) FinishRegistration(ctx context.Context, p auth.Principal, ceremonyID, name string, credential []byte, c Client) (Passkey, error) {
	if p.SessionID == 0 {
		return Passkey{}, errNeedsSession
	}
	name, err := passkeyName(name)
	if err != nil {
		return Passkey{}, err
	}
	now := s.Now()
	cer, ok := s.ceremonies.take(now, ceremonyID, kindRegister)
	if !ok || cer.accountID != p.AccountID || cer.sessionID != p.SessionID {
		return Passkey{}, errNoCeremony
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Passkey{}, err
	}
	u, err := s.loadUser(ctx, p.AccountID)
	if err != nil {
		return Passkey{}, err
	}
	parsed, err := parseCreation(credential)
	if err != nil {
		return Passkey{}, err
	}
	cred, err := wa.CreateCredential(u, cer.data, parsed)
	if err != nil {
		return Passkey{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "the passkey could not be registered: " + protocolReason(err)})
	}
	if err := s.checkNewCredential(ctx, cred.ID); err != nil {
		return Passkey{}, err
	}
	details, err := json.Marshal(struct {
		Name string `json:"name"`
	}{Name: name})
	if err != nil {
		return Passkey{}, fmt.Errorf("passkey: event details: %w", err)
	}
	var id int64
	err = s.store.WriteSecurityThenTask(ctx,
		func(sec *store.Security) error {
			return sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       EventAdd,
				AccountID:   u.id,
				AccountName: u.name,
				SessionID:   p.SessionID,
				Interface:   interfaceWeb,
				SourceIP:    c.SourceIP,
				Details:     details,
			})
		},
		func(q *store.Queries) error {
			id, err = q.InsertPasskey(ctx, db.InsertPasskeyParams{
				AccountID:    u.id,
				CredentialID: cred.ID,
				PublicKey:    cred.PublicKey,
				SignCount:    int64(cred.Authenticator.SignCount),
				Flags:        int64(cred.Flags.ProtocolValue()),
				Name:         name,
				CreatedAt:    now.UnixMilli(),
			})
			if err != nil {
				return fmt.Errorf("passkey: insert: %w", err)
			}
			return nil
		})
	if err != nil {
		return Passkey{}, err
	}
	return Passkey{ID: id, Name: name, CreatedAt: time.UnixMilli(now.UnixMilli()).UTC()}, nil
}

func (s *Service) checkNewCredential(ctx context.Context, credentialID []byte) error {
	var n int64
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		n, err = q.CountPasskeysWithCredential(ctx, credentialID)
		return err
	})
	if err != nil {
		return fmt.Errorf("passkey: check credential: %w", err)
	}
	if n > 0 {
		return errs.With(errs.ErrConflict, errs.Details{Field: "credential", Reason: "this passkey is already registered"})
	}
	return nil
}

func (s *Service) BeginLogin(_ context.Context, c Client) (Ceremony, error) {
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	assertion, data, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return Ceremony{}, fmt.Errorf("passkey: begin sign-in: %w", err)
	}
	return s.begin(ceremony{kind: kindLogin, source: c.SourceIP, data: *data}, assertion)
}

func (s *Service) FinishLogin(ctx context.Context, ceremonyID string, credential []byte, c Client) (SignIn, error) {
	now := s.Now()
	var found *user
	fail := func(reason string, err error) (SignIn, error) {
		s.signInFailed(ctx, now, found, c, reason, "sign-in")
		if s.Failures != nil {
			s.Failures.RecordFailure(c.SourceIP, now)
		}
		return SignIn{}, err
	}
	cer, ok := s.ceremonies.take(now, ceremonyID, kindLogin)
	if !ok {
		return fail("unknown or expired ceremony", errNoCeremony)
	}
	wa, err := s.relyingParty()
	if err != nil {
		return SignIn{}, err
	}
	parsed, err := parseAssertion(credential)
	if err != nil {
		return fail("malformed assertion", err)
	}
	var lookupErr error
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		accountID, ok := AccountFromHandle(userHandle)
		if !ok {
			return nil, errors.New("unknown user handle")
		}
		u, err := s.loadUser(ctx, accountID)
		if err != nil {
			lookupErr = err
			return nil, err
		}
		found = u
		return u, nil
	}
	_, cred, err := wa.ValidatePasskeyLogin(handler, cer.data, parsed)
	if err != nil {
		if errors.Is(lookupErr, errAccountDisabled) {
			return fail("account disabled", errAccountDisabled)
		}
		if lookupErr != nil && !isClientError(lookupErr) {
			return SignIn{}, lookupErr
		}
		return fail(protocolReason(err), errSignInFailed)
	}
	if cred.Authenticator.CloneWarning {
		return fail("sign count did not increase", errSignInFailed)
	}
	passkeyID := found.passkeyIDs[string(cred.ID)]
	if err := s.recordUse(ctx, passkeyID, cred, now); err != nil {
		if errors.Is(err, errSignInFailed) {
			return fail("passkey revoked", err)
		}
		return SignIn{}, err
	}
	created, err := s.sessions.Create(ctx, found.id, session.Client{SourceIP: c.SourceIP, UserAgent: c.UserAgent})
	if err != nil {
		return SignIn{}, err
	}
	details, err := json.Marshal(struct {
		PasskeyID int64 `json:"passkey_id"`
	}{PasskeyID: passkeyID})
	if err != nil {
		return SignIn{}, fmt.Errorf("passkey: event details: %w", err)
	}
	err = s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          now,
			Event:       EventSignInOK,
			AccountID:   found.id,
			AccountName: found.name,
			SessionID:   created.ID,
			Interface:   interfaceWeb,
			SourceIP:    c.SourceIP,
			Details:     details,
		})
	})
	if err != nil {
		return SignIn{}, err
	}
	return SignIn{Session: created, AccountName: found.name, PasskeyID: passkeyID}, nil
}

func (s *Service) BeginReauth(ctx context.Context, p auth.Principal, c Client) (Ceremony, error) {
	if p.SessionID == 0 {
		return Ceremony{}, errNeedsSession
	}
	wa, err := s.relyingParty()
	if err != nil {
		return Ceremony{}, err
	}
	u, err := s.loadUser(ctx, p.AccountID)
	if err != nil {
		return Ceremony{}, err
	}
	if len(u.credentials) == 0 {
		return Ceremony{}, errs.With(errs.ErrConflict, errs.Details{Field: "passkey", Reason: "the account has no passkey"})
	}
	assertion, data, err := wa.BeginLogin(u, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return Ceremony{}, fmt.Errorf("passkey: begin re-authentication: %w", err)
	}
	return s.begin(ceremony{kind: kindReauth, source: c.SourceIP, accountID: p.AccountID, sessionID: p.SessionID, data: *data}, assertion)
}

func (s *Service) Reauth(ctx context.Context, p auth.Principal, ceremonyID string, credential []byte, c Client) (time.Time, error) {
	if p.SessionID == 0 {
		return time.Time{}, errNeedsSession
	}
	now := s.Now()
	var found *user
	fail := func(reason string, err error) (time.Time, error) {
		s.signInFailed(ctx, now, found, c, reason, "reauth")
		return time.Time{}, err
	}
	cer, ok := s.ceremonies.take(now, ceremonyID, kindReauth)
	if !ok || cer.accountID != p.AccountID || cer.sessionID != p.SessionID {
		return time.Time{}, errNoCeremony
	}
	wa, err := s.relyingParty()
	if err != nil {
		return time.Time{}, err
	}
	u, err := s.loadUser(ctx, p.AccountID)
	if err != nil {
		return time.Time{}, err
	}
	found = u
	parsed, err := parseAssertion(credential)
	if err != nil {
		return fail("malformed assertion", err)
	}
	cred, err := wa.ValidateLogin(u, cer.data, parsed)
	if err != nil {
		return fail(protocolReason(err), errSignInFailed)
	}
	if cred.Authenticator.CloneWarning {
		return fail("sign count did not increase", errSignInFailed)
	}
	if err := s.recordUse(ctx, u.passkeyIDs[string(cred.ID)], cred, now); err != nil {
		if errors.Is(err, errSignInFailed) {
			return fail("passkey revoked", err)
		}
		return time.Time{}, err
	}
	if err := s.sessions.Reauth(ctx, p.SessionID, now); err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(now.UnixMilli()).UTC(), nil
}

func (s *Service) recordUse(ctx context.Context, passkeyID int64, cred *webauthn.Credential, now time.Time) error {
	return s.store.WriteTx(ctx, func(q *store.Queries) error {
		n, err := q.UsePasskey(ctx, db.UsePasskeyParams{
			SignCount:  int64(cred.Authenticator.SignCount),
			Flags:      int64(cred.Flags.ProtocolValue()),
			LastUsedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
			ID:         passkeyID,
		})
		if err != nil {
			return fmt.Errorf("passkey: record use: %w", err)
		}
		if n != 1 {
			return errSignInFailed
		}
		return nil
	})
}

func (s *Service) ListPasskeys(ctx context.Context, accountID int64) ([]Passkey, error) {
	var rows []db.ListAccountPasskeysRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListAccountPasskeys(ctx, accountID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("passkey: list: %w", err)
	}
	out := make([]Passkey, 0, len(rows))
	for _, row := range rows {
		out = append(out, Passkey{
			ID:         row.ID,
			Name:       row.Name,
			CreatedAt:  time.UnixMilli(row.CreatedAt).UTC(),
			LastUsedAt: fromNull(row.LastUsedAt),
			RevokedAt:  fromNull(row.RevokedAt),
		})
	}
	return out, nil
}

func (s *Service) RenamePasskey(ctx context.Context, p auth.Principal, passkeyID int64, name string, c Client) error {
	if p.SessionID == 0 {
		return errNeedsSession
	}
	if strings.TrimSpace(name) == "" {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "is required"})
	}
	name, err := passkeyName(name)
	if err != nil {
		return err
	}
	row, err := s.ownPasskey(ctx, p, passkeyID)
	if err != nil {
		return err
	}
	if row.RevokedAt.Valid {
		return ErrNoPasskey
	}
	if row.Name == name {
		return nil
	}
	details, err := json.Marshal(struct {
		PasskeyID int64  `json:"passkey_id"`
		Name      string `json:"name"`
		OldName   string `json:"old_name"`
	}{PasskeyID: row.ID, Name: name, OldName: row.Name})
	if err != nil {
		return fmt.Errorf("passkey: event details: %w", err)
	}
	return s.store.WriteSecurityThenTask(ctx,
		func(sec *store.Security) error {
			return sec.AppendEvent(ctx, store.SecurityEvent{
				At:          s.Now(),
				Event:       EventRename,
				AccountID:   row.AccountID,
				AccountName: row.AccountName,
				SessionID:   p.SessionID,
				Interface:   interfaceWeb,
				SourceIP:    c.SourceIP,
				Details:     details,
			})
		},
		func(q *store.Queries) error {
			n, err := q.RenamePasskey(ctx, db.RenamePasskeyParams{Name: name, ID: row.ID})
			if err != nil {
				return fmt.Errorf("passkey: rename: %w", err)
			}
			if n != 1 {
				return ErrNoPasskey
			}
			return nil
		})
}

func (s *Service) ownPasskey(ctx context.Context, p auth.Principal, passkeyID int64) (db.GetPasskeyRow, error) {
	var row db.GetPasskeyRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetPasskey(ctx, passkeyID)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.AccountID != p.AccountID) {
		return db.GetPasskeyRow{}, ErrNoPasskey
	}
	if err != nil {
		return db.GetPasskeyRow{}, fmt.Errorf("passkey: read: %w", err)
	}
	return row, nil
}

func (s *Service) RevokePasskey(ctx context.Context, p auth.Principal, passkeyID int64) error {
	if p.SessionID == 0 {
		return errNeedsSession
	}
	row, err := s.ownPasskey(ctx, p, passkeyID)
	if err != nil {
		return err
	}
	if row.RevokedAt.Valid {
		return nil
	}
	now := s.Now()
	details, err := json.Marshal(struct {
		PasskeyID int64  `json:"passkey_id"`
		Name      string `json:"name"`
		RevokedBy int64  `json:"revoked_by,omitempty"`
	}{PasskeyID: row.ID, Name: row.Name, RevokedBy: p.AccountID})
	if err != nil {
		return fmt.Errorf("passkey: event details: %w", err)
	}
	return s.store.WriteSecurityThenTask(ctx,
		func(sec *store.Security) error {
			if err := sec.RecordRevoked(ctx, store.CredentialPasskey, row.CredentialID, now); err != nil {
				return err
			}
			return sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       EventRevoke,
				AccountID:   row.AccountID,
				AccountName: row.AccountName,
				TokenID:     p.TokenID,
				SessionID:   p.SessionID,
				Details:     details,
			})
		},
		func(q *store.Queries) error {
			_, err := q.RevokePasskey(ctx, db.RevokePasskeyParams{
				RevokedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
				RevokedBy: sql.NullInt64{Int64: p.AccountID, Valid: p.AccountID != 0},
				ID:        row.ID,
			})
			if err != nil {
				return fmt.Errorf("passkey: revoke: %w", err)
			}
			return nil
		})
}

func (s *Service) begin(cer ceremony, options any) (Ceremony, error) {
	id, err := s.ceremonies.put(s.Now(), cer)
	if err != nil {
		return Ceremony{}, err
	}
	return Ceremony{ID: id, Options: options}, nil
}

func (s *Service) signInFailed(ctx context.Context, now time.Time, u *user, c Client, reason, ceremony string) {
	details, _ := json.Marshal(struct {
		Ceremony string `json:"ceremony"`
		Reason   string `json:"reason"`
	}{Ceremony: ceremony, Reason: reason})
	ev := store.SecurityEvent{At: now, Event: EventSignInFail, Interface: interfaceWeb, SourceIP: c.SourceIP, Details: details}
	if u != nil {
		ev.AccountID = u.id
		ev.AccountName = u.name
	}
	err := s.store.SecurityWrite(ctx, func(sec *store.Security) error { return sec.AppendEvent(ctx, ev) })
	if err != nil && s.Logger != nil {
		s.Logger.WarnContext(ctx, "security log write failed", slog.String("event", EventSignInFail), slog.Any("error", err))
	}
}

func passkeyName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return DefaultName, nil
	}
	if !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "must be printable text"})
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return "", errs.With(errs.ErrTooLarge, errs.Details{Field: "name", Reason: fmt.Sprintf("must be at most %d characters", MaxNameRunes)})
	}
	return name, nil
}

func parseCreation(credential []byte) (*protocol.ParsedCredentialCreationData, error) {
	if err := checkCredentialSize(credential); err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(credential)
	if err != nil {
		return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "not a WebAuthn registration response: " + protocolReason(err)})
	}
	return parsed, nil
}

func parseAssertion(credential []byte) (*protocol.ParsedCredentialAssertionData, error) {
	if err := checkCredentialSize(credential); err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(credential)
	if err != nil {
		return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "not a WebAuthn assertion: " + protocolReason(err)})
	}
	return parsed, nil
}

func checkCredentialSize(credential []byte) error {
	if len(bytes.TrimSpace(credential)) == 0 {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "is required"})
	}
	if len(credential) > MaxCredentialBytes {
		return errs.With(errs.ErrTooLarge, errs.Details{Field: "credential", Reason: fmt.Sprintf("must be at most %d bytes", MaxCredentialBytes)})
	}
	return nil
}

func protocolReason(err error) string {
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Details != "" {
		return perr.Details
	}
	return err.Error()
}

func isClientError(err error) bool {
	_, ok := errs.DetailsOf(err)
	return ok
}

func fromNull(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}
