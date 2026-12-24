package enroll

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	MaxFolderRunes = 255

	worktreePrefix  = "w_"
	worktreeLength  = 16
	defaultAgent    = "agent"
	defaultWorktree = "worktree"
	maxDefaultName  = names.MaxNameLength - len("-9999")
)

type Request struct {
	Secret     string
	AgentName  string
	ProductKey string
	Folder     string
	SourceIP   string
}

type Enrolled struct {
	Account     string
	WorktreeUID string
	Token       string
}

var (
	errSecretMissing    = errs.With(errs.ErrInvalidInput, errs.Details{Field: "credential", Reason: "is required"})
	errBadAgentName     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "agent_name", Reason: "names are 1 to 64 letters, digits and - _ . @, starting with a letter or digit"})
	errNoProduct        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "product_key", Reason: "no such agent product in the AI catalogue"})
	errSecretWrong      = refusal("the enrollment credential is not valid")
	errSecretRevoked    = refusal("the enrollment credential was revoked")
	errSecretExpired    = refusal("the enrollment credential has expired")
	errSecretExhausted  = refusal("the enrollment credential has reached its maximum number of uses")
	errBoardUnavailable = refusal("the board of the enrollment credential is archived or deleted")
)

func refusal(reason string) error {
	return errs.With(errs.ErrNotEnrolled, errs.Details{Field: "credential", Reason: reason})
}

func (s *Service) Enroll(ctx context.Context, r Request) (Enrolled, error) {
	if s.Limiter != nil {
		if err := s.Limiter.AllowEnrollment(r.SourceIP); err != nil {
			return Enrolled{}, err
		}
	}
	r.Secret = strings.TrimSpace(r.Secret)
	r.AgentName = strings.TrimSpace(r.AgentName)
	r.ProductKey = strings.TrimSpace(r.ProductKey)
	r.Folder = strings.TrimSpace(r.Folder)
	if err := checkRequest(r); err != nil {
		return Enrolled{}, err
	}
	var out Enrolled
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceAPI}, func(w *write.W) (write.Result, error) {
		var err error
		out, err = s.enroll(w, r)
		return write.Result{}, err
	})
	if errors.Is(err, errs.ErrNotEnrolled) {
		return Enrolled{}, s.refuse(r.SourceIP, err)
	}
	if err != nil {
		return Enrolled{}, err
	}
	s.Metrics.Enrolled()
	return out, nil
}

func (s *Service) enroll(w *write.W, r Request) (Enrolled, error) {
	ctx, q := w.Context(), w.Queries()
	cred, err := use(ctx, q, r.Secret, w.Now())
	if err != nil {
		return Enrolled{}, err
	}
	productID, err := product(ctx, q, r.ProductKey)
	if err != nil {
		return Enrolled{}, err
	}
	base := r.AgentName
	if base == "" {
		base = defaultName(r.ProductKey, r.Folder)
	}
	name, err := account.UniqueAgentNameIn(ctx, q, base)
	if err != nil {
		return Enrolled{}, agentNameError(err)
	}
	created, err := account.CreateAgentIn(w, name, productID, cred.ID)
	if err != nil {
		return Enrolled{}, err
	}
	if _, err := board.AddMember(w, cred.BoardID, created.ID); err != nil {
		return Enrolled{}, err
	}
	uid := newWorktreeUID()
	err = q.InsertWorktree(ctx, db.InsertWorktreeParams{
		WorktreeUid: uid,
		AccountID:   created.ID,
		BoardID:     cred.BoardID,
		FolderName:  sql.NullString{String: r.Folder, Valid: true},
		EnrolledAt:  w.Now().UnixMilli(),
	})
	if err != nil {
		return Enrolled{}, fmt.Errorf("enroll: insert worktree: %w", err)
	}
	issued, err := s.tokens.IssueIn(ctx, q, created.ID, "worktree "+uid, time.Time{}, 0)
	if err != nil {
		return Enrolled{}, err
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  cred.BoardID,
		Action:   EventEnroll,
		NewValue: map[string]string{"account": created.Name, "worktree_uid": uid, "worktree_folder": r.Folder},
		Message:  fmt.Sprintf("Enrolled %s from worktree %q", created.Label(), r.Folder),
	})
	if err != nil {
		return Enrolled{}, err
	}
	agent := Actor{
		Principal: auth.Principal{AccountID: created.ID, Name: created.Name, TokenID: issued.ID},
		SourceIP:  r.SourceIP,
	}
	details := eventDetails{CredentialID: cred.ID, Board: cred.BoardKey, WorktreeUID: uid, Folder: r.Folder}
	if err := s.recordSecurity(w, agent, EventEnroll, details, nil); err != nil {
		return Enrolled{}, err
	}
	return Enrolled{Account: created.Name, WorktreeUID: uid, Token: issued.Token}, nil
}

