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
		r.Post(APIPrefix+"/tickets/{id}/links", addLinkHandler(deps))
		r.Delete(APIPrefix+"/links/{lid}", removeLinkHandler(deps))
	})
}

type addLinkRequest struct {
	Kind                  string `json:"kind"`
	Value                 string `json:"value"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type linkView struct {
	ID          int64                `json:"id"`
	Kind        string               `json:"kind"`
	Value       string               `json:"value"`
	PullRequest *linkPullRequestView `json:"pull_request,omitempty"`
}

type linkPullRequestView struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
}

func viewLink(l ticket.Link) linkView {
	return linkView{ID: l.ID, Kind: l.Kind, Value: l.Value, PullRequest: (*linkPullRequestView)(l.PullRequest)}
}

func viewLinks(links []ticket.Link) []linkView {
	out := make([]linkView, 0, len(links))
	for _, l := range links {
		out = append(out, viewLink(l))
	}
	return out
}

func addLinkHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req addLinkRequest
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
		l, err := deps.Tickets.AddLink(r.Context(), actor, r.PathValue("id"), ticket.NewLink(req))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewLink(l), principal.Name)
	}
}

func removeLinkHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(r.PathValue("lid"), 10, 64)
		if err != nil || id < 1 {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldLink, Reason: "a link ID is a positive whole number"}))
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
		l, err := deps.Tickets.RemoveLink(r.Context(), actor, id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewLink(l), principal.Name)
	}
}
