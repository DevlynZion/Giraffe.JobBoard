package output

import (
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

type failure struct {
	Contract string      `json:"contract"`
	OK       bool        `json:"ok"`
	ActedAs  string      `json:"acted_as,omitempty"`
	Data     any         `json:"data,omitempty"`
	Error    failureBody `json:"error"`
}

type failureBody struct {
	Code    contract.Code  `json:"code"`
	Message string         `json:"message"`
	Details failureDetails `json:"details"`
}

type failureDetails struct {
	client.Details
	RequestKey string `json:"request_key,omitempty"`
}

func CodeOf(err error) contract.Code {
	var coded contract.Coded
	if errors.As(err, &coded) {
		return coded.ContractCode()
	}
	return contract.Unexpected
}

func (p *Printer) Failure(err error) int {
	code := CodeOf(err)
	var shown reported
	if errors.As(err, &shown) {
		return code.ExitCode()
	}
	details := detailsOf(err)
	if p.JSON {
		_ = p.writeJSON(failure{
			Contract: contract.ContractVersion,
			Error:    failureBody{Code: code, Message: err.Error(), Details: details},
		})
		return code.ExitCode()
	}
	text := line(err.Error())
	if code == contract.Unexpected {
		text = block(err.Error())
	}
	if code == contract.OutcomeUnknown && details.RequestKey != "" {
		text += " (request key " + line(details.RequestKey) + ")"
	}
	_, _ = fmt.Fprintf(p.stderr, "error: %s\n", text)
	if seconds := details.FallbackIntervalS; seconds > 0 {
		_, _ = fmt.Fprintf(p.stderr, "fallback: ask GitHub yourself, for example with \"gh pr view <url> --json state,reviewDecision,statusCheckRollup\", and leave at least %d seconds between two requests\n", seconds)
	}
	return code.ExitCode()
}

func detailsOf(err error) failureDetails {
	var remote *client.Error
	if errors.As(err, &remote) {
		return failureDetails{Details: remote.Details, RequestKey: remote.RequestKey}
	}
	local, ok := errs.DetailsOf(err)
	if !ok {
		return failureDetails{}
	}
	return failureDetails{Details: client.Details{
		Holder:            local.Holder,
		Since:             local.Since,
		Blockers:          local.Blockers,
		RetryAfterSeconds: int64((local.RetryAfter + time.Second - 1) / time.Second),
		RetryAfterMS:      local.RetryAfter.Milliseconds(),
		Field:             local.Field,
		Reason:            local.Reason,
		Warning:           local.Warning,
		StepUpID:          local.StepUpID,
		URL:               local.URL,
		Revision:          local.Revision,
		EndReason:         local.EndReason,
		FallbackIntervalS: int64(local.FallbackInterval / time.Second),
	}}
}
