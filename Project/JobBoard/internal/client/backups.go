package client

import (
	"context"
	"net/http"
	"time"
)

const backupTimeout = 11 * time.Minute

type Backup struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	Path       string    `json:"path"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
	SizeBytes  int64     `json:"size_bytes,omitempty"`
	Epoch      int64     `json:"epoch"`
}

func (c *Client) CreateBackup(ctx context.Context, opts ...WriteOption) (Acted[Backup], error) {
	return write[Backup](ctx, c, http.MethodPost, nil, backupTimeout, opts, "backups")
}
