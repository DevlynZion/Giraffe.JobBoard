package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

type Health struct {
	Status  string   `json:"status"`
	Reasons []string `json:"reasons,omitempty"`
}

func (c *Client) Health(ctx context.Context) (Health, error) {
	var out Health
	err := c.do(ctx, call{method: http.MethodGet, path: "/healthz", public: true}, func(raw []byte) error {
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		if out.Status == "" {
			return errors.New("the response has no status")
		}
		return nil
	})
	return out, err
}
