package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionEdit = "ticket.edit"
	ActionMove = "ticket.move"
)

const (
	FieldTitle       = "title"
	FieldDescription = "description"
	FieldPriority    = "priority"
	FieldAssignee    = "assignee"
	FieldAIAgent     = "ai_agent"
	FieldAIModel     = "ai_model"
	FieldBranch      = "branch"
	FieldBaseBranch  = "base_branch"
	FieldColumn      = "column"
	FieldApprovedBy  = "approved_by"
	FieldApprovedAt  = "approved_at"
)

const (
	catalogueRetired = "retired"
	accountActive    = "active"
	holdKindReview   = "review_hold"
	sourceManual     = "manual"
)

var (
	errNothingToEdit = errs.With(errs.ErrInvalidInput, errs.Details{Reason: "the edit names no field to change"})
	errEditMoved     = errors.New("ticket: the ticket changed during the edit")
)

type Patch struct {
	Title                 *string
	Description           *string
	Priority              *string
	Assignee              *string
	AIAgent               *string
	AIModel               *string
	Branch                *string
	BaseBranch            *string
	ConfirmPossibleSecret bool
}

func (p Patch) empty() bool {
	return p.Title == nil && p.Description == nil && p.Priority == nil && p.Assignee == nil &&
		p.AIAgent == nil && p.AIModel == nil && p.Branch == nil && p.BaseBranch == nil
}

func (p Patch) text() bool {
	return p.Title != nil || p.Description != nil
}

type BaseBranchValue struct {
	Branch string `json:"branch"`
	Source string `json:"source"`
}

type patchInput struct {
	title       *string
	description *string
	priority    *Priority
	assignee    *string
	aiAgent     *string
	aiModel     *string
	branch      *string
	baseBranch  *string
	confirm     bool
}

type fieldChange struct {
	field    string
	oldValue any
	newValue any
	message  string
}

type editState struct {
	title            string
	descriptionBlob  []byte
	description      string
	priority         Priority
	assigneeID       sql.NullInt64
	assigneeName     string
	productID        sql.NullInt64
	productKey       string
	modelID          sql.NullInt64
	modelKey         string
	branch           string
	baseBranch       string
	baseBranchSource string
	column           Column
	rank             string
	approvedAt       sql.NullInt64
	approvedBy       sql.NullInt64
}

type editor struct {
	w       *write.W
	ctx     context.Context
	q       *store.Queries
	p       auth.Principal
	board   ticketBoard
	target  authz.Target
	row     db.GetMemberTicketRow
	ref     string
	old     editState
	next    editState
	changes []fieldChange

	mergeOverride bool
	withEpic      bool
}

