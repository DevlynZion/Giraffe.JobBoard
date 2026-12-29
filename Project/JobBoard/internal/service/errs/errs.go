package errs

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type Error struct {
	code    contract.Code
	message string
}

func New(code contract.Code, message string) *Error {
	return &Error{code: code, message: message}
}

func (e *Error) Error() string {
	return e.message
}

func (e *Error) ContractCode() contract.Code {
	return e.code
}

var (
	ErrNotFound            = New(contract.NotFound, "not found")
	ErrAlreadyClaimed      = New(contract.AlreadyClaimed, "already claimed")
	ErrBlocked             = New(contract.Blocked, "blocked by open dependencies")
	ErrConflict            = New(contract.Conflict, "conflict")
	ErrNoWork              = New(contract.NoWork, "no work available")
	ErrNotEnrolled         = New(contract.NotEnrolled, "agent not enrolled")
	ErrIdentityNotResolved = New(contract.IdentityNotResolved, "identity not resolved")
	ErrRateLimited         = New(contract.RateLimited, "rate limited")
	ErrForbidden           = New(contract.Forbidden, "forbidden")
	ErrInvalidInput        = New(contract.InvalidInput, "invalid input")
	ErrTooLarge            = New(contract.TooLarge, "too large")
	ErrPossibleSecret      = New(contract.PossibleSecret, "possible secret in text")
	ErrTakenOver           = New(contract.TakenOver, "claim taken over")
	ErrStale               = New(contract.Stale, "claim stale")
	ErrAtRisk              = New(contract.AtRisk, "claim at risk")
	ErrAccountDisabled     = New(contract.AccountDisabled, "account disabled")
	ErrStepUpRequired      = New(contract.StepUpRequired, "step-up confirmation required")
	ErrMaintenance         = New(contract.Maintenance, "instance in maintenance mode")
	ErrClientTooOld        = New(contract.ClientTooOld, "client too old")
	ErrSchemaTooNew        = New(contract.SchemaTooNew, "database schema newer than this binary")
	ErrReviewNotEnabled    = New(contract.ReviewNotEnabled, "review not enabled on this board")
	ErrClaimLimit          = New(contract.ClaimLimit, "claim limit reached")
	ErrInternal            = New(contract.Internal, "internal error")
	ErrGitHubUnavailable   = New(contract.GitHubUnavailable, "GitHub unavailable")
)

type Details struct {
	Holder     string
	Since      time.Time
	Blockers   []int64
	RetryAfter time.Duration
	Field      string
	Reason     string
	Warning    string
	StepUpID   string
	URL        string
	Revision   int64
	EndReason  string

	FallbackInterval time.Duration
}

type DetailedError struct {
	err     *Error
	details Details
}

func With(err *Error, details Details) error {
	return &DetailedError{err: err, details: details}
}

func (e *DetailedError) Error() string {
	var parts []string
	if e.details.Field != "" {
		parts = append(parts, "field "+e.details.Field)
	}
	if e.details.Holder != "" {
		parts = append(parts, "held by "+e.details.Holder)
	}
	if !e.details.Since.IsZero() {
		parts = append(parts, "since "+e.details.Since.UTC().Format(time.RFC3339))
	}
	if len(e.details.Blockers) > 0 {
		ids := make([]string, len(e.details.Blockers))
		for i, id := range e.details.Blockers {
			ids[i] = fmt.Sprintf("#%d", id)
		}
		parts = append(parts, "blockers "+strings.Join(ids, ", "))
	}
	if e.details.RetryAfter > 0 {
		parts = append(parts, "retry after "+e.details.RetryAfter.String())
	}
	if e.details.Reason != "" {
		parts = append(parts, e.details.Reason)
	}
	if e.details.Warning != "" {
		parts = append(parts, e.details.Warning)
	}
	if len(parts) == 0 {
		return e.err.Error()
	}
	return e.err.Error() + ": " + strings.Join(parts, "; ")
}

func (e *DetailedError) Unwrap() error {
	return e.err
}

func (e *DetailedError) Details() Details {
	return e.details
}

func DetailsOf(err error) (Details, bool) {
	var detailed *DetailedError
	if errors.As(err, &detailed) {
		return detailed.details, true
	}
	return Details{}, false
}
