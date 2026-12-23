package client

import (
	"context"
	"net/http"
	"time"
)

const (
	StepUpPending  = "pending"
	StepUpApproved = "approved"
	StepUpRejected = "rejected"
	StepUpUsed     = "used"
	StepUpExpired  = "expired"

	stepUpWait = time.Minute
)

type StepUp struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func WithStepUp(id string) WriteOption {
	return func(c *call) {
		c.stepUp = id
	}
}

func (c *Client) StepUp(ctx context.Context, id string) (StepUp, error) {
	path, err := apiPath("step-ups", id)
	if err != nil {
		return StepUp{}, err
	}
	var out struct {
		Data StepUp `json:"data"`
	}
	err = c.do(ctx, call{method: http.MethodGet, path: path, timeout: c.timeout + stepUpWait}, envelopeInto(&out))
	return out.Data, err
}
