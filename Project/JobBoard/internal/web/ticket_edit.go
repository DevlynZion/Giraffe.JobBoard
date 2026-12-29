package web

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

const (
	fieldAI     = "ai"
	fieldBefore = "was_"
)

var errSubtaskPlace = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldPosition, Reason: "must name the subtask to go before or after"})

type choice struct {
	Value    string
	Label    string
	Selected bool
}

type detailChoices struct {
	Priorities []choice
	Epics      []choice
	AI         []choice
}

type ticketDialogView struct {
	ticketView
	Comment ticket.Comment
	Subtask ticket.Subtask
}

func (s *Site) detailChoices(ctx context.Context, p auth.Principal, t ticket.Ticket) (detailChoices, error) {
	var out detailChoices
	for _, priority := range []ticket.Priority{ticket.Urgent, ticket.High, ticket.Medium, ticket.Low} {
		out.Priorities = append(out.Priorities, choice{Value: string(priority), Label: priorityName(priority), Selected: priority == t.Priority})
	}
	epics, err := s.deps.Epics.List(ctx, p.AccountID, t.BoardKey, ticket.Page{Limit: ticket.MaxPageLimit})
	if err != nil {
		return out, err
	}
	for _, e := range epics.Epics {
		if e.State != epic.Closed {
			out.Epics = append(out.Epics, choice{Value: e.Ref, Label: e.Title})
		}
	}
	products, err := s.deps.Catalogue.List(ctx, false)
	if err != nil {
		return out, err
	}
	current := aiValue(t)
	out.AI = []choice{{Value: "", Label: "No request", Selected: current == ""}}
	for _, product := range products {
		out.AI = append(out.AI, choice{Value: product.Key, Label: product.DisplayName + ", any model", Selected: current == product.Key})
		for _, model := range product.Models {
			value := product.Key + "/" + model.Key
			out.AI = append(out.AI, choice{Value: value, Label: product.DisplayName + ", " + model.DisplayName, Selected: current == value})
		}
	}
	if !slices.ContainsFunc(out.AI, func(c choice) bool { return c.Selected }) {
		out.AI = append(out.AI, choice{Value: current, Label: current + " (retired)", Selected: true})
	}
	return out, nil
}

func aiValue(t ticket.Ticket) string {
	switch {
	case t.AIAgent == nil:
		return ""
	case t.AIModel == nil:
		return t.AIAgent.Key
	}
	return t.AIAgent.Key + "/" + t.AIModel.Key
}

func (v ticketView) AI() string {
	return aiValue(v.Ticket)
}

func (v ticketView) EpicRef() string {
	if v.Epic == nil {
		return ""
	}
	return v.Epic.Ref
}

func (s *Site) ticketDialog(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if err := s.ticketServices(); err != nil {
		return err
	}
	v, err := s.ticketView(r.Context(), p, r.PathValue("id"))
	if err != nil {
		return err
	}
	data := ticketDialogView{ticketView: v}
	name := r.PathValue("dialog")
	item, _ := strconv.ParseInt(r.URL.Query().Get("item"), 10, 64)
	switch name {
	case "release", "close", "reopen", "request-changes":
	case "comment":
		if data.Comment, err = s.findComment(r.Context(), p, v.Ref, item); err != nil {
			return err
		}
	case "subtask":
		i := slices.IndexFunc(v.Subtasks.Items, func(t ticket.Subtask) bool { return t.ID == item })
		if i < 0 {
			return errNoItem
		}
		data.Subtask = v.Subtasks.Items[i]
	default:
		return errNoDialog
	}
	return s.fragment(w, "ticket", "ticket_dialog_"+strings.ReplaceAll(name, "-", "_"), data)
}

func (s *Site) saveTitle(c *ticketCall) error {
	title := c.text(ticket.FieldTitle)
	_, err := s.deps.Tickets.Edit(c.ctx, c.actor, c.ref, ticket.Patch{Title: &title, ConfirmPossibleSecret: c.confirmed()}, c.revision())
	return err
}

func (s *Site) saveDescription(c *ticketCall) error {
	description := c.text(ticket.FieldDescription)
	_, err := s.deps.Tickets.Edit(c.ctx, c.actor, c.ref, ticket.Patch{Description: &description, ConfirmPossibleSecret: c.confirmed()}, c.revision())
	return err
}

func (c *ticketCall) changed(name string) *string {
	value := strings.TrimSpace(c.form.Get(name))
	if !c.form.Has(name) || value == strings.TrimSpace(c.form.Get(fieldBefore+name)) {
		return nil
	}
	return &value
}

