package client

import (
	"context"
	"net/http"
	"strconv"
)

const (
	LinkPR     = "pr"
	LinkBranch = "branch"
	LinkURL    = "url"
)

type CommentText struct {
	Body                  string `json:"body"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type CommentEdit struct {
	Revision int64 `json:"revision"`
	CommentText
}

type NewSubtask struct {
	Text                  string `json:"text"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type NewLink struct {
	Kind                  string `json:"kind"`
	Value                 string `json:"value"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type subtaskDoneRequest struct {
	Done bool `json:"done"`
}

type NewLabel struct {
	Name                  string `json:"name"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type dependencyRequest struct {
	Blocker string `json:"blocker"`
}

func (c *Client) AddComment(ctx context.Context, ticket string, text CommentText, opts ...WriteOption) (Acted[Comment], error) {
	return write[Comment](ctx, c, http.MethodPost, text, 0, opts, "tickets", ticket, "comments")
}

func (c *Client) EditComment(ctx context.Context, id int64, edit CommentEdit, opts ...WriteOption) (Acted[Comment], error) {
	return write[Comment](ctx, c, http.MethodPatch, edit, 0, opts, "comments", strconv.FormatInt(id, 10))
}

func (c *Client) RemoveComment(ctx context.Context, id int64, opts ...WriteOption) (Acted[Comment], error) {
	return write[Comment](ctx, c, http.MethodDelete, nil, 0, opts, "comments", strconv.FormatInt(id, 10))
}

func (c *Client) AddSubtask(ctx context.Context, ticket string, subtask NewSubtask, opts ...WriteOption) (Acted[Subtask], error) {
	return write[Subtask](ctx, c, http.MethodPost, subtask, 0, opts, "tickets", ticket, "subtasks")
}

func (c *Client) SetSubtaskDone(ctx context.Context, id int64, done bool, opts ...WriteOption) (Acted[Subtask], error) {
	return write[Subtask](ctx, c, http.MethodPatch, subtaskDoneRequest{Done: done}, 0, opts, "subtasks", strconv.FormatInt(id, 10))
}

func (c *Client) RemoveSubtask(ctx context.Context, id int64, opts ...WriteOption) (Acted[Subtask], error) {
	return write[Subtask](ctx, c, http.MethodDelete, nil, 0, opts, "subtasks", strconv.FormatInt(id, 10))
}

func (c *Client) AddLabel(ctx context.Context, id string, label NewLabel, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, label, 0, opts, "tickets", id, "labels")
}

func (c *Client) RemoveLabel(ctx context.Context, id, name string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodDelete, nil, 0, opts, "tickets", id, "labels", name)
}

func (c *Client) AddLink(ctx context.Context, ticket string, link NewLink, opts ...WriteOption) (Acted[Link], error) {
	return write[Link](ctx, c, http.MethodPost, link, 0, opts, "tickets", ticket, "links")
}

func (c *Client) RemoveLink(ctx context.Context, id int64, opts ...WriteOption) (Acted[Link], error) {
	return write[Link](ctx, c, http.MethodDelete, nil, 0, opts, "links", strconv.FormatInt(id, 10))
}

func (c *Client) AddDependency(ctx context.Context, ticket, blocker string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, dependencyRequest{Blocker: blocker}, 0, opts, "tickets", ticket, "dependencies")
}

func (c *Client) RemoveDependency(ctx context.Context, ticket, blocker string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodDelete, nil, 0, opts, "tickets", ticket, "dependencies", blocker)
}