func (s *Service) Edit(ctx context.Context, a Actor, id string, patch Patch, baseRevision int64) (Ticket, error) {
	if a.Principal.AccountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return Ticket{}, err
	}
	in, err := editInput(patch)
	if err != nil {
		return Ticket{}, err
	}
	itime := s.instanceTime().Int64
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		e, err := openEditor(w, a.Principal, key, number)
		if err != nil {
			return write.Result{}, err
		}
		if err := e.checkRevision(patch.text(), baseRevision); err != nil {
			return write.Result{}, err
		}
		if err := authz.Can(ctx, a.Principal, authz.EditTicket, e.target); err != nil {
			return write.Result{}, err
		}
		if err := e.apply(in); err != nil {
			return write.Result{}, err
		}
		if len(e.changes) > 0 {
			if err := e.save(); err != nil {
				return write.Result{}, err
			}
		}
		if err := s.touchClaim(e, itime); err != nil {
			return write.Result{}, err
		}
		t, err := load(ctx, q, a.Principal.AccountID, key, number)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(t)
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Ticket{}, err
	}
	var t Ticket
	if err := json.Unmarshal(result.Response, &t); err != nil {
		return Ticket{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return t, nil
}

func editInput(p Patch) (patchInput, error) {
	if p.empty() {
		return patchInput{}, errNothingToEdit
	}
	in := patchInput{
		assignee: trimmed(p.Assignee),
		aiAgent:  trimmed(p.AIAgent),
		aiModel:  trimmed(p.AIModel),
		branch:   trimmed(p.Branch),
		confirm:  p.ConfirmPossibleSecret,
	}
	if p.Title != nil {
		title := strings.TrimSpace(*p.Title)
		if err := validate.Title(title); err != nil {
			return patchInput{}, err
		}
		if strings.ContainsAny(title, "\r\n") {
			return patchInput{}, errTitleLines
		}
		in.title = &title
	}
	if p.Description != nil {
		description := *p.Description
		if strings.TrimSpace(description) == "" {
			description = ""
		}
		if err := validate.Description(description); err != nil {
			return patchInput{}, err
		}
		in.description = &description
	}
	if p.Priority != nil {
		priority, ok := ParsePriority(*p.Priority)
		if !ok {
			return patchInput{}, errPriority
		}
		in.priority = &priority
	}
	if in.branch != nil && *in.branch != "" {
		if err := validate.BranchName(FieldBranch, *in.branch); err != nil {
			return patchInput{}, err
		}
	}
	if p.BaseBranch != nil {
		base := strings.TrimSpace(*p.BaseBranch)
		if err := validate.BranchName(FieldBaseBranch, base); err != nil {
			return patchInput{}, err
		}
		in.baseBranch = &base
	}
	return in, nil
}

func trimmed(v *string) *string {
	if v == nil {
		return nil
	}
	s := strings.TrimSpace(*v)
	return &s
}

func openEditor(w *write.W, p auth.Principal, key string, number int64) (*editor, error) {
	e, err := openLinked(w, p, key, number)
	if err != nil {
		return nil, err
	}
	if err := e.checkTakenOver(); err != nil {
		return nil, err
	}
	return e, nil
}

func openLinked(w *write.W, p auth.Principal, key string, number int64) (*editor, error) {
	ctx, q := w.Context(), w.Queries()
	b, err := memberBoard(ctx, q, p.AccountID, key)
	if errors.Is(err, errNoBoard) {
		return nil, errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "no such ticket " + Ref(key, number)})
	}
	if err != nil {
		return nil, err
	}
	row, err := q.GetMemberTicket(ctx, db.GetMemberTicketParams{Key: b.key, TicketNumber: number, AccountID: p.AccountID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "no such ticket " + Ref(b.key, number)})
	}
	if err != nil {
		return nil, fmt.Errorf("ticket: read %s: %w", Ref(b.key, number), err)
	}
	e := &editor{w: w, ctx: ctx, q: q, p: p, board: b, row: row, ref: Ref(b.key, number)}
	if e.target, err = boardTarget(ctx, q, b); err != nil {
		return nil, err
	}
	if e.target.Hold, err = ticketHold(ctx, q, row.ID); err != nil {
		return nil, err
	}
	if e.old, err = e.state(); err != nil {
		return nil, err
	}
	e.next = e.old
	return e, nil
}

func ticketHold(ctx context.Context, q *store.Queries, ticketID int64) (authz.Hold, error) {
	var h authz.Hold
	hold, err := q.GetTicketHold(ctx, ticketID)
	switch {
	case err == nil:
		h.HolderID, h.HolderName = hold.AccountID, hold.Name
		h.Kind = authz.HoldClaim
		if hold.Kind == holdKindReview {
			h.Kind = authz.HoldReview
		}
	case !errors.Is(err, sql.ErrNoRows):
		return authz.Hold{}, fmt.Errorf("ticket: read claim: %w", err)
	}
	reviewer, err := q.GetTicketReviewer(ctx, ticketID)
	switch {
	case err == nil:
		h.ReviewerID = reviewer.AccountID
	case !errors.Is(err, sql.ErrNoRows):
		return authz.Hold{}, fmt.Errorf("ticket: read review claim: %w", err)
	}
	return h, nil
}

