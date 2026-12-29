package ticket

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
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

type LinkedRepository struct {
	GitHubID int64
	Owner    string
	Name     string
}

func NewLinkedRepository(id sql.NullInt64, owner, name sql.NullString) LinkedRepository {
	return LinkedRepository{GitHubID: id.Int64, Owner: owner.String, Name: name.String}
}

func (r LinkedRepository) PullRequestURL(number int64) string {
	return r.PullRequestPrefix() + strconv.FormatInt(number, 10)
}

func (r LinkedRepository) PullRequestPrefix() string {
	return "https://github.com/" + r.Owner + "/" + r.Name + "/pull/"
}

func (r LinkedRepository) Has(p PullRequest) bool {
	return r.GitHubID != 0 && strings.EqualFold(p.Owner, r.Owner) && strings.EqualFold(p.Repo, r.Name)
}

func AttachPullRequest(ctx context.Context, q *store.Queries, r LinkedRepository, value string) (sql.NullInt64, error) {
	link := newLink(0, LinkPR, value)
	if link.PullRequest == nil || !r.Has(*link.PullRequest) {
		return sql.NullInt64{}, nil
	}
	number := link.PullRequest.Number
	id, err := q.AttachPullRequest(ctx, db.AttachPullRequestParams{RepoGithubID: r.GitHubID, Number: number, Url: r.PullRequestURL(number)})
	if err != nil {
		return sql.NullInt64{}, fmt.Errorf("ticket: attach pull request %d of %s/%s: %w", number, r.Owner, r.Name, err)
	}
	return nullInt(id), nil
}

func (e *editor) pullRequestOf(link NewLink) (sql.NullInt64, error) {
	if link.Kind != LinkPR {
		return sql.NullInt64{}, nil
	}
	b, err := e.q.GetBoardByID(e.ctx, e.board.id)
	if err != nil {
		return sql.NullInt64{}, fmt.Errorf("ticket: read the repository of board %s: %w", e.board.key, err)
	}
	return AttachPullRequest(e.ctx, e.q, NewLinkedRepository(b.RepoGithubID, b.RepoOwner, b.RepoName), link.Value)
}

func ParsePullRequest(value string) (PullRequest, bool) {
	link := newLink(0, LinkPR, value)
	if link.PullRequest == nil {
		return PullRequest{}, false
	}
	return *link.PullRequest, true
}
