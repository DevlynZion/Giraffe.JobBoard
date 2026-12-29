package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	FieldLink     = "link"
	FieldLinks    = "links"
	FieldLinkKind = "kind"
)

const (
	LinkPR     = "pr"
	LinkBranch = "branch"
	LinkIssue  = "issue"
	LinkURL    = "url"
)

type Link struct {
	ID          int64        `json:"id"`
	Kind        string       `json:"kind"`
	Value       string       `json:"value"`
	PullRequest *PullRequest `json:"pull_request,omitempty"`
}

type PullRequest struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
}

type NewLink struct {
	Kind                  string
	Value                 string
	ConfirmPossibleSecret bool
}

func (s *Service) AddLink(ctx context.Context, a Actor, id string, link NewLink) (Link, error) {
	key, number, err := ParseRef(id)
	if err != nil {
		return Link{}, err
	}
	link.Kind = strings.ToLower(strings.TrimSpace(link.Kind))
	link.Value = strings.TrimSpace(link.Value)
	if err := checkLink(link.Kind, link.Value); err != nil {
		return Link{}, err
	}
	open := func(w *write.W) (*editor, error) {
		return openEditor(w, a.Principal, key, number)
	}
	return s.changeLinks(ctx, a, open, func(e *editor, links []Link) (Link, error) {
		return e.addLink(links, link)
	})
}

func (s *Service) RemoveLink(ctx context.Context, a Actor, id int64) (Link, error) {
	missing := errs.With(errs.ErrNotFound, errs.Details{Field: FieldLink, Reason: fmt.Sprintf("no such link %d", id)})
	open := func(w *write.W) (*editor, error) {
		t, err := w.Queries().GetMemberLinkTicket(w.Context(), db.GetMemberLinkTicketParams{ID: id, AccountID: a.Principal.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, missing
		}
		if err != nil {
			return nil, fmt.Errorf("ticket: read link %d: %w", id, err)
		}
		return openEditor(w, a.Principal, t.BoardKey, t.Number)
	}
	return s.changeLinks(ctx, a, open, func(e *editor, links []Link) (Link, error) {
		i := slices.IndexFunc(links, func(l Link) bool { return l.ID == id })
		if i < 0 {
			return Link{}, missing
		}
		return e.removeLink(links[i])
	})
}

func checkLink(kind, value string) error {
	switch kind {
	case LinkPR:
		_, _, _, err := validate.PullRequestURL(value)
		return err
	case LinkBranch:
		return validate.BranchName(FieldLink, value)
	case LinkIssue, LinkURL:
		return validate.LinkURL(value)
	}
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldLinkKind, Reason: "must be pr, branch, issue or url"})
}

func (s *Service) changeLinks(ctx context.Context, a Actor, open func(*write.W) (*editor, error), change func(*editor, []Link) (Link, error)) (Link, error) {
	if a.Principal.AccountID == 0 {
		return Link{}, errs.ErrIdentityNotResolved
	}
	itime := s.instanceTime().Int64
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := open(w)
		if err != nil {
			return write.Result{}, err
		}
		if err := authz.Can(e.ctx, a.Principal, authz.EditTicket, e.target); err != nil {
			return write.Result{}, err
		}
		links, err := listLinks(e.ctx, e.q, e.row.ID)
		if err != nil {
			return write.Result{}, err
		}
		changed, err := change(e, links)
		if err != nil {
			return write.Result{}, err
		}
		if err := s.touchClaim(e, itime); err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(changed)
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Link{}, err
	}
	var changed Link
	if err := json.Unmarshal(result.Response, &changed); err != nil {
		return Link{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return changed, nil
}

func listLinks(ctx context.Context, q *store.Queries, ticketID int64) ([]Link, error) {
	rows, err := q.ListTicketLinks(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket: list links: %w", err)
	}
	links := make([]Link, len(rows))
	for i, r := range rows {
		links[i] = newLink(r.ID, r.Kind, r.Value)
	}
	return links, nil
}

func newLink(id int64, kind, value string) Link {
	l := Link{ID: id, Kind: kind, Value: value}
	if kind != LinkPR {
		return l
	}
	if owner, repo, number, err := validate.PullRequestURL(value); err == nil {
		l.PullRequest = &PullRequest{Owner: owner, Repo: repo, Number: number}
	}
	return l
}

func (e *editor) addLink(links []Link, link NewLink) (Link, error) {
	i := slices.IndexFunc(links, func(l Link) bool { return l.Kind == link.Kind && l.Value == link.Value })
	if i >= 0 {
		return links[i], nil
	}
	if err := validate.LinkCount(len(links) + 1); err != nil {
		return Link{}, err
	}
	if err := checkSecretTexts(link.ConfirmPossibleSecret, fieldText{FieldLink, link.Value}); err != nil {
		return Link{}, err
	}
	pullRequest, err := e.pullRequestOf(link)
	if err != nil {
		return Link{}, err
	}
	id, err := e.q.InsertTicketLink(e.ctx, db.InsertTicketLinkParams{
		TicketID:      e.row.ID,
		Kind:          link.Kind,
		Value:         link.Value,
		PullRequestID: pullRequest,
		CreatedAt:     e.w.Now().UnixMilli(),
		CreatedBy:     nullInt(e.p.AccountID),
	})
	if err != nil {
		return Link{}, fmt.Errorf("ticket: add a link to %s: %w", e.ref, err)
	}
	added := newLink(id, link.Kind, link.Value)
	return added, e.recordLink(nil, added, fmt.Sprintf("Added the %s link %q to %s", added.Kind, added.Value, e.ref))
}

func (e *editor) removeLink(link Link) (Link, error) {
	if err := e.q.DeleteTicketLink(e.ctx, link.ID); err != nil {
		return Link{}, fmt.Errorf("ticket: remove link %d from %s: %w", link.ID, e.ref, err)
	}
	return link, e.recordLink(link, nil, fmt.Sprintf("Removed the %s link %q from %s", link.Kind, link.Value, e.ref))
}

func (e *editor) recordLink(oldValue, newValue any, message string) error {
	links, err := listLinks(e.ctx, e.q, e.row.ID)
	if err != nil {
		return err
	}
	return e.recordItem(FieldLinks, oldValue, newValue, message, links)
}
