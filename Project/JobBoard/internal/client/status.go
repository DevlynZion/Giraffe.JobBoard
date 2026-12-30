package client

import (
	"context"
	"time"
)

type InstanceStatus struct {
	Name             string    `json:"name"`
	Profile          string    `json:"profile"`
	Maintenance      bool      `json:"maintenance"`
	GitHubConfigured bool      `json:"github_configured"`
	RestoredAt       time.Time `json:"restored_at,omitzero"`
}

func (c *Client) InstanceStatus(ctx context.Context) (InstanceStatus, error) {
	return get[InstanceStatus](ctx, c, nil, "instance")
}
