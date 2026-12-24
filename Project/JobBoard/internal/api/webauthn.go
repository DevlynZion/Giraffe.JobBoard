package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const webauthnPrefix = APIPrefix + "/webauthn"

var errPasskeysNotConfigured = errors.New("api: passkeys are not configured")

func init() {
	Register(func(r *Router) {
		h := webauthnHandlers{passkeys: r.Deps().Passkeys}
		r.PublicPost(webauthnPrefix+"/login/begin", h.loginBegin)
		r.PublicPost(webauthnPrefix+"/login/finish", h.loginFinish)
		r.Post(webauthnPrefix+"/register/begin", h.registerBegin)
		r.Post(webauthnPrefix+"/register/finish", h.registerFinish)
		r.Post(webauthnPrefix+"/reauth/begin", h.reauthBegin)
		r.Post(webauthnPrefix+"/reauth/finish", h.reauthFinish)
		r.Get(webauthnPrefix+"/passkeys", h.list)
		r.Delete(webauthnPrefix+"/passkeys/{id}", h.revoke)
	})
}

type webauthnHandlers struct {
	passkeys *passkey.Service
}

type ceremonyView struct {
	CeremonyID string `json:"ceremony_id"`
	Options    any    `json:"options"`
}

type finishRequest struct {
	CeremonyID string          `json:"ceremony_id"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

type signInView struct {
	Account   string `json:"account"`
	CSRFToken string `json:"csrf_token"`
	ExpiresAt string `json:"expires_at"`
}

type passkeyView struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	RevokedAt  string `json:"revoked_at,omitempty"`
}

type reauthView struct {
	ReauthAt string `json:"reauth_at"`
}

type revokedView struct {
	ID      int64 `json:"id"`
	Revoked bool  `json:"revoked"`
}

func (h webauthnHandlers) ready(w http.ResponseWriter, r *http.Request) bool {
	if h.passkeys == nil {
		WriteError(w, r, errPasskeysNotConfigured)
		return false
	}
	return true
}

func (h webauthnHandlers) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	if !h.ready(w, r) {
		return auth.Principal{}, false
	}
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	return p, true
}

func clientOf(r *http.Request) passkey.Client {
	return passkey.Client{SourceIP: remoteHost(r.RemoteAddr), UserAgent: r.UserAgent()}
}

func decodeFinish(w http.ResponseWriter, r *http.Request) (finishRequest, bool) {
	var req finishRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return req, false
	}
	return req, true
}

func (h webauthnHandlers) loginBegin(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	cer, err := h.passkeys.BeginLogin(r.Context(), clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options})
}

func (h webauthnHandlers) loginFinish(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	req, ok := decodeFinish(w, r)
	if !ok {
		return
	}
	in, err := h.passkeys.FinishLogin(r.Context(), req.CeremonyID, req.Credential, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	http.SetCookie(w, session.Cookie(in.Session.Value, in.Session.ExpiresAt, session.SecureFor(r)))
	WriteActed(w, http.StatusOK, signInView{
		Account:   in.AccountName,
		CSRFToken: in.Session.CSRFToken,
		ExpiresAt: formatTime(in.Session.ExpiresAt),
	}, in.AccountName)
}

func (h webauthnHandlers) registerBegin(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	cer, err := h.passkeys.BeginRegistration(r.Context(), p, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options}, p.Name)
}

func (h webauthnHandlers) registerFinish(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	req, ok := decodeFinish(w, r)
	if !ok {
		return
	}
	pk, err := h.passkeys.FinishRegistration(r.Context(), p, req.CeremonyID, req.Name, req.Credential, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusCreated, viewPasskey(pk), p.Name)
}

func (h webauthnHandlers) reauthBegin(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	cer, err := h.passkeys.BeginReauth(r.Context(), p, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options}, p.Name)
}

func (h webauthnHandlers) reauthFinish(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	req, ok := decodeFinish(w, r)
	if !ok {
		return
	}
	at, err := h.passkeys.Reauth(r.Context(), p, req.CeremonyID, req.Credential, clientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, reauthView{ReauthAt: formatTime(at)}, p.Name)
}

func (h webauthnHandlers) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	keys, err := h.passkeys.ListPasskeys(r.Context(), p.AccountID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	out := make([]passkeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, viewPasskey(k))
	}
	WriteData(w, http.StatusOK, out)
}

func (h webauthnHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	p, ok := h.principal(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, r, errs.With(errs.ErrNotFound, errs.Details{Field: "passkey", Reason: "no such passkey"}))
		return
	}
	if err := h.passkeys.RevokePasskey(r.Context(), p, id); err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, revokedView{ID: id, Revoked: true}, p.Name)
}

func viewPasskey(k passkey.Passkey) passkeyView {
	v := passkeyView{ID: k.ID, Name: k.Name, CreatedAt: formatTime(k.CreatedAt)}
	if !k.LastUsedAt.IsZero() {
		v.LastUsedAt = formatTime(k.LastUsedAt)
	}
	if !k.RevokedAt.IsZero() {
		v.RevokedAt = formatTime(k.RevokedAt)
	}
	return v
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}
