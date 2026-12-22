package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errTicketsNotConfigured = errors.New("api: the ticket service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/boards/{key}/tickets", createTicketHandler(deps))
		r.Get(APIPrefix+"/tickets/{id}", showTicketHandler(deps))
		r.Patch(APIPrefix+"/tickets/{id}", editTicketHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/move", moveTicketHandler(deps))
	})
}

type createTicketRequest struct {
	Title                 string `json:"title"`
	Description           string `json:"description"`
	Priority              string `json:"priority"`
	Column                string `json:"column"`
	Epic                  string `json:"epic"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type ticketHoldView struct {
	Kind      string `json:"kind"`
	Holder    string `json:"holder"`
	ClaimedAt string `json:"claimed_at"`
}

type ticketEpicView struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type catalogueView struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

type subtasksView struct {
	Total int64         `json:"total"`
	Done  int64         `json:"done"`
	Items []subtaskView `json:"items"`
}

type relatedTicketView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Column   string `json:"column"`
	Closed   bool   `json:"closed"`
	Finished bool   `json:"finished"`
}

type ticketView struct {
	ID               string              `json:"id"`
	Board            string              `json:"board"`
	Number           int64               `json:"number"`
	Title            string              `json:"title"`
	Description      string              `json:"description"`
	Column           string              `json:"column"`
	Closed           bool                `json:"closed"`
	CloseReason      string              `json:"close_reason,omitempty"`
	Priority         string              `json:"priority"`
	Rank             string              `json:"rank"`
	Assignee         string              `json:"assignee,omitempty"`
	Author           string              `json:"author,omitempty"`
	Claim            *ticketHoldView     `json:"claim,omitempty"`
	ReviewClaim      *ticketHoldView     `json:"review_claim,omitempty"`
	Epic             *ticketEpicView     `json:"epic,omitempty"`
	MergeTicket      bool                `json:"merge_ticket"`
	Branch           string              `json:"branch,omitempty"`
	BaseBranch       string              `json:"base_branch"`
	BaseBranchSource string              `json:"base_branch_source"`
	AIAgent          *catalogueView      `json:"ai_agent,omitempty"`
	AIModel          *catalogueView      `json:"ai_model,omitempty"`
	Labels           []string            `json:"labels"`
	Links            []linkView          `json:"links"`
	Subtasks         subtasksView        `json:"subtasks"`
	Comments         int64               `json:"comments"`
	CommentPage      *commentPageView    `json:"comment_page,omitempty"`
	Blocked          bool                `json:"blocked"`
	BlockedBy        []relatedTicketView `json:"blocked_by"`
	Blocks           []relatedTicketView `json:"blocks"`
	Attention        bool                `json:"attention"`
	AttentionReason  string              `json:"attention_reason,omitempty"`
	ApprovedBy       string              `json:"approved_by,omitempty"`
	ApprovedAt       string              `json:"approved_at,omitempty"`
	AgentApprovedBy  string              `json:"agent_approved_by,omitempty"`
	AgentApprovedAt  string              `json:"agent_approved_at,omitempty"`
	Revision         int64               `json:"revision"`
	CreatedAt        string              `json:"created_at"`
	CreatedBy        string              `json:"created_by,omitempty"`
	UpdatedAt        string              `json:"updated_at"`
	UpdatedBy        string              `json:"updated_by,omitempty"`
	DoneAt           string              `json:"done_at,omitempty"`
	ClosedAt         string              `json:"closed_at,omitempty"`
	ClosedBy         string              `json:"closed_by,omitempty"`
}

func viewTicket(t ticket.Ticket) ticketView {
	v := ticketView{
		ID:               t.Ref,
		Board:            t.BoardKey,
		Number:           t.Number,
		Title:            t.Title,
		Description:      t.Description,
		Column:           string(t.Column),
		Closed:           t.Closed,
		CloseReason:      t.CloseReason,
		Priority:         string(t.Priority),
		Rank:             t.Rank,
		Assignee:         t.Assignee,
		Author:           t.Author,
		Claim:            viewHold(t.Claim),
		ReviewClaim:      viewHold(t.Reviewer),
		MergeTicket:      t.MergeTicket,
		Branch:           t.Branch,
		BaseBranch:       t.BaseBranch,
		BaseBranchSource: t.BaseBranchSource,
		AIAgent:          viewCatalogue(t.AIAgent),
		AIModel:          viewCatalogue(t.AIModel),
		Labels:           append([]string{}, t.Labels...),
		Links:            viewLinks(t.Links),
		Subtasks:         subtasksView{Total: t.Subtasks.Total, Done: t.Subtasks.Done, Items: viewSubtasks(t.Subtasks.Items)},
		Comments:         t.Comments,
		CommentPage:      viewCommentPage(t.CommentPage),
		Blocked:          t.Blocked(),
		BlockedBy:        viewRelated(t.BlockedBy),
		Blocks:           viewRelated(t.Blocks),
		Attention:        t.Attention,
		AttentionReason:  t.AttentionReason,
		ApprovedBy:       t.ApprovedBy,
		ApprovedAt:       optionalTimestamp(t.ApprovedAt),
		AgentApprovedBy:  t.AgentApprovedBy,
		AgentApprovedAt:  optionalTimestamp(t.AgentApprovedAt),
		Revision:         t.Revision,
		CreatedAt:        timestamp(t.CreatedAt),
		CreatedBy:        t.CreatedBy,
		UpdatedAt:        timestamp(t.UpdatedAt),
		UpdatedBy:        t.UpdatedBy,
		DoneAt:           optionalTimestamp(t.DoneAt),
		ClosedAt:         optionalTimestamp(t.ClosedAt),
		ClosedBy:         t.ClosedBy,
	}
	if t.Epic != nil {
		v.Epic = &ticketEpicView{ID: t.Epic.Ref, Title: t.Epic.Title}
	}
	return v
}

func viewHold(h *ticket.Hold) *ticketHoldView {
	if h == nil {
		return nil
	}
	return &ticketHoldView{Kind: h.Kind, Holder: h.Holder, ClaimedAt: timestamp(h.ClaimedAt)}
}

func viewCatalogue(c *ticket.CatalogueEntry) *catalogueView {
	if c == nil {
		return nil
	}
	return &catalogueView{Key: c.Key, Name: c.Name}
}

func viewRelated(rs []ticket.Related) []relatedTicketView {
	out := make([]relatedTicketView, 0, len(rs))
	for _, r := range rs {
		out = append(out, relatedTicketView{ID: r.Ref, Title: r.Title, Column: string(r.Column), Closed: r.Closed, Finished: r.Finished})
	}
	return out
}

func timestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func optionalTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return timestamp(t)
}

func ticketCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Tickets == nil {
		WriteError(w, r, errTicketsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func createTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req createTicketRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		fields := ticket.Fields{
			Title:                 req.Title,
			Description:           req.Description,
			Priority:              req.Priority,
			Column:                req.Column,
			Epic:                  req.Epic,
			ConfirmPossibleSecret: req.ConfirmPossibleSecret,
		}
		t, err := deps.Tickets.Create(r.Context(), actor, r.PathValue("key"), fields)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewTicket(t), principal.Name)
	}
}

func showTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		t, err := deps.Tickets.Show(r.Context(), principal.AccountID, r.PathValue("id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewTicket(t))
	}
}

type editTicketRequest struct {
	Revision              int64   `json:"revision"`
	Title                 *string `json:"title"`
	Description           *string `json:"description"`
	Priority              *string `json:"priority"`
	Assignee              *string `json:"assignee"`
	AIAgent               *string `json:"ai_agent"`
	AIModel               *string `json:"ai_model"`
	Branch                *string `json:"branch"`
	BaseBranch            *string `json:"base_branch"`
	ConfirmPossibleSecret bool    `json:"confirm_possible_secret"`
}

func editTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req editTicketRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		patch := ticket.Patch{
			Title:                 req.Title,
			Description:           req.Description,
			Priority:              req.Priority,
			Assignee:              req.Assignee,
			AIAgent:               req.AIAgent,
			AIModel:               req.AIModel,
			Branch:                req.Branch,
			BaseBranch:            req.BaseBranch,
			ConfirmPossibleSecret: req.ConfirmPossibleSecret,
		}
		t, err := deps.Tickets.Edit(r.Context(), actor, r.PathValue("id"), patch, req.Revision)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

type moveTicketRequest struct {
	To       string           `json:"to"`
	Position *positionRequest `json:"position"`
}

type positionRequest struct {
	Before string `json:"before"`
	After  string `json:"after"`
	Top    bool   `json:"top"`
	Bottom bool   `json:"bottom"`
}

func moveTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req moveTicketRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		var position *ticket.Position
		if p := req.Position; p != nil {
			position = &ticket.Position{Before: p.Before, After: p.After, Top: p.Top, Bottom: p.Bottom}
		}
		t, err := deps.Tickets.Move(r.Context(), actor, r.PathValue("id"), req.To, position)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
