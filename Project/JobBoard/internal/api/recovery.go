package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	recoveryCodesPath = APIPrefix + "/recovery-codes"
	recoverPrefix     = APIPrefix + "/recover"
)

var errRecoveriesNotConfigured = errors.New("api: the recovery service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(recoveryCodesPath, issueRecoveryHandler(deps))
		h := webauthnHandlers{passkeys: deps.Passkeys}
		r.PublicPost(recoverPrefix+"/begin", h.recoverBegin)
		r.PublicPost(recoverPrefix+"/finish", h.joiningFinish((*passkey.Service).FinishRecovery))
	})
}

type issueRecoveryRequest struct {
	Account string `json:"account"`
}

type issuedRecoveryView struct {
	ID         int64  `json:"id"`
	Account    string `json:"account"`
	CreatedAt  string `json:"created_at"`
	CreatedBy  string `json:"created_by"`
	ExpiresAt  string `json:"expires_at"`
	Code       string `json:"code,omitempty"`
	RecoverURL string `json:"recover_url,omitempty"`
}

type recoverBeginRequest struct {
	Code              string `json:"code"`
	RevokeOldPasskeys *bool  `json:"revoke_old_passkeys"`
}

func issueRecoveryHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Recoveries == nil {
			WriteError(w, r, errRecoveriesNotConfigured)
			return
		}
		var req issueRecoveryRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		issued, err := deps.Recoveries.Issue(r.Context(), recovery.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
			StepUpID: StepUpID(r),
			SourceIP: remoteHost(r.RemoteAddr),
		}, req.Account)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, issuedRecoveryView{
			ID:         issued.Recovery.ID,
			Account:    issued.Recovery.Account,
			CreatedAt:  formatTime(issued.Recovery.CreatedAt),
			CreatedBy:  issued.Recovery.CreatedBy,
			ExpiresAt:  formatTime(issued.Recovery.ExpiresAt),
			Code:       issued.Code,
			RecoverURL: issued.URL,
		}, principal.Name)
	}
}

func (h webauthnHandlers) recoverBegin(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w, r) {
		return
	}
	var req recoverBeginRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	revokeOld := req.RevokeOldPasskeys == nil || *req.RevokeOldPasskeys
	cer, err := h.passkeys.BeginRecovery(r.Context(), req.Code, revokeOld, ClientOf(r))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, http.StatusOK, ceremonyView{CeremonyID: cer.ID, Options: cer.Options})
}
