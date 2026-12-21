package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
)

const bootstrapPrefix = APIPrefix + "/bootstrap"

func init() {
	Register(func(r *Router) {
		h := webauthnHandlers{passkeys: r.Deps().Passkeys}
		r.PublicPost(bootstrapPrefix+"/begin", h.bootstrapBegin)
		r.PublicPost(bootstrapPrefix+"/finish", h.bootstrapFinish)
	})
}

type bootstrapBeginRequest struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

func (h webauthnHandlers) bootstrapBegin(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var req bootstrapBeginRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	cer, err := h.passkeys.BeginBootstrap(r.Context(), req.Code, req.Name, req.DisplayName, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options})
}

func (h webauthnHandlers) bootstrapFinish(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	req, ok := decodeFinish(w, r)
	if !ok {
		return
	}
	in, err := h.passkeys.FinishBootstrap(r.Context(), req.CeremonyID, req.Name, req.Credential, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	http.SetCookie(w, session.Cookie(in.Session.Value, in.Session.ExpiresAt, session.SecureFor(r)))
	WriteActed(w, http.StatusCreated, signInView{
		Account:   in.AccountName,
		CSRFToken: in.Session.CSRFToken,
		ExpiresAt: formatTime(in.Session.ExpiresAt),
	}, in.AccountName)
}