func (e *editor) state() (editState, error) {
	row := e.row
	priority := priorityAt(row.Priority)
	if priority == "" {
		return editState{}, fmt.Errorf("%w: %d", errBadPriority, row.Priority)
	}
	s := editState{
		title:            row.Title,
		descriptionBlob:  row.DescriptionBlob,
		priority:         priority,
		assigneeID:       row.AssigneeID,
		productID:        row.AiProductID,
		modelID:          row.AiModelID,
		branch:           row.Branch.String,
		baseBranch:       row.BaseBranch.String,
		baseBranchSource: row.BaseBranchSource,
		column:           Column(row.Stage),
		rank:             row.Rank,
		approvedAt:       row.ApprovedAt,
		approvedBy:       row.ApprovedBy,
	}
	if s.baseBranch == "" {
		s.baseBranch = row.BoardDefaultBranch
	}
	if len(row.DescriptionBlob) > 0 {
		content, err := e.q.GetTicketText(e.ctx, row.DescriptionBlob)
		if err != nil {
			return editState{}, fmt.Errorf("ticket: read description of %s: %w", e.ref, err)
		}
		s.description = content
	}
	if row.AssigneeID.Valid {
		name, err := e.q.GetTicketAccountName(e.ctx, row.AssigneeID.Int64)
		if err != nil {
			return editState{}, fmt.Errorf("ticket: read assignee of %s: %w", e.ref, err)
		}
		s.assigneeName = name
	}
	if row.AiProductID.Valid {
		p, err := e.q.GetTicketAIProduct(e.ctx, row.AiProductID.Int64)
		if err != nil {
			return editState{}, fmt.Errorf("ticket: read AI agent of %s: %w", e.ref, err)
		}
		s.productKey = p.ProductKey
	}
	if row.AiModelID.Valid {
		m, err := e.q.GetTicketAIModel(e.ctx, row.AiModelID.Int64)
		if err != nil {
			return editState{}, fmt.Errorf("ticket: read AI model of %s: %w", e.ref, err)
		}
		s.modelKey = m.ModelKey
	}
	return s, nil
}

func (e *editor) checkRevision(text bool, base int64) error {
	if !text || base == e.row.Revision {
		return nil
	}
	reason := fmt.Sprintf("%s is at revision %d, but the edit is based on revision %d; read the ticket again and reapply the change", e.ref, e.row.Revision, base)
	if base == 0 {
		reason = fmt.Sprintf("a title or description edit must name the ticket's current revision; %s is at revision %d", e.ref, e.row.Revision)
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: "revision", Reason: reason, Revision: e.row.Revision})
}

func (e *editor) apply(in patchInput) error {
	steps := []func(patchInput) error{
		e.applyTitle,
		e.applyDescription,
		e.applyPriority,
		e.applyAssignee,
		e.applyCatalogue,
		e.applyBranches,
	}
	for _, step := range steps {
		if err := step(in); err != nil {
			return err
		}
	}
	return e.applyReapproval()
}

func (e *editor) change(field string, oldValue, newValue any, message string) {
	e.changes = append(e.changes, fieldChange{field: field, oldValue: oldValue, newValue: newValue, message: message})
}

func (e *editor) changed(field string) bool {
	for _, c := range e.changes {
		if c.field == field {
			return true
		}
	}
	return false
}

func (e *editor) applyTitle(in patchInput) error {
	if in.title == nil || *in.title == e.old.title {
		return nil
	}
	if err := checkSecretTexts(in.confirm, fieldText{FieldTitle, *in.title}); err != nil {
		return err
	}
	e.next.title = *in.title
	e.change(FieldTitle, e.old.title, e.next.title, fmt.Sprintf("Changed the title of %s to %q", e.ref, e.next.title))
	return nil
}

