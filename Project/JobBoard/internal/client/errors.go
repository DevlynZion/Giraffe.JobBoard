package client

import (
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type Details struct {
	Holder            string    `json:"holder,omitempty"`
	Since             time.Time `json:"since,omitzero"`
	Blockers          []int64   `json:"blockers,omitempty"`
	RetryAfterSeconds int64     `json:"retry_after_seconds,omitempty"`
	RetryAfterMS      int64     `json:"retry_after_ms,omitempty"`
	Field             string    `json:"field,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	Warning           string    `json:"warning,omitempty"`
	StepUpID          string    `json:"step_up_id,omitempty"`
	URL               string    `json:"url,omitempty"`
	Revision          int64     `json:"revision,omitempty"`
	EndReason         string    `json:"end_reason,omitempty"`
	FallbackIntervalS int64     `json:"fallback_interval_s,omitempty"`
}

type Error struct {
	Code       contract.Code
	Message    string
	Status     int
	Details    Details
	RequestKey string
	AnswerLost bool
	Err        error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error {
	return e.Err
}

func (e *Error) ConnectionLost() bool {
	switch e.Status {
	case 0:
		return e.Code == contract.ConnectionError
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}
	return e.Status >= http.StatusInternalServerError
}

func (e *Error) ContractCode() contract.Code {
	return e.Code
}

func connectionError(message string, err error) *Error {
	return &Error{Code: contract.ConnectionError, Message: message, Err: err}
}

func outcomeUnknown(key string, err error) *Error {
	return &Error{
		Code:       contract.OutcomeUnknown,
		Message:    "outcome unknown: the request was sent but no usable response came back, so the change may or may not have been made; retry with the same request key",
		RequestKey: key,
		Err:        err,
	}
}

func leavesOutcomeOpen(code contract.Code) bool {
	switch code {
	case contract.ConnectionError, contract.RateLimited, contract.Maintenance, contract.ClientTooOld,
		contract.IdentityNotResolved, contract.AccountDisabled, contract.SchemaTooNew, contract.Internal:
		return true
	default:
		_, known := contract.Lookup(code)
		return !known
	}
}
