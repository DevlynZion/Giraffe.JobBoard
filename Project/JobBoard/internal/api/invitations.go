package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	invitationsPath = APIPrefix + "/invitations"
	joinPrefix      = APIPrefix + "/join"
)

var errInvitationsNotConfigured = errors.New("api: the invitation service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(invitationsPath, listInvitationsHandler(deps))
		r.Post(invitationsPath, createInvitationHandler(deps))
		r.Delete(invitationsPath+"/{id}", revokeInvitationHandler(deps))
		h := webauthnHandlers{passkeys: deps.Passkeys}
		r.PublicPost(joinPrefix+"/begin", h.joiningBegin((*passkey.Service).BeginJoin))
		r.PublicPost(joinPrefix+"/finish", h.joiningFinish((*passkey.Service).FinishJoin))
	})
}

type createInvitationRequest struct {
	SuggestedName string `json:"suggested_name"`
}

type invitationView struct {
	ID            int64  `json:"id"`
	SuggestedName string `json:"suggested_name,omitempty"`
	Status        string `json:"status"`
	CreatedAt     string `json:"created_at"`
	CreatedBy     string `json:"created_by,omitempty"`
	ExpiresAt     string `json:"expires_at"`
	UsedAt        string `json:"used_at,omitempty"`
	UsedBy        string `json:"used_by,omitempty"`
	RevokedAt     string `json:"revoked_at,omitempty"`
	RevokedBy     string `json:"revoked_by,omitempty"`
}

type issuedInvitationView struct {
	invitationView
	Code    string `json:"code,omitempty"`
	JoinURL string `json:"join_url,omitempty"`
}

func viewInvitation(i invite.Invitation) invitationView {
	v := invitationView{
		ID:            i.ID,
		SuggestedName: i.SuggestedName,
		Status:        string(i.Status),
		CreatedAt:     formatTime(i.CreatedAt),
		CreatedBy:     i.CreatedBy,
		ExpiresAt:     formatTime(i.ExpiresAt),
		UsedBy:        i.UsedBy,
		RevokedBy:     i.RevokedBy,
	}
	if !i.UsedAt.IsZero() {
		v.UsedAt = formatTime(i.UsedAt)
	}
	if !i.RevokedAt.IsZero() {
		v.RevokedAt = formatTime(i.RevokedAt)
	}
	return v
}

func invitationCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Invitations == nil {
		WriteError(w, r, errInvitationsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func invitationActor(r *http.Request, p auth.Principal, body []byte) invite.Actor {
	return invite.Actor{
		Principal: p,
		Meta: write.Meta{
			Interface:   write.InterfaceAPI,
			RequestKey:  IdempotencyKey(r),
			RequestHash: write.RequestHash(r.Method, r.URL.Path, body),
		},
		StepUpID: StepUpID(r),
		SourceIP: remoteHost(r.RemoteAddr),
	}
}

func listInvitationsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := invitationCaller(w, r, deps)
		if !ok {
			return
		}
		list, err := deps.Invitations.List(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]invitationView, 0, len(list))
		for _, i := range list {
			views = append(views, viewInvitation(i))
		}
		WriteData(w, http.StatusOK, views)
	}
}

func createInvitationHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := invitationCaller(w, r, deps)
		if !ok {
			return
		}
		var req createInvitationRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		issued, err := deps.Invitations.Create(r.Context(), invitationActor(r, principal, raw), req.SuggestedName)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, issuedInvitationView{
			invitationView: viewInvitation(issued.Invitation),
			Code:           issued.Code,
			JoinURL:        issued.URL,
		}, principal.Name)
	}
}

func revokeInvitationHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := invitationCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			WriteError(w, r, errs.With(errs.ErrNotFound, errs.Details{Field: "invitation", Reason: "no such invitation"}))
			return
		}
		raw, err := readBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		revoked, err := deps.Invitations.Revoke(r.Context(), invitationActor(r, principal, raw), id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewInvitation(revoked), principal.Name)
	}
}
