package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	filterYes = "true"
	filterNo  = "false"
)

var filterNames = map[string]string{
	ticket.FieldQuery:      "Text",
	ticket.FieldLabel:      "Label",
	ticket.FieldPriority:   "Priority",
	ticket.FieldAssignee:   "Assignee",
	ticket.FieldHolder:     "Held by",
	ticket.FieldAIAgent:    "AI agent",
	ticket.FieldBlocked:    "Blocked",
	ticket.FieldFlagged:    "Attention",
	securitylog.FieldSince: "Since",
}

type filterBar struct {
	Path       string
	Filter     ticket.Filter
	Grouped    bool
	Labels     []choice
	Priorities []choice
	Agents     []choice
	Blocked    []choice
	Flagged    []choice
	Problem    string
}

func (b filterBar) Active() bool {
	return len(filterQuery(b.Filter)) > 0 || b.Problem != ""
}

func (b filterBar) ClearURL() string {
	return b.url(ticket.Filter{}, b.Grouped)
}

func (b filterBar) FlatURL() string {
	return b.url(b.Filter, false)
}

func (b filterBar) GroupedURL() string {
	return b.url(b.Filter, true)
}

func (b filterBar) InUse() int {
	query := filterQuery(b.Filter)
	query.Del(ticket.FieldQuery)
	return len(query)
}

func (b filterBar) Open() bool {
	return b.InUse() > 0 || b.Problem != ""
}

func (b filterBar) url(filter ticket.Filter, grouped bool) string {
	query := filterQuery(filter)
	if grouped {
		query.Set(fieldGroup, groupByEpic)
	}
	return withQuery(b.Path, query)
}

func (b filterBar) MaxText() int {
	return validate.MaxSearchTextRunes
}

func parseFilter(query url.Values) (ticket.Filter, error) {
	get := func(field string) string { return strings.TrimSpace(query.Get(field)) }
	filter := ticket.Filter{
		Text:     get(ticket.FieldQuery),
		Label:    get(ticket.FieldLabel),
		Priority: get(ticket.FieldPriority),
		Assignee: get(ticket.FieldAssignee),
		Holder:   get(ticket.FieldHolder),
		AIAgent:  get(ticket.FieldAIAgent),
	}
	var err error
	if filter.Blocked, err = yesOrNo(ticket.FieldBlocked, get(ticket.FieldBlocked)); err != nil {
		return filter, err
	}
	filter.Flagged, err = yesOrNo(ticket.FieldFlagged, get(ticket.FieldFlagged))
	return filter, err
}

func yesOrNo(field, value string) (*bool, error) {
	switch value {
	case "":
		return nil, nil
	case filterYes, filterNo:
		yes := value == filterYes
		return &yes, nil
	}
	return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "must be true or false"})
}

func yesOrNoText(value *bool) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(*value)
}

func filterQuery(f ticket.Filter) url.Values {
	query := url.Values{}
	for field, value := range map[string]string{
		ticket.FieldQuery:    f.Text,
		ticket.FieldLabel:    f.Label,
		ticket.FieldPriority: f.Priority,
		ticket.FieldAssignee: f.Assignee,
		ticket.FieldHolder:   f.Holder,
		ticket.FieldAIAgent:  f.AIAgent,
		ticket.FieldBlocked:  yesOrNoText(f.Blocked),
		ticket.FieldFlagged:  yesOrNoText(f.Flagged),
	} {
		if value != "" {
			query.Set(field, value)
		}
	}
	return query
}

func withQuery(path string, query url.Values) string {
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

func filterProblem(err error) (string, bool) {
	code := contract.CodeOf(err)
	if err == nil || code != contract.InvalidInput && code != contract.TooLarge {
		return "", false
	}
	d, _ := errs.DetailsOf(err)
	name, ok := filterNames[d.Field]
	if !ok || d.Reason == "" {
		return "", false
	}
	return name + ": " + d.Reason, true
}

func (s *Site) filterBar(ctx context.Context, p auth.Principal, key string, filter ticket.Filter, grouped bool) (filterBar, error) {
	bar := filterBar{Path: boardsPath + url.PathEscape(key), Filter: filter, Grouped: grouped}
	if s.deps.Tickets == nil {
		return bar, errTicketsNotConfigured
	}
	if s.deps.Catalogue == nil {
		return bar, errCatalogueNotConfigured
	}
	names, err := s.deps.Tickets.ListLabels(ctx, p.AccountID, key)
	if err != nil {
		return bar, err
	}
	var labels, priorities, agents []choice
	for _, name := range names {
		labels = append(labels, choice{Value: name, Label: name})
	}
	for _, priority := range []ticket.Priority{ticket.Urgent, ticket.High, ticket.Medium, ticket.Low} {
		priorities = append(priorities, choice{Value: string(priority), Label: priorityName(priority)})
	}
	products, err := s.deps.Catalogue.List(ctx, false)
	if err != nil {
		return bar, err
	}
	for _, product := range products {
		agents = append(agents, choice{Value: product.Key, Label: product.DisplayName})
	}
	bar.Labels = filterChoices(labels, filter.Label)
	bar.Priorities = filterChoices(priorities, filter.Priority)
	bar.Agents = filterChoices(agents, filter.AIAgent)
	bar.Blocked = filterChoices([]choice{{Value: filterYes, Label: "Blocked"}, {Value: filterNo, Label: "Not blocked"}}, yesOrNoText(filter.Blocked))
	bar.Flagged = filterChoices([]choice{{Value: filterYes, Label: "Needs attention"}, {Value: filterNo, Label: "No attention flag"}}, yesOrNoText(filter.Flagged))
	return bar, nil
}

func filterChoices(offered []choice, current string) []choice {
	out := append([]choice{{Label: "Any"}}, offered...)
	i := slices.IndexFunc(out, func(c choice) bool { return strings.EqualFold(c.Value, current) })
	if i < 0 {
		return append(out, choice{Value: current, Label: current, Selected: true})
	}
	out[i].Selected = true
	return out
}
