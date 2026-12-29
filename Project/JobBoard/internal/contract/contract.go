package contract

import (
	"errors"
	"net/http"
)

const ContractVersion = "1"

const ExitUnexpected = 1

const UnexpectedDescription = "An unexpected error in the CLI itself or a usage error (bad flags or arguments)."

type Code string

const (
	OK                  Code = "ok"
	NotFound            Code = "not_found"
	AlreadyClaimed      Code = "already_claimed"
	Blocked             Code = "blocked"
	Conflict            Code = "conflict"
	NoWork              Code = "no_work"
	NotEnrolled         Code = "not_enrolled"
	IdentityNotResolved Code = "identity_not_resolved"
	RateLimited         Code = "rate_limited"
	ConnectionError     Code = "connection_error"
	OutcomeUnknown      Code = "outcome_unknown"
	Forbidden           Code = "forbidden"
	InvalidInput        Code = "invalid_input"
	TooLarge            Code = "too_large"
	PossibleSecret      Code = "possible_secret"
	TakenOver           Code = "taken_over"
	Stale               Code = "stale"
	AtRisk              Code = "at_risk"
	AccountDisabled     Code = "account_disabled"
	StepUpRequired      Code = "step_up_required"
	Maintenance         Code = "maintenance"
	ClientTooOld        Code = "client_too_old"
	SchemaTooNew        Code = "schema_too_new"
	ReviewNotEnabled    Code = "review_not_enabled"
	ClaimLimit          Code = "claim_limit"
	Internal            Code = "internal"
	SetupProblem        Code = "setup_problem"
	GitHubUnavailable   Code = "github_unavailable"
	Unexpected          Code = "unexpected"
)

type Source string

const (
	SourceServer Source = "server"
	SourceClient Source = "client"
)

type Entry struct {
	Code        Code
	HTTPStatus  int
	ExitCode    int
	Source      Source
	Description string
}

var table = []Entry{
	{OK, http.StatusOK, 0, SourceServer, "The command succeeded."},
	{NotFound, http.StatusNotFound, 2, SourceServer, "The board, ticket, epic, account or other object does not exist or is not visible to the caller."},
	{AlreadyClaimed, http.StatusConflict, 3, SourceServer, "The ticket is already claimed, by another account or by the caller; details name the holder and since when."},
	{Blocked, http.StatusConflict, 4, SourceServer, "The ticket has open dependencies; details list the blockers."},
	{Conflict, http.StatusConflict, 5, SourceServer, "The object changed since it was read, or the request clashes with its current state."},
	{NoWork, http.StatusNotFound, 6, SourceServer, "claim-next or review-next found no ticket the caller may take."},
	{NotEnrolled, http.StatusForbidden, 7, SourceServer, "The agent is not enrolled on this instance."},
	{IdentityNotResolved, http.StatusUnauthorized, 8, SourceServer, "The caller's identity could not be resolved; identity fails closed."},
	{RateLimited, http.StatusTooManyRequests, 9, SourceServer, "Too many requests; details give the retry-after time."},
	{ConnectionError, http.StatusServiceUnavailable, 10, SourceClient, "The client could not reach the instance; the request was not sent."},
	{OutcomeUnknown, http.StatusGatewayTimeout, 11, SourceClient, "The request was sent but the response was lost; retry with the same request key."},
	{Forbidden, http.StatusForbidden, 12, SourceServer, "The caller lacks the permission for this action."},
	{InvalidInput, http.StatusBadRequest, 13, SourceServer, "The request or one of its fields is invalid."},
	{TooLarge, http.StatusRequestEntityTooLarge, 14, SourceServer, "The request or a field exceeds its size limit."},
	{PossibleSecret, http.StatusUnprocessableEntity, 15, SourceServer, "The text looks like it contains a secret and was refused."},
	{TakenOver, http.StatusConflict, 16, SourceServer, "The caller's claim was taken over by another account; stop work on the ticket."},
	{Stale, http.StatusConflict, 17, SourceServer, "The caller's claim went stale; stop work on the ticket."},
	{AtRisk, http.StatusConflict, 18, SourceServer, "The caller's claim is at risk of going stale; stop work on the ticket."},
	{AccountDisabled, http.StatusForbidden, 19, SourceServer, "The caller's account is disabled."},
	{StepUpRequired, http.StatusForbidden, 20, SourceServer, "The action needs step-up confirmation by a human."},
	{Maintenance, http.StatusServiceUnavailable, 21, SourceServer, "The instance is in maintenance mode; writes are refused."},
	{ClientTooOld, http.StatusUpgradeRequired, 22, SourceServer, "The client is older than the instance accepts; upgrade the client."},
	{SchemaTooNew, http.StatusServiceUnavailable, 23, SourceServer, "The database schema is newer than this binary understands; upgrade the instance."},
	{ReviewNotEnabled, http.StatusConflict, 24, SourceServer, "Reviews are not enabled on this board."},
	{ClaimLimit, http.StatusConflict, 25, SourceServer, "The agent already holds the board's maximum number of active claims."},
	{Internal, http.StatusInternalServerError, 26, SourceServer, "An unexpected error on the instance."},
	{SetupProblem, http.StatusConflict, 27, SourceClient, "jobboard doctor found something that is broken or needs attention; the checks say what."},
	{GitHubUnavailable, http.StatusBadGateway, 28, SourceServer, "GitHub did not answer, refused the instance's GitHub App or limits its calls; details say why and, when known, when to try again. A wait for pull requests also gets it when the GitHub gateway is off; its details say how often to ask GitHub directly."},
}

func Table() []Entry {
	out := make([]Entry, len(table))
	copy(out, table)
	return out
}

func Lookup(c Code) (Entry, bool) {
	for _, e := range table {
		if e.Code == c {
			return e, true
		}
	}
	return Entry{}, false
}

func (c Code) HTTPStatus() int {
	if e, ok := Lookup(c); ok {
		return e.HTTPStatus
	}
	return http.StatusInternalServerError
}

func (c Code) ExitCode() int {
	if e, ok := Lookup(c); ok {
		return e.ExitCode
	}
	return ExitUnexpected
}

type Coded interface {
	ContractCode() Code
}

func CodeOf(err error) Code {
	if err == nil {
		return OK
	}
	var coded Coded
	if errors.As(err, &coded) {
		if _, ok := Lookup(coded.ContractCode()); ok {
			return coded.ContractCode()
		}
	}
	return Internal
}
