package account

import (
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func CheckDisplayName(name string) error {
	return checkText("display_name", name, MaxDisplayNameRunes)
}

func CheckReason(reason string) error {
	return checkText("reason", reason, MaxReasonRunes)
}

func SettleImported(w *write.W, id int64, known store.AccountState) error {
	row, err := w.Queries().GetAccount(w.Context(), id)
	if err != nil {
		return fmt.Errorf("account: read an imported account: %w", err)
	}
	target := fromRow(row)
	if !target.Disabled() && known.State == store.AccountDisabled {
		return disableIn(w, target, known.Reason, known.ChangedAt)
	}
	if target.Disabled() && target.Kind == auth.KindAgent {
		return clearAssignments(w, target)
	}
	return nil
}
