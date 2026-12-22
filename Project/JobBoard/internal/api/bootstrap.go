package api

import (
	"context"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
)

const bootstrapPrefix = APIPrefix + "/bootstrap"

func init() {
	Register(func(r *Router) {
		h := webauthnHandlers{passkeys: r.Deps().Passkeys}
		r.PublicPost(bootstrapPrefix+"/begin", h.joiningBegin((*passkey.Service).BeginBootstrap))
		r.PublicPost(bootstrapPrefix+"/finish", h.joiningFinish((*passkey.Service).FinishBootstrap))
	})
}

type (
	beginJoining  func(s *passkey.Service, ctx context.Context, code, name, displayName string, c passkey.Client) (passkey.Ceremony, error)
	finishJoining func(s *passkey.Service, ctx context.Context, ceremonyID, label string, credential []byte, c passkey.Client) (passkey.SignIn, error)
)

type joiningBeginRequest struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

func (h webauthnHandlers) joiningBegin(begin beginJoining) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.ready(w, r) {
			return
		}
		var req joiningBeginRequest
		if err := DecodeJSON(r, &req); err != nil {
			WriteError(w, r, err)
			return
		}
		cer, err := begin(h.passkeys, r.Context(), req.Code, req.Name, req.DisplayName, clientOf(r))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options})
	}
}

func (h webauthnHandlers) joiningFinish(finish finishJoining) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.ready(w, r) {
			return
		}
		req, ok := decodeFinish(w, r)
		if !ok {
			return
		}
		in, err := finish(h.passkeys, r.Context(), req.CeremonyID, req.Name, req.Credential, clientOf(r))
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
}
