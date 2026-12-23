package account

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/names"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	MaxDisplayNameRunes = 200
	MaxReasonRunes      = 200
	MaxNameSuffix       = 9999

	ActionCreate   = "account.create"
	ActionDisable  = "account.disable"
	ActionEnable   = "account.enable"
	ActionUnassign = "ticket.assign"
	EventDisable   = "account.disable"
	EventEnable    = "account.enable"
)

type Account struct {
	ID              int64
	Name            string
	DisplayName     string
	Kind            auth.Kind
	AgentProductID  int64
	State           store.AccountStatus
	DisabledAt      time.Time
	DisabledBy      int64
	DisabledReason  string
	LastActiveAt    time.Time
	LastActiveITime int64
	EnrolledVia     int64
	InvitedVia      int64
	CreatedAt       time.Time
}

func (a Account) Disabled() bool {
	return a.State == store.AccountDisabled
}

func (a Account) Label() string {
	return Label(a.Name, a.Kind)
}

func Label(name string, kind auth.Kind) string {
	return name + " (" + string(kind) + ")"
}

var (
	errNameInvalid   = errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "names are 1 to 64 letters, digits and - _ . @, starting with a letter or digit"})
	errNameTaken     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "name is already taken"})
	errNameLookAlike = errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "name looks like an existing account"})
	errNoAccount     = errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	errNotHuman      = errs.With(errs.ErrForbidden, errs.Details{Reason: "only an active human account can disable or enable accounts"})
	errLastHuman     = errs.With(errs.ErrForbidden, errs.Details{Reason: "the last active human account cannot be disabled"})
)

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	now      func() time.Time
}

func New(st *store.Store, p *write.Pipeline, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, pipeline: p, now: now}
}

func (s *Service) CreateHuman(ctx context.Context, name, displayName string, invitedVia int64) (Account, error) {
	params, err := humanParams(name, displayName, invitedVia)
	if err != nil {
		return Account{}, err
	}
	return s.create(ctx, params)
}

func CreateHumanIn(w *write.W, name, displayName string, invitedVia int64) (Account, error) {
	params, err := humanParams(name, displayName, invitedVia)
	if err != nil {
		return Account{}, err
	}
	if !names.ValidName(params.Name) {
		return Account{}, errNameInvalid
	}
	params.NameSkeleton = names.Skeleton(params.Name)
	return insert(w, params)
}

func CheckHuman(ctx context.Context, q *store.Queries, name, displayName string) error {
	if _, err := humanParams(name, displayName, 0); err != nil {
		return err
	}
	if !names.ValidName(name) {
		return errNameInvalid
	}
	return checkNameFree(ctx, q, name, names.Skeleton(name))
}

func humanParams(name, displayName string, invitedVia int64) (db.InsertAccountParams, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = name
	}
	if err := checkText("display_name", displayName, MaxDisplayNameRunes); err != nil {
		return db.InsertAccountParams{}, err
	}
	return db.InsertAccountParams{
		Name:        name,
		DisplayName: nullString(displayName),
		Kind:        string(auth.KindHuman),
		InvitedVia:  nullInt(invitedVia),
	}, nil
}

func (s *Service) CreateAgent(ctx context.Context, name string, productID, enrolledVia int64) (Account, error) {
	return s.create(ctx, agentParams(name, productID, enrolledVia))
}

func CreateAgentIn(w *write.W, name string, productID, enrolledVia int64) (Account, error) {
	if !names.ValidName(name) {
		return Account{}, errNameInvalid
	}
	params := agentParams(name, productID, enrolledVia)
	params.NameSkeleton = names.Skeleton(name)
	return insert(w, params)
}

func agentParams(name string, productID, enrolledVia int64) db.InsertAccountParams {
	return db.InsertAccountParams{
		Name:           name,
		Kind:           string(auth.KindAgent),
		AgentProductID: nullInt(productID),
		EnrolledVia:    nullInt(enrolledVia),
	}
}

func (s *Service) create(ctx context.Context, params db.InsertAccountParams) (Account, error) {
	if !names.ValidName(params.Name) {
		return Account{}, errNameInvalid
	}
	params.NameSkeleton = names.Skeleton(params.Name)
	var created Account
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		var err error
		created, err = insert(w, params)
		return write.Result{}, err
	})
	if err != nil {
		return Account{}, err
	}
	return created, nil
}

