package api

import (
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/comments", addCommentHandler(deps))
		r.Get(APIPrefix+"/tickets/{id}/comments", listCommentsHandler(deps))
		r.Patch(APIPrefix+"/comments/{cid}", editCommentHandler(deps))
		r.Delete(APIPrefix+"/comments/{cid}", removeCommentHandler(deps))
	})
}

type addCommentRequest struct {
	Body                  string `json:"body"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type editCommentRequest struct {
	Revision              int64  `json:"revision"`
	Body                  string `json:"body"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type commentView struct {
	ID        int64  `json:"id"`
	Ticket    string `json:"ticket"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	Revision  int64  `json:"revision"`
	CreatedAt string `json:"created_at"`
	EditedAt  string `json:"edited_at,omitempty"`
	Removed   bool   `json:"removed"`
	RemovedAt string `json:"removed_at,omitempty"`
	RemovedBy string `json:"removed_by,omitempty"`

	Redacted        bool   `json:"redacted"`
	RedactedAt      string `json:"redacted_at,omitempty"`
	RedactedBy      string `json:"redacted_by,omitempty"`
	RedactionReason string `json:"redaction_reason,omitempty"`
}

type commentPageView struct {
	Items      []commentView `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

func viewComment(c ticket.Comment) commentView {
	return commentView{
		ID:        c.ID,
		Ticket:    c.Ticket,
		Author:    c.Author,
		Body:      c.Body,
		Revision:  c.Revision,
		CreatedAt: timestamp(c.CreatedAt),
		EditedAt:  optionalTimestamp(c.EditedAt),
		Removed:   !c.RemovedAt.IsZero(),
		RemovedAt: optionalTimestamp(c.RemovedAt),
		RemovedBy: c.RemovedBy,

		Redacted:        !c.RedactedAt.IsZero(),
		RedactedAt:      optionalTimestamp(c.RedactedAt),
		RedactedBy:      c.RedactedBy,
		RedactionReason: c.RedactionReason,
	}
}

func viewCommentPage(p *ticket.CommentPage) *commentPageView {
	if p == nil {
		return nil
	}
	v := &commentPageView{Items: make([]commentView, 0, len(p.Comments)), NextCursor: p.NextCursor}
	for _, c := range p.Comments {
		v.Items = append(v.Items, viewComment(c))
	}
	return v
}

func commentID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil || id < 1 {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldComment, Reason: "a comment ID is a positive whole number"})
	}
	return id, nil
}

func addCommentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req addCommentRequest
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
		c, err := deps.Tickets.AddComment(r.Context(), actor, r.PathValue("id"), ticket.CommentText(req))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewComment(c), principal.Name)
	}
}

func listCommentsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.Tickets.ListComments(r.Context(), principal.AccountID, r.PathValue("id"), page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		v := viewCommentPage(&list)
		writeJSON(w, http.StatusOK, pageEnvelope{Data: v.Items, NextCursor: v.NextCursor})
	}
}

func editCommentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req editCommentRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		id, err := commentID(r)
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
		text := ticket.CommentText{Body: req.Body, ConfirmPossibleSecret: req.ConfirmPossibleSecret}
		c, err := deps.Tickets.EditComment(r.Context(), actor, id, text, req.Revision)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewComment(c), principal.Name)
	}
}

func removeCommentHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := commentID(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, nil),
			},
		}
		c, err := deps.Tickets.RemoveComment(r.Context(), actor, id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewComment(c), principal.Name)
	}
}
