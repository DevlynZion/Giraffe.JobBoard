package api

import (
	"net/http"
	"net/url"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func init() {
	Register(func(r *Router) {
		r.Get(APIPrefix+"/boards/{key}/tickets", listTicketsHandler(r.Deps()))
	})
}

type personView struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type listedTicketView struct {
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Column    string      `json:"column"`
	Closed    bool        `json:"closed,omitempty"`
	Priority  string      `json:"priority"`
	Labels    []string    `json:"labels"`
	Epic      string      `json:"epic,omitempty"`
	Holder    *personView `json:"holder,omitempty"`
	Assignee  *personView `json:"assignee,omitempty"`
	Blocked   bool        `json:"blocked"`
	Attention bool        `json:"attention"`
	AIAgent   string      `json:"ai_agent,omitempty"`
	AIModel   string      `json:"ai_model,omitempty"`

	PullRequests []pullRequestStatusView `json:"pull_requests,omitempty"`
}

type pullRequestStatusView struct {
	Owner          string `json:"owner"`
	Repo           string `json:"repo"`
	Number         int64  `json:"number"`
	State          string `json:"state,omitempty"`
	Draft          bool   `json:"draft,omitempty"`
	ReviewDecision string `json:"review_decision,omitempty"`
	Checks         string `json:"checks,omitempty"`
	SyncedAt       string `json:"synced_at,omitempty"`
}

func viewPullRequests(statuses []ticket.PullRequestStatus) []pullRequestStatusView {
	var views []pullRequestStatusView
	for _, s := range statuses {
		views = append(views, viewPullRequest(s))
	}
	return views
}

func viewPullRequest(s ticket.PullRequestStatus) pullRequestStatusView {
	return pullRequestStatusView{
		Owner:          s.Owner,
		Repo:           s.Repo,
		Number:         s.Number,
		State:          s.State,
		Draft:          s.Draft,
		ReviewDecision: s.ReviewDecision,
		Checks:         s.Checks,
		SyncedAt:       optionalTimestamp(s.SyncedAt),
	}
}

func viewPerson(p *ticket.Person) *personView {
	if p == nil {
		return nil
	}
	return &personView{Name: p.Name, Kind: p.Kind}
}

func viewListed(tickets []ticket.ListedTicket) []listedTicketView {
	views := make([]listedTicketView, 0, len(tickets))
	for _, t := range tickets {
		views = append(views, listedTicketView{
			ID:        t.Ref,
			Title:     t.Title,
			Column:    string(t.Column),
			Closed:    t.Closed,
			Priority:  string(t.Priority),
			Labels:    append([]string{}, t.Labels...),
			Epic:      t.Epic,
			Holder:    viewPerson(t.Holder),
			Assignee:  viewPerson(t.Assignee),
			Blocked:   t.Blocked,
			Attention: t.Attention,
			AIAgent:   t.AIAgent,
			AIModel:   t.AIModel,

			PullRequests: viewPullRequests(t.PullRequests),
		})
	}
	return views
}

func listQuery(r *http.Request) (ticket.Filter, ticket.Page, error) {
	page, err := pageQuery(r)
	if err != nil {
		return ticket.Filter{}, ticket.Page{}, err
	}
	query := r.URL.Query()
	filter := ticket.Filter{Columns: query[ticket.FieldColumn]}
	for _, field := range []struct {
		name string
		out  *string
	}{
		{ticket.FieldLabel, &filter.Label},
		{ticket.FieldPriority, &filter.Priority},
		{ticket.FieldAssignee, &filter.Assignee},
		{ticket.FieldHolder, &filter.Holder},
		{ticket.FieldAIAgent, &filter.AIAgent},
		{ticket.FieldEpic, &filter.Epic},
		{ticket.FieldQuery, &filter.Text},
	} {
		if *field.out, err = singleQuery(query, field.name); err != nil {
			return ticket.Filter{}, ticket.Page{}, err
		}
	}
	if filter.Blocked, err = boolQuery(query, ticket.FieldBlocked); err != nil {
		return ticket.Filter{}, ticket.Page{}, err
	}
	if filter.Flagged, err = boolQuery(query, ticket.FieldFlagged); err != nil {
		return ticket.Filter{}, ticket.Page{}, err
	}
	return filter, page, nil
}

func singleQuery(query url.Values, field string) (string, error) {
	if len(query[field]) > 1 {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "may be given only once"})
	}
	return query.Get(field), nil
}

func boolQuery(query url.Values, field string) (*bool, error) {
	raw, err := singleQuery(query, field)
	if err != nil {
		return nil, err
	}
	var v bool
	switch raw {
	case "":
		return nil, nil
	case "true":
		v = true
	case "false":
	default:
		return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "must be true or false"})
	}
	return &v, nil
}

func listTicketsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		filter, page, err := listQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.Tickets.List(r.Context(), principal.AccountID, r.PathValue("key"), filter, page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: viewListed(list.Tickets), NextCursor: list.NextCursor})
	}
}