func insert(w *write.W, params db.InsertAccountParams) (Account, error) {
	ctx, q := w.Context(), w.Queries()
	if err := checkNameFree(ctx, q, params.Name, params.NameSkeleton); err != nil {
		return Account{}, err
	}
	if err := checkReferences(ctx, q, params); err != nil {
		return Account{}, err
	}
	params.CreatedAt = w.Now().UnixMilli()
	id, err := q.InsertAccount(ctx, params)
	if err != nil {
		return Account{}, fmt.Errorf("account: insert: %w", err)
	}
	if params.Kind == string(auth.KindHuman) {
		if err := board.AddToAllBoards(w, id); err != nil {
			return Account{}, err
		}
	}
	row, err := q.GetAccount(ctx, id)
	if err != nil {
		return Account{}, fmt.Errorf("account: read created: %w", err)
	}
	created := fromRow(row)
	err = w.Activity(write.ActivityEntry{
		Action:   ActionCreate,
		NewValue: map[string]string{"name": created.Name, "kind": string(created.Kind)},
		Message:  "Created " + created.Label(),
	})
	if err != nil {
		return Account{}, err
	}
	return created, nil
}

func checkNameFree(ctx context.Context, q *store.Queries, name, skeleton string) error {
	clashes, err := q.FindAccountNameClashes(ctx, db.FindAccountNameClashesParams{Name: name, NameSkeleton: skeleton})
	if err != nil {
		return fmt.Errorf("account: check name: %w", err)
	}
	if len(clashes) == 0 {
		return nil
	}
	if slices.Contains(clashes, name) {
		return errNameTaken
	}
	return errNameLookAlike
}

func checkReferences(ctx context.Context, q *store.Queries, params db.InsertAccountParams) error {
	checks := []struct {
		ref    sql.NullInt64
		field  string
		exists func(context.Context, int64) (bool, error)
	}{
		{params.AgentProductID, "product", q.AiProductExists},
		{params.EnrolledVia, "enrollment_credential", q.EnrollmentCredentialExists},
		{params.InvitedVia, "invitation", q.InvitationExists},
	}
	for _, c := range checks {
		if !c.ref.Valid {
			continue
		}
		found, err := c.exists(ctx, c.ref.Int64)
		if err != nil {
			return fmt.Errorf("account: check %s: %w", c.field, err)
		}
		if !found {
			return errs.With(errs.ErrNotFound, errs.Details{Field: c.field, Reason: "no such " + strings.ReplaceAll(c.field, "_", " ")})
		}
	}
	return nil
}

func (s *Service) UniqueAgentName(ctx context.Context, base string) (string, error) {
	var unique string
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		unique, err = UniqueAgentNameIn(ctx, q, base)
		return err
	})
	return unique, err
}

func UniqueAgentNameIn(ctx context.Context, q *store.Queries, base string) (string, error) {
	if !names.ValidName(base) {
		return "", errNameInvalid
	}
	for n := 1; n <= MaxNameSuffix; n++ {
		candidate := base
		if n > 1 {
			candidate = base + "-" + strconv.Itoa(n)
		}
		if !names.ValidName(candidate) {
			return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "name is taken and too long to add a suffix"})
		}
		err := checkNameFree(ctx, q, candidate, names.Skeleton(candidate))
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, errs.ErrInvalidInput) {
			return "", err
		}
	}
	return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "no free suffix for this name"})
}

func (s *Service) Get(ctx context.Context, id int64) (Account, error) {
	return s.read(ctx, func(q *store.Queries) (db.Account, error) { return q.GetAccount(ctx, id) })
}

func (s *Service) GetByName(ctx context.Context, name string) (Account, error) {
	return s.read(ctx, func(q *store.Queries) (db.Account, error) { return q.GetAccountByName(ctx, name) })
}

func (s *Service) read(ctx context.Context, get func(q *store.Queries) (db.Account, error)) (Account, error) {
	var row db.Account
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = get(q)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, errNoAccount
	}
	if err != nil {
		return Account{}, fmt.Errorf("account: read: %w", err)
	}
	return fromRow(row), nil
}

func (s *Service) List(ctx context.Context, includeDisabled bool) ([]Account, error) {
	var rows []db.Account
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListAccounts(ctx, boolInt(includeDisabled))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("account: list: %w", err)
	}
	accounts := make([]Account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, fromRow(row))
	}
	return accounts, nil
}

