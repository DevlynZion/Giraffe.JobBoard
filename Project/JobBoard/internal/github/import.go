package github

import (
	"context"
	"fmt"
	"net/url"
)

const IssuesPerPage = 100

type Issue struct {
	Number int64
	Title  string
	Body   string
	Labels []string
}

type IssuePage struct {
	Issues []Issue
	More   bool
}

func (c *Client) OpenIssues(ctx context.Context, owner, name string, page int) (IssuePage, error) {
	var found []struct {
		Number int64  `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		PullRequest *struct{} `json:"pull_request"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues?state=open&sort=created&direction=asc&per_page=%d&page=%d", url.PathEscape(owner), url.PathEscape(name), IssuesPerPage, page)
	if _, err := c.Get(ctx, path, "", &found); err != nil {
		return IssuePage{}, err
	}
	out := IssuePage{More: len(found) >= IssuesPerPage}
	for _, one := range found {
		if one.PullRequest != nil {
			continue
		}
		if one.Number <= 0 {
			return IssuePage{}, fmt.Errorf("%w: an issue has no number", ErrBadAnswer)
		}
		issue := Issue{Number: one.Number, Title: one.Title, Body: one.Body}
		for _, label := range one.Labels {
			issue.Labels = append(issue.Labels, label.Name)
		}
		out.Issues = append(out.Issues, issue)
	}
	return out, nil
}
