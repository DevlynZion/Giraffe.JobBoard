package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const cliSignInsPath = APIPrefix + "/cli-signins"

var errCLISignInsNotConfigured = errors.New("api: CLI sign-in is not configured")

func init() {
	Register(func(r *Router) {
		h := cliSignInHandlers{signIns: r.Deps().CLISignIns}
		r.PublicPost(cliSignInsPath, h.create)
		r.Post(cliSignInsPath+"/{public_id}/approve", h.approve)
		r.Post(cliSignInsPath+"/{public_id}/reject", h.reject)
		r.Handle(Route{Method: http.MethodPost, Pattern: cliSignInsPath + "/{public_id}/collect", Handler: http.HandlerFunc(h.collect), WriteTimeout: LongPollWriteTimeout, Public: true})
	})
}

type cliSignInHandlers struct {
	signIns *clisignin.Service
}

type createCLISignInRequest struct {
	ClientLabel string `json:"client_label"`
}

type collectCLISignInRequest struct {
	PollSecret string `json:"poll_secret"`
}

type createdCLISignInView struct {
	PublicID   string `json:"public_id"`
	UserCode   string `json:"user_code"`
	PollSecret string `json:"poll_secret"`
	ApproveURL string `json:"approve_url"`
	ExpiresIn  int64  `json:"expires_in"`
}

type cliSignInView struct {
	PublicID    string `json:"public_id"`
	UserCode    string `json:"user_code"`
	ClientLabel string `json:"client_label"`
	Status      string `json:"status"`
	ExpiresAt   string `json:"expires_at"`
}

type collectedCLISignInView struct {
	Status  string `json:"status"`
	Token   string `json:"token,omitempty"`
	Account string `json:"account,omitempty"`
}

func (h cliSignInHandlers) ready(w http.ResponseWriter, r *http.Request) bool {
	if h.signIns == nil {
		WriteError(w, r, errCLISignInsNotConfigured)
		return false
	}
	return true
}

func (h cliSignInHandlers) create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var req createCLISignInRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	created, err := h.signIns.Create(r.Context(), req.ClientLabel, remoteHost(r.RemoteAddr))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, http.StatusCreated, createdCLISignInView{
		PublicID:   created.ID,
		UserCode:   created.UserCode,
		PollSecret: created.PollSecret,
		ApproveURL: created.URL,
		ExpiresIn:  int64(created.ExpiresIn.Seconds()),
	})
}

func (h cliSignInHandlers) approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(p auth.Principal, id string) (clisignin.SignIn, error) {
		return h.signIns.Approve(r.Context(), p, id, remoteHost(r.RemoteAddr))
	})
}

func (h cliSignInHandlers) reject(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, func(p auth.Principal, id string) (clisignin.SignIn, error) {
		return h.signIns.Reject(r.Context(), p, id)
	})
}

func (h cliSignInHandlers) decide(w http.ResponseWriter, r *http.Request, apply func(auth.Principal, string) (clisignin.SignIn, error)) {
	if !h.ready(w, r) {
		return
	}
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return
	}
	decided, err := apply(p, r.PathValue("public_id"))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, cliSignInView{
		PublicID:    decided.ID,
		UserCode:    decided.UserCode,
		ClientLabel: decided.ClientLabel,
		Status:      string(decided.Status),
		ExpiresAt:   formatTime(decided.ExpiresAt),
	}, p.Name)
}

func (h cliSignInHandlers) collect(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var req collectCLISignInRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	got, err := h.signIns.Collect(r.Context(), r.PathValue("public_id"), req.PollSecret, remoteHost(r.RemoteAddr))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, collectedCLISignInView{Status: string(got.Status), Token: got.Token, Account: got.Account}, got.Account)
}
