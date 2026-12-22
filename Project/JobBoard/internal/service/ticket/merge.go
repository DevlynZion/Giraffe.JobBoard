package ticket

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionOverrideMerge = "ticket.merge_override"
	ActionCloseEpic     = "epic.close"
)

const (
	sourceBoard = "board"
	sourceEpic  = "epic"
)

const (
	fieldEpicState  = "state"
	reasonNotNeeded = "no longer needed"
)

type MergeTicket struct {
	EpicID     int64
	EpicRef    string
	BoardKey   string
	Branch     string
	BaseBranch string
}

type MergeOverride struct {
	Closed  bool
	Reason  string
	Confirm func(w *write.W, t Ticket) error
	Record  func(w *write.W, t Ticket) error
}

func (m MergeTicket) title() string {
	title := []rune(fmt.Sprintf("Merge epic %s into %s", m.EpicRef, m.BaseBranch))
	if len(title) > validate.MaxTitleRunes {
		return string(title[:validate.MaxTitleRunes-1]) + "…"
	}
	return string(title)
}

func (t Ticket) UnfinishedBlockerRefs() []string {
	var refs []string
	for _, b := range t.BlockedBy {
		if !b.Finished {
			refs = append(refs, b.Ref)
		}
	}
	return refs
}

func (s *Service) CreateMergeTicket(w *write.W, p auth.Principal, m MergeTicket, mark int64) (id int64, ref string, err error) {
	ctx, q := w.Context(), w.Queries()
	b, err := memberBoard(ctx, q, p.AccountID, m.BoardKey)
	if err != nil {
		return 0, "", err
	}
	if b.nextTicketNumber > mark {
		return 0, "", errNumberMoved
	}
	priority, err := defaultPriority(ctx, q, b.id)
	if err != nil {
		return 0, "", err
	}
	blockers, err := q.ListMergeBlockers(ctx, nullInt(m.EpicID))
	if err != nil {
		return 0, "", fmt.Errorf("ticket: list the tickets of %s: %w", m.EpicRef, err)
	}
	in := input{title: m.title(), column: Backlog, branch: m.Branch, baseBranch: m.BaseBranch, merge: true}
	refs := make([]string, len(blockers))
	for i, blocker := range blockers {
		refs[i] = Ref(b.key, blocker.Number)
		if blocker.Finished == 0 {
			in.column = Ready
		}
	}
	id, err = insert(w, b, in, priority, boardEpic{id: m.EpicID, ref: m.EpicRef})
	if err != nil {
		return 0, "", err
	}
	ref = Ref(b.key, b.nextTicketNumber)
	if len(blockers) == 0 {
		return id, ref, nil
	}
	err = q.InsertMergeBlockers(ctx, db.InsertMergeBlockersParams{MergeTicketID: id, CreatedAt: w.Now().UnixMilli(), CreatedBy: nullInt(p.AccountID), EpicID: nullInt(m.EpicID)})
	if err != nil {
		return 0, "", fmt.Errorf("ticket: block %s by the tickets of %s: %w", ref, m.EpicRef, err)
	}
	e, err := openEditor(w, p, b.key, b.nextTicketNumber)
	if err != nil {
		return 0, "", err
	}
	return id, ref, e.recordDependency(nil, refs, fmt.Sprintf("Marked %s as blocked by the other tickets of %s", ref, m.EpicRef))
}

func (s *Service) UpdateMergeTicket(w *write.W, p auth.Principal, number int64, old, next MergeTicket) error {
	e, err := openEditor(w, p, next.BoardKey, number)
	if err != nil {
		return err
	}
	if title := next.title(); e.old.title == old.title() && title != e.old.title {
		e.next.title = title
		e.change(FieldTitle, e.old.title, title, fmt.Sprintf("Changed the title of %s to %q", e.ref, title))
	}
	if next.Branch != e.old.branch {
		e.next.branch = next.Branch
		e.change(FieldBranch, optional(e.old.branch), next.Branch, fmt.Sprintf("Set the branch of %s to %s", e.ref, next.Branch))
	}
	e.setBaseBranch(next.BaseBranch, sourceManual)
	if len(e.changes) == 0 {
		return nil
	}
	return e.save()
}