func (e *editor) applyDescription(in patchInput) error {
	if in.description == nil || *in.description == e.old.description {
		return nil
	}
	if err := checkSecretTexts(in.confirm, fieldText{FieldDescription, *in.description}); err != nil {
		return err
	}
	e.next.description = *in.description
	e.next.descriptionBlob = nil
	message := fmt.Sprintf("Cleared the description of %s", e.ref)
	if e.next.description != "" {
		hash, err := e.w.PutText(e.next.description)
		if err != nil {
			return err
		}
		e.next.descriptionBlob = hash
		message = fmt.Sprintf("Changed the description of %s", e.ref)
	}
	e.change(FieldDescription, blobValue(e.old.descriptionBlob), blobValue(e.next.descriptionBlob), message)
	return nil
}

func blobValue(hash []byte) any {
	if len(hash) == 0 {
		return nil
	}
	return write.Blob(hash)
}

func (e *editor) applyPriority(in patchInput) error {
	if in.priority == nil || *in.priority == e.old.priority {
		return nil
	}
	next := *in.priority
	if next.raised() && next.level() < e.old.priority.level() {
		if err := authz.Can(e.ctx, e.p, authz.RaisePriority, e.target); err != nil {
			return err
		}
	}
	e.next.priority = next
	e.change(FieldPriority, e.old.priority, next, fmt.Sprintf("Changed the priority of %s from %s to %s", e.ref, e.old.priority, next))
	return nil
}

func (e *editor) applyAssignee(in patchInput) error {
	if in.assignee == nil || *in.assignee == e.old.assigneeName {
		return nil
	}
	name := *in.assignee
	if name == "" {
		e.next.assigneeID, e.next.assigneeName = sql.NullInt64{}, ""
		e.change(FieldAssignee, e.old.assigneeName, nil, fmt.Sprintf("Unassigned %s", e.ref))
		return nil
	}
	acc, err := e.q.GetEditAccount(e.ctx, db.GetEditAccountParams{BoardID: e.board.id, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAssignee, Reason: fmt.Sprintf("no account is named %q", name)})
	}
	if err != nil {
		return fmt.Errorf("ticket: read assignee %q: %w", name, err)
	}
	if acc.State != accountActive {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAssignee, Reason: fmt.Sprintf("account %s is disabled", acc.Name)})
	}
	if acc.Member != 1 {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAssignee, Reason: fmt.Sprintf("account %s is not a member of board %s", acc.Name, e.board.key)})
	}
	e.next.assigneeID, e.next.assigneeName = sql.NullInt64{Int64: acc.ID, Valid: true}, acc.Name
	e.change(FieldAssignee, optional(e.old.assigneeName), acc.Name, fmt.Sprintf("Assigned %s to %s", e.ref, acc.Name))
	return nil
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (e *editor) applyCatalogue(in patchInput) error {
	if in.aiAgent != nil && *in.aiAgent != e.old.productKey {
		if err := e.setProduct(*in.aiAgent); err != nil {
			return err
		}
	}
	if in.aiModel != nil {
		if err := e.setModel(*in.aiModel); err != nil {
			return err
		}
	}
	if e.next.modelID.Valid && e.next.productID != e.old.productID && e.next.modelID == e.old.modelID {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIModel, Reason: fmt.Sprintf("model %s is not a model of AI agent %s; set ai_model too, or clear it", e.old.modelKey, e.next.productKey)})
	}
	if e.next.productID != e.old.productID {
		e.change(FieldAIAgent, optional(e.old.productKey), optional(e.next.productKey), catalogueMessage(e.ref, "AI agent", e.next.productKey))
	}
	if e.next.modelID != e.old.modelID {
		e.change(FieldAIModel, optional(e.old.modelKey), optional(e.next.modelKey), catalogueMessage(e.ref, "AI model", e.next.modelKey))
	}
	return nil
}

func catalogueMessage(ref, what, key string) string {
	if key == "" {
		return fmt.Sprintf("Cleared the %s of %s", what, ref)
	}
	return fmt.Sprintf("Set the %s of %s to %s", what, ref, key)
}

