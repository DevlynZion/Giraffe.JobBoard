package ticket

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (e *editor) checkTakenOver() error {
	h := e.target.Hold
	if e.p.Kind != auth.KindAgent || h.Kind != authz.HoldClaim || h.HolderID == e.p.AccountID || h.ReviewerID == e.p.AccountID {
		return nil
	}
	by, err := e.q.GetTakeoverFrom(e.ctx, db.GetTakeoverFromParams{TicketID: e.row.ID, AccountID: e.p.AccountID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ticket: read the takeover of %s: %w", e.ref, err)
	}
	return errs.With(errs.ErrTakenOver, errs.Details{
		Holder:    by.Name,
		Since:     millis(by.ClaimedAt),
		EndReason: string(contract.TakenOver),
		Reason:    fmt.Sprintf("%s was taken over from %s; stop work on it", e.ref, e.p.Name),
	})
}
