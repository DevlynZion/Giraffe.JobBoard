package validate

import (
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func invalid(field, reason string) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: reason})
}

func tooLarge(field string, limit int, unit string) error {
	return errs.With(errs.ErrTooLarge, errs.Details{Field: field, Reason: fmt.Sprintf("must be at most %d %s", limit, unit)})
}