func (e *editor) setProduct(key string) error {
	if key == "" {
		e.next.productID, e.next.productKey = sql.NullInt64{}, ""
		e.next.modelID, e.next.modelKey = sql.NullInt64{}, ""
		return nil
	}
	p, err := e.q.GetEditAIProduct(e.ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIAgent, Reason: fmt.Sprintf("%q is not an AI agent in the catalogue; ask a human to add it", key)})
	}
	if err != nil {
		return fmt.Errorf("ticket: read AI agent %q: %w", key, err)
	}
	if p.State == catalogueRetired {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIAgent, Reason: fmt.Sprintf("AI agent %s is retired and cannot be chosen", p.ProductKey)})
	}
	e.next.productID, e.next.productKey = sql.NullInt64{Int64: p.ID, Valid: true}, p.ProductKey
	return nil
}

func (e *editor) setModel(key string) error {
	if key == "" {
		e.next.modelID, e.next.modelKey = sql.NullInt64{}, ""
		return nil
	}
	if !e.next.productID.Valid {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIModel, Reason: "a model needs an AI agent; set ai_agent too"})
	}
	if e.next.productID == e.old.productID && key == e.old.modelKey {
		e.next.modelID, e.next.modelKey = e.old.modelID, e.old.modelKey
		return nil
	}
	m, err := e.q.GetEditAIModel(e.ctx, db.GetEditAIModelParams{ProductID: e.next.productID.Int64, ModelKey: key})
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIModel, Reason: fmt.Sprintf("%q is not a model of AI agent %s in the catalogue; ask a human to add it", key, e.next.productKey)})
	}
	if err != nil {
		return fmt.Errorf("ticket: read AI model %q: %w", key, err)
	}
	if m.State == catalogueRetired {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldAIModel, Reason: fmt.Sprintf("model %s is retired and cannot be chosen", m.ModelKey)})
	}
	e.next.modelID, e.next.modelKey = sql.NullInt64{Int64: m.ID, Valid: true}, m.ModelKey
	return nil
}

func (e *editor) applyBranches(in patchInput) error {
	if in.branch != nil && *in.branch != e.old.branch {
		if err := e.checkMergeBranches(FieldBranch); err != nil {
			return err
		}
		if err := e.checkBranchRights(FieldBranch); err != nil {
			return err
		}
		e.next.branch = *in.branch
		message := fmt.Sprintf("Set the branch of %s to %s", e.ref, e.next.branch)
		if e.next.branch == "" {
			message = fmt.Sprintf("Cleared the branch of %s", e.ref)
		}
		e.change(FieldBranch, optional(e.old.branch), optional(e.next.branch), message)
	}
	if in.baseBranch != nil && (*in.baseBranch != e.old.baseBranch || e.old.baseBranchSource != sourceManual) {
		if err := e.checkMergeBranches(FieldBaseBranch); err != nil {
			return err
		}
		if err := e.checkBranchRights(FieldBaseBranch); err != nil {
			return err
		}
		e.setBaseBranch(*in.baseBranch, sourceManual)
	}
	return nil
}

func (e *editor) checkBranchRights(field string) error {
	if e.p.Kind == auth.KindHuman {
		return nil
	}
	h := e.target.Hold
	if h.Kind == authz.HoldClaim && h.HolderID == e.p.AccountID {
		return nil
	}
	return errs.With(errs.ErrForbidden, errs.Details{Field: field, Reason: fmt.Sprintf("only the claim holder or a human may change the %s of %s", strings.ReplaceAll(field, "_", " "), e.ref)})
}