func (s *Service) Disable(ctx context.Context, id int64, by write.Meta, reason string) error {
	reason = strings.TrimSpace(reason)
	if err := checkText("reason", reason, MaxReasonRunes); err != nil {
		return err
	}
	target, actor, err := s.prepare(ctx, id, by)
	if err != nil {
		return err
	}
	now := s.now()
	if target.Disabled() {
		return s.reconcile(ctx, target, actor, by, store.AccountDisabled, target.DisabledReason, now)
	}
	if err := s.keepLastHuman(ctx, target); err != nil {
		return err
	}
	err = s.recordSecurity(ctx, target, actor, by, store.AccountDisabled, reason, now)
	if err != nil {
		return err
	}
	_, err = s.pipeline.Do(ctx, by, func(w *write.W) (write.Result, error) {
		return write.Result{}, disableIn(w, target, reason, w.Now())
	})
	return err
}

func disableIn(w *write.W, target Account, reason string, at time.Time) error {
	changed, err := w.Queries().DisableAccount(w.Context(), db.DisableAccountParams{
		DisabledAt:     sql.NullInt64{Int64: at.UnixMilli(), Valid: true},
		DisabledBy:     nullInt(w.Meta().ActorID),
		DisabledReason: nullString(reason),
		ID:             target.ID,
	})
	if err != nil {
		return fmt.Errorf("account: disable: %w", err)
	}
	if changed == 0 {
		return nil
	}
	message := "Disabled " + target.Label()
	if reason != "" {
		message += ", reason: " + reason
	}
	err = w.Activity(write.ActivityEntry{Action: ActionDisable, Field: "state", OldValue: store.AccountActive, NewValue: store.AccountDisabled, Message: message})
	if err != nil {
		return err
	}
	if target.Kind == auth.KindAgent {
		return clearAssignments(w, target)
	}
	return nil
}

func clearAssignments(w *write.W, target Account) error {
	ctx, q := w.Context(), w.Queries()
	tickets, err := q.ListTicketsAssignedTo(ctx, nullInt(target.ID))
	if err != nil {
		return fmt.Errorf("account: list assigned tickets: %w", err)
	}
	for _, t := range tickets {
		err := q.ClearTicketAssignee(ctx, db.ClearTicketAssigneeParams{
			UpdatedAt: w.Now().UnixMilli(),
			UpdatedBy: nullInt(w.Meta().ActorID),
			ID:        t.ID,
		})
		if err != nil {
			return fmt.Errorf("account: clear assignee of ticket %d: %w", t.ID, err)
		}
		revision, err := w.BumpRevision(t.ID)
		if err != nil {
			return err
		}
		err = w.Activity(write.ActivityEntry{
			BoardID:  t.BoardID,
			TicketID: t.ID,
			Action:   ActionUnassign,
			Field:    "assignee",
			OldValue: target.Name,
			Message:  "Unassigned " + target.Label() + ": account disabled",
		})
		if err != nil {
			return err
		}
		change := map[string]any{"assignee": nil, "revision": revision}
		if t.EpicID.Valid {
			change["epic_id"] = t.EpicID.Int64
		}
		err = w.Event(t.BoardID, write.EntityTicket, t.ID, change)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Enable(ctx context.Context, id int64, by write.Meta) error {
	target, actor, err := s.prepare(ctx, id, by)
	if err != nil {
		return err
	}
	now := s.now()
	if !target.Disabled() {
		return s.reconcile(ctx, target, actor, by, store.AccountActive, "", now)
	}
	err = s.recordSecurity(ctx, target, actor, by, store.AccountActive, "", now)
	if err != nil {
		return err
	}
	_, err = s.pipeline.Do(ctx, by, func(w *write.W) (write.Result, error) {
		return write.Result{}, enableIn(w, target)
	})
	return err
}

func enableIn(w *write.W, target Account) error {
	changed, err := w.Queries().EnableAccount(w.Context(), target.ID)
	if err != nil {
		return fmt.Errorf("account: enable: %w", err)
	}
	if changed == 0 {
		return nil
	}
	return w.Activity(write.ActivityEntry{Action: ActionEnable, Field: "state", OldValue: store.AccountDisabled, NewValue: store.AccountActive, Message: "Enabled " + target.Label()})
}

func Reapply(w *write.W, fact store.AccountState) (bool, error) {
	row, err := w.Queries().GetAccountByName(w.Context(), fact.AccountName)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("account: read %q: %w", fact.AccountName, err)
	}
	target := fromRow(row)
	if target.State == fact.State || fact.ChangedAt.Before(target.CreatedAt) {
		return false, nil
	}
	if fact.State == store.AccountDisabled {
		return true, disableIn(w, target, fact.Reason, fact.ChangedAt)
	}
	return true, enableIn(w, target)
}

func (s *Service) prepare(ctx context.Context, id int64, by write.Meta) (Account, Account, error) {
	target, err := s.Get(ctx, id)
	if err != nil {
		return Account{}, Account{}, err
	}
	if by.ActorID == 0 {
		return target, Account{}, nil
	}
	actor, err := s.Get(ctx, by.ActorID)
	if errors.Is(err, errs.ErrNotFound) {
		return Account{}, Account{}, errNotHuman
	}
	if err != nil {
		return Account{}, Account{}, err
	}
	if actor.Kind != auth.KindHuman || actor.Disabled() {
		return Account{}, Account{}, errNotHuman
	}
	return target, actor, nil
}

func (s *Service) recordSecurity(ctx context.Context, target, actor Account, by write.Meta, state store.AccountStatus, reason string, at time.Time) error {
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return stateChange{target: target, actorName: actor.Name, by: by, state: state, reason: reason, at: at}.record(ctx, sec)
	})
}

