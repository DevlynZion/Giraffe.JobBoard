package epic

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	FieldBranch      = "branch"
	FieldBaseBranch  = "base_branch"
	fieldMergeTicket = "merge_ticket"
)

type MergeState string

const (
	MergeWaiting MergeState = "waiting"
	MergeReady   MergeState = "ready"
	MergeRunning MergeState = "merging"
	MergeDone    MergeState = "merged"
)

type MergeTicket struct {
	ID         int64
	Ref        string
	Number     int64
	State      MergeState
	WaitingFor int64
}

func mergeTicket(row db.GetMemberEpicRow) *MergeTicket {
	if !row.MergeNumber.Valid {
		return nil
	}
	m := MergeTicket{ID: row.MergeID.Int64, Ref: ticket.Ref(row.BoardKey, row.MergeNumber.Int64), Number: row.MergeNumber.Int64}
	switch column := ticket.Column(row.MergeStage.String); {
	case row.MergeClosed.Int64 == 1 || column == ticket.Done:
		m.State = MergeDone
	case column == ticket.InProgress || column == ticket.Review:
		m.State = MergeRunning
	case row.MergeBlockers.Int64 > 0:
		m.State, m.WaitingFor = MergeWaiting, row.MergeBlockers.Int64
	default:
		m.State = MergeReady
	}
	return &m
}

func (s *Service) SetBranch(ctx context.Context, a ticket.Actor, id string, branch, baseBranch *string) (Epic, error) {
	branch, baseBranch, err := branchInput(branch, baseBranch)
	if err != nil {
		return Epic{}, err
	}
	if branch == nil {
		return s.change(ctx, a, id, authz.SetEpicBranch, func(w *write.W, e Epic) error {
			return s.removeBranch(w, a.Principal, e)
		})
	}
	current, err := s.Show(ctx, a.Principal.AccountID, id)
	if err != nil {
		return Epic{}, err
	}
	if err := can(ctx, a.Principal, authz.SetEpicBranch); err != nil {
		return Epic{}, err
	}
	var out Epic
	err = s.tickets.WithNumber(ctx, a.Principal.AccountID, current.BoardKey, func(mark int64) error {
		var err error
		out, err = s.change(ctx, a, id, authz.SetEpicBranch, func(w *write.W, e Epic) error {
			next := e
			next.Branch = *branch
			if baseBranch != nil {
				next.BaseBranch = *baseBranch
			}
			return s.setBranch(w, a.Principal, e, next, mark)
		})
		return err
	})
	return out, err
}

func branchInput(branch, baseBranch *string) (newBranch, newBase *string, err error) {
	for _, in := range []struct {
		field string
		value *string
		out   **string
	}{{FieldBranch, branch, &newBranch}, {FieldBaseBranch, baseBranch, &newBase}} {
		if in.value == nil {
			continue
		}
		name := strings.TrimSpace(*in.value)
		if err := validate.BranchName(in.field, name); err != nil {
			return nil, nil, err
		}
		*in.out = &name
	}
	if newBranch == nil && newBase != nil {
		return nil, nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBaseBranch, Reason: "a base branch needs an epic branch; without one the tickets merge into the board's default branch"})
	}
	return newBranch, newBase, nil
}

func (s *Service) setBranch(w *write.W, p auth.Principal, e, next Epic, mark int64) error {
	if e.State == Closed {
		return branchOfClosed(e)
	}
	if next.Branch == next.BaseBranch {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBranch, Reason: fmt.Sprintf("the epic branch and its base branch are both %s; they must differ", next.Branch)})
	}
	if next.Branch == e.Branch && next.BaseBranch == e.BaseBranch && e.MergeTicket != nil {
		return nil
	}
	if err := s.tickets.InheritBaseBranch(w, p, e.BoardKey, e.ID, next.Branch); err != nil {
		return err
	}
	if e.MergeTicket != nil {
		if err := s.tickets.UpdateMergeTicket(w, p, e.MergeTicket.Number, mergeOf(e), mergeOf(next)); err != nil {
			return err
		}
		return saveBranch(w, e, next)
	}
	mergeID, ref, err := s.tickets.CreateMergeTicket(w, p, mergeOf(next), mark)
	if err != nil {
		return err
	}
	next.MergeTicket = &MergeTicket{ID: mergeID, Ref: ref}
	return saveBranch(w, e, next)
}

func (s *Service) removeBranch(w *write.W, p auth.Principal, e Epic) error {
	if e.Branch == "" {
		return nil
	}
	if e.State == Closed {
		return branchOfClosed(e)
	}
	if e.MergeTicket != nil {
		if err := s.tickets.RetireMergeTicket(w, p, e.BoardKey, e.MergeTicket.Number); err != nil {
			return err
		}
	}
	if err := s.tickets.InheritBaseBranch(w, p, e.BoardKey, e.ID, ""); err != nil {
		return err
	}
	next := e
	next.Branch, next.BaseBranch, next.MergeTicket = "", "", nil
	return saveBranch(w, e, next)
}

func mergeOf(e Epic) ticket.MergeTicket {
	return ticket.MergeTicket{EpicID: e.ID, EpicRef: e.Ref, BoardKey: e.BoardKey, Branch: e.Branch, BaseBranch: e.BaseBranch}
}

func branchOfClosed(e Epic) error {
	return stateConflict(e.Ref + " is closed; reopen it before changing its branch")
}

func saveBranch(w *write.W, e, next Epic) error {
	var mergeID int64
	change := map[string]any{fieldMergeTicket: nil}
	if next.MergeTicket != nil {
		mergeID, change[fieldMergeTicket] = next.MergeTicket.ID, next.MergeTicket.Ref
	}
	affected, err := w.Queries().SetEpicBranch(w.Context(), db.SetEpicBranchParams{
		Branch:        sql.NullString{String: next.Branch, Valid: next.Branch != ""},
		BaseBranch:    sql.NullString{String: next.BaseBranch, Valid: next.BaseBranch != ""},
		MergeTicketID: nullInt(mergeID),
		UpdatedAt:     w.Now().UnixMilli(),
		UpdatedBy:     nullInt(w.Meta().ActorID),
		ID:            e.ID,
		Revision:      e.Revision,
	})
	if err := oneRow(e, affected, err); err != nil {
		return err
	}
	var entries []write.ActivityEntry
	if next.Branch != e.Branch {
		message := fmt.Sprintf("Set the branch of %s to %s", e.Ref, next.Branch)
		if next.Branch == "" {
			message = "Removed the branch of " + e.Ref
		}
		entries = append(entries, write.ActivityEntry{Field: FieldBranch, OldValue: optional(e.Branch), NewValue: optional(next.Branch), Message: message})
	}
	if next.Branch != "" && next.BaseBranch != e.BaseBranch {
		entries = append(entries, write.ActivityEntry{
			Field: FieldBaseBranch, OldValue: e.BaseBranch, NewValue: next.BaseBranch,
			Message: fmt.Sprintf("Set the base branch of %s to %s", e.Ref, next.BaseBranch),
		})
	}
	return recordEdit(w, e, entries, change)
}

func optional(s string) any {
	if s == "" {
		return nil
	}
	return s
}