func (e *editor) applyReapproval() error {
	working := e.old.column == InProgress || e.old.column == Review
	if e.row.Closed == 1 || e.old.column != Ready && (!working || !e.old.approvedAt.Valid) {
		return nil
	}
	var edited []string
	for _, field := range []string{FieldTitle, FieldDescription, FieldAIAgent, FieldAIModel} {
		if e.changed(field) {
			edited = append(edited, strings.ReplaceAll(field, "_", " "))
		}
	}
	if len(edited) == 0 {
		return nil
	}
	err := authz.Can(e.ctx, e.p, authz.ApproveIntoReady, e.target)
	if err == nil {
		return nil
	}
	if !errors.Is(err, errs.ErrForbidden) {
		return err
	}
	if working {
		return e.dropApproval(edited)
	}
	position, err := endRank(e.ctx, e.q, e.board.id, Backlog)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = Backlog, position
	e.change(FieldColumn, Ready, Backlog, fmt.Sprintf("Returned %s to Backlog: %s, who may not approve tickets into Ready, changed its %s, so it must be approved again", e.ref, e.p.Name, strings.Join(edited, ", ")))
	return nil
}

func (e *editor) dropApproval(edited []string) error {
	var approver string
	if e.old.approvedBy.Valid {
		var err error
		if approver, err = e.q.GetTicketAccountName(e.ctx, e.old.approvedBy.Int64); err != nil {
			return fmt.Errorf("ticket: read who approved %s: %w", e.ref, err)
		}
	}
	e.next.approvedAt, e.next.approvedBy = sql.NullInt64{}, sql.NullInt64{}
	e.change(FieldApprovedBy, optional(approver), nil, fmt.Sprintf("Dropped the approval of %s: %s, who may not approve tickets into Ready, changed its %s", e.ref, e.p.Name, strings.Join(edited, ", ")))
	return nil
}

func (e *editor) save() error {
	n := e.next
	affected, err := e.q.UpdateTicketFields(e.ctx, db.UpdateTicketFieldsParams{
		Title:            n.title,
		DescriptionBlob:  n.descriptionBlob,
		Priority:         n.priority.level(),
		AssigneeID:       n.assigneeID,
		AiProductID:      n.productID,
		AiModelID:        n.modelID,
		Branch:           sql.NullString{String: n.branch, Valid: n.branch != ""},
		BaseBranch:       sql.NullString{String: n.baseBranch, Valid: n.baseBranch != ""},
		BaseBranchSource: n.baseBranchSource,
		Stage:            string(n.column),
		TicketRank:       n.rank,
		ApprovedAt:       n.approvedAt,
		ApprovedBy:       n.approvedBy,
		UpdatedAt:        e.w.Now().UnixMilli(),
		UpdatedBy:        nullInt(e.p.AccountID),
		ID:               e.row.ID,
		Revision:         e.row.Revision,
	})
	if err != nil {
		return fmt.Errorf("ticket: update %s: %w", e.ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	event := map[string]any{"id": e.ref, "revision": revision}
	for _, c := range e.changes {
		action := ActionEdit
		if c.field == FieldColumn {
			action = ActionMove
		}
		err := e.w.Activity(write.ActivityEntry{
			BoardID:  e.board.id,
			TicketID: e.row.ID,
			Action:   action,
			Field:    c.field,
			OldValue: c.oldValue,
			NewValue: c.newValue,
			Message:  c.message,
		})
		if err != nil {
			return err
		}
		event[c.field] = c.newValue
	}
	if e.next.column != e.old.column {
		event["rank"] = e.next.rank
	}
	if e.next.approvedAt != e.old.approvedAt {
		event[FieldApprovedAt] = nil
	}
	return e.event(event)
}

func (e *editor) recordItem(field string, oldValue, newValue any, message string, list any) error {
	err := e.q.TouchTicket(e.ctx, db.TouchTicketParams{
		UpdatedAt: e.w.Now().UnixMilli(),
		UpdatedBy: nullInt(e.p.AccountID),
		ID:        e.row.ID,
	})
	if err != nil {
		return fmt.Errorf("ticket: update %s: %w", e.ref, err)
	}
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionEdit,
		Field:    field,
		OldValue: oldValue,
		NewValue: newValue,
		Message:  message,
	})
	if err != nil {
		return err
	}
	return e.event(map[string]any{"id": e.ref, "revision": revision, field: list})
}
