package ticket

import (
	"context"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type PullRequestStatus struct {
	PullRequest
	State          string
	Draft          bool
	ReviewDecision string
	Checks         string
	SyncedAt       time.Time
}

func pullRequestsOf(ctx context.Context, q *store.Queries, ticketIDs []int64) (map[int64][]PullRequestStatus, error) {
	rows, err := q.ListPullRequestsOfTickets(ctx, ticketIDs)
	if err != nil {
		return nil, fmt.Errorf("ticket: list pull requests: %w", err)
	}
	out := map[int64][]PullRequestStatus{}
	for _, row := range rows {
		link := newLink(row.ID, LinkPR, row.Value)
		if link.PullRequest == nil {
			continue
		}
		status := PullRequestStatus{PullRequest: *link.PullRequest}
		if row.SyncedAt.Valid {
			status.State = row.State.String
			status.Draft = row.Draft.Int64 == 1
			status.ReviewDecision = row.ReviewDecision.String
			status.Checks = row.ChecksStatus.String
			status.SyncedAt = time.UnixMilli(row.SyncedAt.Int64).UTC()
		}
		out[row.TicketID] = append(out[row.TicketID], status)
	}
	return out, nil
}
