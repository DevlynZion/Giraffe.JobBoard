package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	MaxPullRequests = 100

	graphQLNotFound = "NOT_FOUND"

	pullRequestFields = `fragment status on PullRequest{number state isDraft reviewDecision headRefName baseRefName isCrossRepository updatedAt commits(last:1){nodes{commit{statusCheckRollup{state}}}}}`
)

var (
	ErrNoRepository    = errors.New("github: no such repository")
	ErrOtherRepository = errors.New("github: the name belongs to another repository")
	ErrNoPullRequest   = errors.New("github: no such pull request")
)

var (
	pullRequestStates = map[string]string{"OPEN": "open", "CLOSED": "closed", "MERGED": "merged"}
	checkStates       = map[string]string{"SUCCESS": "success", "PENDING": "pending", "EXPECTED": "pending", "FAILURE": "failure", "ERROR": "failure"}
)

type PullRequest struct {
	Number         int64
	State          string
	Draft          bool
	ReviewDecision string
	Checks         string
	HeadRef        string
	BaseRef        string
	FromFork       bool
	UpdatedAt      time.Time
}

type PullRequestAnswer struct {
	PullRequest
	Err error
}

type pullRequestNode struct {
	Number            int64     `json:"number"`
	State             string    `json:"state"`
	IsDraft           bool      `json:"isDraft"`
	ReviewDecision    string    `json:"reviewDecision"`
	HeadRefName       string    `json:"headRefName"`
	BaseRefName       string    `json:"baseRefName"`
	IsCrossRepository bool      `json:"isCrossRepository"`
	UpdatedAt         time.Time `json:"updatedAt"`
	Commits           struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (c *Client) PullRequests(ctx context.Context, repositoryID int64, owner, name string, numbers []int64) ([]PullRequestAnswer, error) {
	if len(numbers) > MaxPullRequests {
		return nil, fmt.Errorf("github: %d pull requests in one query, at most %d", len(numbers), MaxPullRequests)
	}
	answers := make([]PullRequestAnswer, len(numbers))
	aliases := map[string]int{}
	var fields strings.Builder
	for i, number := range numbers {
		answers[i].Number = number
		if number < 1 || number > math.MaxInt32 {
			answers[i].Err = ErrNoPullRequest
			continue
		}
		alias := fmt.Sprintf("p%d", i)
		aliases[alias] = i
		fmt.Fprintf(&fields, " %s:pullRequest(number:%d){...status}", alias, number)
	}
	if len(aliases) == 0 {
		return answers, nil
	}
	query := "query($owner:String!,$name:String!){repository(owner:$owner,name:$name){databaseId" + fields.String() + "}} " + pullRequestFields
	var data struct {
		Repository map[string]json.RawMessage `json:"repository"`
	}
	err := c.GraphQL(ctx, query, map[string]any{"owner": owner, "name": name}, &data)
	var failed GraphQLErrors
	if err != nil && !errors.As(err, &failed) {
		return nil, err
	}
	for _, one := range failed {
		i, known := aliases[one.alias()]
		switch {
		case known && one.Type == graphQLNotFound && len(one.Path) == 2:
			answers[i].Err = ErrNoPullRequest
		case known:
			answers[i].Err = GraphQLErrors{one}
		case one.Type == graphQLNotFound && data.Repository == nil:
			return nil, ErrNoRepository
		default:
			return nil, failed
		}
	}
	var id int64
	if err := json.Unmarshal(data.Repository["databaseId"], &id); err != nil || id <= 0 {
		return nil, fmt.Errorf("%w: it does not describe a repository", ErrBadAnswer)
	}
	if id != repositoryID {
		return nil, ErrOtherRepository
	}
	for alias, i := range aliases {
		if answers[i].Err == nil {
			answers[i] = readPullRequest(data.Repository[alias], numbers[i])
		}
	}
	return answers, nil
}

func readPullRequest(raw json.RawMessage, number int64) PullRequestAnswer {
	answer := PullRequestAnswer{PullRequest: PullRequest{Number: number}}
	bad := func(what string) PullRequestAnswer {
		answer.Err = fmt.Errorf("%w: pull request %d has %s", ErrBadAnswer, number, what)
		return answer
	}
	var node pullRequestNode
	if err := json.Unmarshal(raw, &node); err != nil || node.Number != number {
		return bad("no usable status")
	}
	state, ok := pullRequestStates[node.State]
	if !ok {
		return bad("an unknown state")
	}
	checks := "none"
	if commits := node.Commits.Nodes; len(commits) > 0 && commits[0].Commit.StatusCheckRollup != nil {
		if checks, ok = checkStates[commits[0].Commit.StatusCheckRollup.State]; !ok {
			return bad("an unknown check status")
		}
	}
	answer.PullRequest = PullRequest{
		Number:         number,
		State:          state,
		Draft:          node.IsDraft,
		ReviewDecision: strings.ToLower(node.ReviewDecision),
		Checks:         checks,
		HeadRef:        node.HeadRefName,
		BaseRef:        node.BaseRefName,
		FromFork:       node.IsCrossRepository,
		UpdatedAt:      node.UpdatedAt,
	}
	return answer
}

func (e GraphQLError) alias() string {
	if len(e.Path) < 2 || e.Path[0] != "repository" {
		return ""
	}
	alias, _ := e.Path[1].(string)
	return alias
}