func agentNameError(err error) error {
	d, ok := errs.DetailsOf(err)
	if !ok || !errors.Is(err, errs.ErrInvalidInput) {
		return err
	}
	d.Field = "agent_name"
	return errs.With(errs.ErrInvalidInput, d)
}

func (s *Service) Check(ctx context.Context, secret, sourceIP string) (Credential, error) {
	if s.Limiter != nil {
		if err := s.Limiter.AllowEnrollment(sourceIP); err != nil {
			return Credential{}, err
		}
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return Credential{}, errSecretMissing
	}
	var row db.GetEnrollmentCredentialByHashRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = find(ctx, q, secret)
		return err
	})
	if err == nil && (row.BoardArchivedAt.Valid || row.BoardDeletedAt.Valid) {
		err = errBoardUnavailable
	}
	if errors.Is(err, errs.ErrNotEnrolled) {
		return Credential{}, s.refuse(sourceIP, err)
	}
	if err != nil {
		return Credential{}, err
	}
	return Credential{
		ID:        row.ID,
		Board:     row.BoardKey,
		Status:    status(row.RevokedAt, row.ExpiresAt, row.UseCount, row.MaxUses, s.Now()),
		ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC(),
		MaxUses:   row.MaxUses,
		UseCount:  row.UseCount,
	}, nil
}

func find(ctx context.Context, q *store.Queries, secret string) (db.GetEnrollmentCredentialByHashRow, error) {
	row, err := q.GetEnrollmentCredentialByHash(ctx, Hash(secret))
	if errors.Is(err, sql.ErrNoRows) {
		return row, errSecretWrong
	}
	if err != nil {
		return row, fmt.Errorf("enroll: read credential: %w", err)
	}
	return row, nil
}

func use(ctx context.Context, q *store.Queries, secret string, now time.Time) (db.GetEnrollmentCredentialByHashRow, error) {
	row, err := find(ctx, q, secret)
	if err != nil {
		return row, err
	}
	switch status(row.RevokedAt, row.ExpiresAt, row.UseCount, row.MaxUses, now) {
	case StatusRevoked:
		return row, errSecretRevoked
	case StatusExpired:
		return row, errSecretExpired
	case StatusExhausted:
		return row, errSecretExhausted
	}
	if row.BoardArchivedAt.Valid || row.BoardDeletedAt.Valid {
		return row, errBoardUnavailable
	}
	n, err := q.UseEnrollmentCredential(ctx, db.UseEnrollmentCredentialParams{ID: row.ID, Now: now.UnixMilli()})
	if err != nil {
		return row, fmt.Errorf("enroll: count use: %w", err)
	}
	if n != 1 {
		return row, errSecretExhausted
	}
	return row, nil
}

func product(ctx context.Context, q *store.Queries, key string) (int64, error) {
	if key == "" {
		return 0, nil
	}
	id, err := q.GetAiProductIDByKey(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNoProduct
	}
	if err != nil {
		return 0, fmt.Errorf("enroll: read product: %w", err)
	}
	return id, nil
}

func (s *Service) refuse(sourceIP string, reason error) error {
	if s.Lockout != nil {
		if err := s.Lockout.CheckSource(sourceIP); err != nil {
			return err
		}
	}
	if s.Failures != nil {
		s.Failures.RecordFailure(sourceIP, s.Now())
	}
	return reason
}

func checkRequest(r Request) error {
	if r.Secret == "" {
		return errSecretMissing
	}
	if r.AgentName != "" && !names.ValidName(r.AgentName) {
		return errBadAgentName
	}
	return checkFolder(r.Folder)
}

func checkFolder(folder string) error {
	reason := ""
	switch {
	case folder == "":
		reason = "is required"
	case !utf8.ValidString(folder):
		reason = "must be valid UTF-8"
	case utf8.RuneCountInString(folder) > MaxFolderRunes:
		return errs.With(errs.ErrTooLarge, errs.Details{Field: "worktree_folder", Reason: fmt.Sprintf("must be at most %d characters", MaxFolderRunes)})
	case strings.ContainsAny(folder, `/\`):
		reason = "must be the folder's name, not its path"
	case strings.ContainsFunc(folder, unicode.IsControl):
		reason = "must not contain control characters"
	}
	if reason == "" {
		return nil
	}
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: "worktree_folder", Reason: reason})
}

func defaultName(productKey, folder string) string {
	agent := productKey
	if agent == "" {
		agent = defaultAgent
	}
	worktree := strings.Join(strings.FieldsFunc(folder, func(r rune) bool { return !names.ValidName("a" + string(r)) }), "-")
	if worktree == "" {
		worktree = defaultWorktree
	}
	name := []rune(agent + "@" + worktree)
	return string(name[:min(len(name), maxDefaultName)])
}

func newWorktreeUID() string {
	return worktreePrefix + strings.ToLower(rand.Text()[:worktreeLength])
}
