package github

import (
	"context"
	"errors"
	"net/url"
)

type Repository struct {
	ID            int64
	Owner         string
	Name          string
	DefaultBranch string
}

func (c *Client) Repository(ctx context.Context, owner, name string) (Repository, error) {
	var found struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
		DefaultBranch string `json:"default_branch"`
	}
	if _, err := c.Get(ctx, "/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(name), "", &found); err != nil {
		return Repository{}, err
	}
	if found.ID <= 0 || found.Owner.Login == "" || found.Name == "" || found.DefaultBranch == "" {
		return Repository{}, errors.New("github: the answer does not describe a repository")
	}
	return Repository{ID: found.ID, Owner: found.Owner.Login, Name: found.Name, DefaultBranch: found.DefaultBranch}, nil
}