func (s *Service) RetireMergeTicket(w *write.W, p auth.Principal, boardKey string, number int64) error {
	e, err := openEditor(w, p, boardKey, number)
	if err != nil {
		return err
	}
	if h := e.target.Hold; h.Kind != authz.HoldNone || h.ReviewerID != 0 || e.old.column == Review && e.row.Closed == 0 {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Holder: h.HolderName, Reason: fmt.Sprintf("the merge ticket %s is claimed or in Review; release it before removing the epic's branch", e.ref)})
	}
	if err := e.q.RetireMergeTicket(e.ctx, e.row.ID); err != nil {
		return fmt.Errorf("ticket: retire the merge ticket %s: %w", e.ref, err)
	}
	e.row.IsMergeTicket = 0
	if err := e.q.DeleteMergeBlockers(e.ctx, e.row.ID); err != nil {
		return fmt.Errorf("ticket: remove the automatic blockers of %s: %w", e.ref, err)
	}
	if err := recountBlockers(w, e.row.ID); err != nil {
		return err
	}
	if e.row.Closed == 1 {
		return nil
	}
	return s.saveClose(e, reasonNotNeeded)
}

func (s *Service) InheritBaseBranch(w *write.W, p auth.Principal, boardKey string, epicID int64, branch string) error {
	numbers, err := w.Queries().ListInheritingTickets(w.Context(), nullInt(epicID))
	if err != nil {
		return fmt.Errorf("ticket: list the tickets that inherit the branch of epic %d: %w", epicID, err)
	}
	for _, number := range numbers {
		e, err := openEditor(w, p, boardKey, number)
		if err != nil {
			return err
		}
		e.inheritBaseBranch(branch)
		if len(e.changes) == 0 {
			continue
		}
		if err := e.save(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) OverrideMerge(ctx context.Context, a Actor, id string, o MergeOverride) (Ticket, error) {
	doneItime := s.instanceTime()
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		t, err := load(e.ctx, e.q, e.p.AccountID, e.board.key, e.row.Number)
		if err != nil {
			return err
		}
		if err := o.Confirm(e.w, t); err != nil {
			return err
		}
		if err := s.finishMerge(e, o, doneItime); err != nil {
			return err
		}
		to := string(Done)
		if o.Closed {
			to = FieldClosed
		}
		err = e.w.Activity(write.ActivityEntry{
			BoardID:  e.board.id,
			TicketID: e.row.ID,
			EpicID:   e.row.EpicID.Int64,
			Action:   ActionOverrideMerge,
			NewValue: map[string]any{FieldTo: to, "reason": o.Reason, "unfinished": t.UnfinishedBlockerRefs()},
			Message:  fmt.Sprintf("Finished %s although it was still blocked: %s", e.ref, o.Reason),
		})
		if err != nil {
			return err
		}
		return o.Record(e.w, t)
	})
}

func (s *Service) finishMerge(e *editor, o MergeOverride, doneItime sql.NullInt64) error {
	if o.Closed {
		if err := authz.Can(e.ctx, e.p, authz.CloseTicket, e.target); err != nil {
			return err
		}
		return s.saveClose(e, o.Reason)
	}
	if err := e.checkMove(Done); err != nil {
		return err
	}
	position, err := e.movedRank(Done, nil)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = Done, position
	e.mergeOverride = true
	return s.saveMove(e, doneItime)
}

func (e *editor) checkMergeBlockers() error {
	if e.row.IsMergeTicket == 0 || e.mergeOverride {
		return nil
	}
	blockers, err := e.q.ListTicketBlockers(e.ctx, e.row.ID)
	if err != nil {
		return fmt.Errorf("ticket: list blockers of %s: %w", e.ref, err)
	}
	var numbers []int64
	var refs []string
	for _, b := range blockers {
		if b.Closed == 0 && Column(b.Stage) != Done {
			numbers = append(numbers, b.Number)
			refs = append(refs, Ref(e.board.key, b.Number))
		}
	}
	if len(numbers) == 0 {
		return nil
	}
	return errs.With(errs.ErrBlocked, errs.Details{
		Blockers: numbers,
		Reason:   fmt.Sprintf("the merge ticket %s waits for %s; only a human can finish it before that, with a merge override", e.ref, strings.Join(refs, ", ")),
	})
}

func (e *editor) checkMergeBranches(field string) error {
	if e.row.IsMergeTicket == 0 {
		return nil
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: field, Reason: fmt.Sprintf("the branches of the merge ticket %s follow its epic; change the epic's branch instead", e.ref)})
}