func (s *Site) saveDetails(c *ticketCall) error {
	patch := ticket.Patch{
		Priority:   c.changed(ticket.FieldPriority),
		Assignee:   c.changed(ticket.FieldAssignee),
		Branch:     c.changed(ticket.FieldBranch),
		BaseBranch: c.changed(ticket.FieldBaseBranch),
	}
	if ai := c.changed(fieldAI); ai != nil {
		agent, model, _ := strings.Cut(*ai, "/")
		patch.AIAgent, patch.AIModel = &agent, &model
	}
	edited := patch != (ticket.Patch{})
	if edited {
		if _, err := s.deps.Tickets.Edit(c.ctx, c.actor, c.ref, patch, 0); err != nil {
			return err
		}
	}
	joined := c.changed(ticket.FieldEpic)
	if joined == nil {
		return nil
	}
	actor := c.actor
	if actor.Meta.RequestKey != "" {
		actor.Meta.RequestKey += epicKeySuffix
	}
	_, err := s.deps.Epics.SetTicketEpic(c.ctx, actor, c.ref, *joined)
	if code := contract.CodeOf(err); err != nil && edited && code != contract.Internal {
		return errs.New(code, "The other details are saved, but not the epic: "+refusedMove(err, time.Now()).Error())
	}
	return err
}

func (s *Site) addLabel(c *ticketCall) error {
	_, err := s.deps.Tickets.AddLabel(c.ctx, c.actor, c.ref, ticket.LabelName{Name: c.form.Get("label"), ConfirmPossibleSecret: c.confirmed()})
	return err
}

func (s *Site) removeLabel(c *ticketCall) error {
	_, err := s.deps.Tickets.RemoveLabel(c.ctx, c.actor, c.ref, c.form.Get("label"))
	return err
}

func (c *ticketCall) subtask() ticket.SubtaskText {
	return ticket.SubtaskText{Text: c.form.Get(ticket.FieldSubtask), ConfirmPossibleSecret: c.confirmed()}
}

func (s *Site) addSubtask(c *ticketCall) error {
	_, err := s.deps.Tickets.AddSubtask(c.ctx, c.actor, c.ref, c.subtask(), nil)
	return err
}

func (s *Site) checkSubtask(c *ticketCall) error {
	_, err := s.deps.Tickets.SetSubtaskDone(c.ctx, c.actor, c.item, c.form.Get("done") == "1")
	return err
}

func (s *Site) rewordSubtask(c *ticketCall) error {
	_, err := s.deps.Tickets.EditSubtask(c.ctx, c.actor, c.item, c.subtask())
	return err
}

func (s *Site) placeSubtask(c *ticketCall) error {
	before, beforeErr := strconv.ParseInt(c.form.Get("before"), 10, 64)
	after, afterErr := strconv.ParseInt(c.form.Get("after"), 10, 64)
	if beforeErr != nil && afterErr != nil {
		return errSubtaskPlace
	}
	_, err := s.deps.Tickets.MoveSubtask(c.ctx, c.actor, c.item, ticket.SubtaskPosition{Before: before, After: after})
	return err
}

func (s *Site) removeSubtask(c *ticketCall) error {
	_, err := s.deps.Tickets.RemoveSubtask(c.ctx, c.actor, c.item)
	return err
}

func (s *Site) addLink(c *ticketCall) error {
	link := ticket.NewLink{Kind: c.form.Get(ticket.FieldLinkKind), Value: c.form.Get(ticket.FieldLink), ConfirmPossibleSecret: c.confirmed()}
	_, err := s.deps.Tickets.AddLink(c.ctx, c.actor, c.ref, link)
	return err
}

func (s *Site) removeLink(c *ticketCall) error {
	_, err := s.deps.Tickets.RemoveLink(c.ctx, c.actor, c.item)
	return err
}

func (s *Site) addBlocker(c *ticketCall) error {
	_, err := s.deps.Tickets.AddDependency(c.ctx, c.actor, c.ref, c.form.Get(ticket.FieldBlocker))
	return err
}

func (s *Site) removeBlocker(c *ticketCall) error {
	_, err := s.deps.Tickets.RemoveDependency(c.ctx, c.actor, c.ref, c.blocker)
	return err
}

func (c *ticketCall) comment() ticket.CommentText {
	return ticket.CommentText{Body: c.text(ticket.FieldComment), ConfirmPossibleSecret: c.confirmed()}
}

func (s *Site) addComment(c *ticketCall) error {
	added, err := s.deps.Tickets.AddComment(c.ctx, c.actor, c.ref, c.comment())
	c.through = added.ID
	return err
}

func (s *Site) editComment(c *ticketCall) error {
	_, err := s.deps.Tickets.EditComment(c.ctx, c.actor, c.item, c.comment(), c.revision())
	c.through = c.item
	return err
}

func (s *Site) removeComment(c *ticketCall) error {
	_, err := s.deps.Tickets.RemoveComment(c.ctx, c.actor, c.item)
	c.through = c.item
	return err
}