type stateChange struct {
	target    Account
	actorName string
	by        write.Meta
	sourceIP  string
	state     store.AccountStatus
	reason    string
	at        time.Time
}

func (c stateChange) record(ctx context.Context, sec *store.Security) error {
	event := EventDisable
	if c.state == store.AccountActive {
		event = EventEnable
	}
	details, err := json.Marshal(struct {
		Kind   auth.Kind `json:"kind"`
		By     string    `json:"by,omitempty"`
		Reason string    `json:"reason,omitempty"`
	}{Kind: c.target.Kind, By: c.actorName, Reason: c.reason})
	if err != nil {
		return fmt.Errorf("account: event details: %w", err)
	}
	if err := sec.RecordAccountState(ctx, c.target.Name, c.state, c.reason, c.at); err != nil {
		return err
	}
	return sec.AppendEvent(ctx, store.SecurityEvent{
		At:          c.at,
		Event:       event,
		AccountID:   c.target.ID,
		AccountName: c.target.Name,
		TokenID:     c.by.TokenID,
		SessionID:   c.by.SessionID,
		Interface:   string(interfaceOf(c.by)),
		SourceIP:    c.sourceIP,
		Details:     details,
	})
}

func interfaceOf(m write.Meta) write.Interface {
	if m.Interface == "" {
		return write.InterfaceSystem
	}
	return m.Interface
}

func fromRow(row db.Account) Account {
	return Account{
		ID:              row.ID,
		Name:            row.Name,
		DisplayName:     row.DisplayName.String,
		Kind:            auth.Kind(row.Kind),
		AgentProductID:  row.AgentProductID.Int64,
		State:           store.AccountStatus(row.State),
		DisabledAt:      fromMillis(row.DisabledAt),
		DisabledBy:      row.DisabledBy.Int64,
		DisabledReason:  row.DisabledReason.String,
		LastActiveAt:    fromMillis(row.LastActiveAt),
		LastActiveITime: row.LastActiveItime.Int64,
		EnrolledVia:     row.EnrolledVia.Int64,
		InvitedVia:      row.InvitedVia.Int64,
		CreatedAt:       time.UnixMilli(row.CreatedAt).UTC(),
	}
}

func fromMillis(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}

func nullString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func checkText(field, s string, limit int) error {
	if !utf8.ValidString(s) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "must be valid UTF-8"})
	}
	if utf8.RuneCountInString(s) > limit {
		return errs.With(errs.ErrTooLarge, errs.Details{Field: field, Reason: fmt.Sprintf("must be at most %d characters", limit)})
	}
	return nil
}

func (s *Service) reconcile(ctx context.Context, target, actor Account, by write.Meta, want store.AccountStatus, reason string, at time.Time) error {
	var fact store.AccountState
	var found bool
	err := s.store.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		fact, found, err = sec.AccountState(ctx, target.Name)
		return err
	})
	if err != nil {
		return err
	}
	if found && fact.State == want || !found && want == store.AccountActive {
		return nil
	}
	return s.recordSecurity(ctx, target, actor, by, want, reason, at)
}

func (s *Service) keepLastHuman(ctx context.Context, target Account) error {
	return s.store.ReadTx(ctx, func(q *store.Queries) error {
		return checkLastHuman(ctx, q, target)
	})
}

func checkLastHuman(ctx context.Context, q *store.Queries, target Account) error {
	if target.Kind != auth.KindHuman {
		return nil
	}
	active, err := q.CountActiveHumans(ctx)
	if err != nil {
		return fmt.Errorf("account: count active humans: %w", err)
	}
	if active <= 1 {
		return errLastHuman
	}
	return nil
}