func (e *editor) inheritBaseBranch(branch string) {
	switch {
	case e.old.baseBranchSource == sourceManual:
	case branch != "":
		e.setBaseBranch(branch, sourceEpic)
	case e.old.baseBranchSource == sourceEpic:
		e.setBaseBranch(e.board.defaultBranch, sourceBoard)
	}
}

func (e *editor) setBaseBranch(branch, source string) {
	if branch == e.old.baseBranch && source == e.old.baseBranchSource {
		return
	}
	e.next.baseBranch, e.next.baseBranchSource = branch, source
	e.change(FieldBaseBranch,
		BaseBranchValue{Branch: e.old.baseBranch, Source: e.old.baseBranchSource},
		BaseBranchValue{Branch: branch, Source: source},
		fmt.Sprintf("Set the base branch of %s to %s", e.ref, branch))
}

func checkJoinMerge(e *editor, epic boardEpic) error {
	if epic.mergeID == 0 {
		return nil
	}
	cycle, err := e.q.DependsOn(e.ctx, db.DependsOnParams{TicketID: e.row.ID, UpstreamID: epic.mergeID})
	if err != nil {
		return fmt.Errorf("ticket: check %s for a dependency cycle: %w", e.ref, err)
	}
	if cycle == 0 {
		return nil
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Reason: fmt.Sprintf("%s is blocked by %s, the merge ticket of %s, directly or through other tickets, so it cannot join that epic", e.ref, Ref(e.board.key, epic.mergeNumber), epic.ref)})
}

func joinMerge(w *write.W, p auth.Principal, b ticketBoard, epic boardEpic, ticketID int64, ref string) error {
	if epic.mergeID == 0 {
		return nil
	}
	err := w.Queries().UpsertMergeBlocker(w.Context(), db.UpsertMergeBlockerParams{
		TicketID:  epic.mergeID,
		BlockerID: ticketID,
		BoardID:   b.id,
		CreatedAt: w.Now().UnixMilli(),
		CreatedBy: nullInt(p.AccountID),
	})
	if err != nil {
		return fmt.Errorf("ticket: block the merge ticket of %s by %s: %w", epic.ref, ref, err)
	}
	e, err := openLinked(w, p, b.key, epic.mergeNumber)
	if err != nil {
		return err
	}
	return e.recordDependency(nil, ref, fmt.Sprintf("Marked %s as blocked by %s, which joined %s", e.ref, ref, epic.ref))
}

func leaveMerge(w *write.W, p auth.Principal, b ticketBoard, epic boardEpic, ticketID int64, ref string) error {
	if epic.mergeID == 0 {
		return nil
	}
	if err := w.Queries().DeleteDependency(w.Context(), db.DeleteDependencyParams{TicketID: epic.mergeID, BlockerID: ticketID}); err != nil {
		return fmt.Errorf("ticket: unblock the merge ticket of %s from %s: %w", epic.ref, ref, err)
	}
	e, err := openLinked(w, p, b.key, epic.mergeNumber)
	if err != nil {
		return err
	}
	return e.recordDependency(ref, nil, fmt.Sprintf("Removed the blocker %s from %s: it left %s", ref, e.ref, epic.ref))
}

func (e *editor) closeMergedEpic() error {
	if e.row.IsMergeTicket == 0 || !e.row.EpicID.Valid {
		return nil
	}
	id := e.row.EpicID.Int64
	epic, err := e.q.GetEpicState(e.ctx, id)
	if err != nil {
		return fmt.Errorf("ticket: read the epic of %s: %w", e.ref, err)
	}
	if epic.State == epicStateClosed {
		return nil
	}
	ref := EpicRef(e.board.key, epic.Number)
	now, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	affected, err := e.q.CloseEpic(e.ctx, db.CloseEpicParams{ClosedAt: nullInt(now), ClosedBy: by, UpdatedAt: now, UpdatedBy: by, ID: id})
	if err != nil {
		return fmt.Errorf("ticket: close %s: %w", ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, ref)
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		EpicID:   id,
		Action:   ActionCloseEpic,
		Field:    fieldEpicState,
		OldValue: epic.State,
		NewValue: epicStateClosed,
		Message:  fmt.Sprintf("Closed epic %s: its merge ticket %s was closed", ref, e.ref),
	})
	if err != nil {
		return err
	}
	return e.w.Event(e.board.id, write.EntityEpic, id, map[string]any{"id": ref, "revision": epic.Revision + 1, fieldEpicState: epicStateClosed})
}
