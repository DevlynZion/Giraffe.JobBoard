package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	enrollPath                = APIPrefix + "/enroll"
	enrollCheckPath           = enrollPath + "/check"
	enrollmentCredentialsPath = APIPrefix + "/boards/{key}/enrollment-credentials"
)

var errEnrollmentNotConfigured = errors.New("api: the enrollment service is not configured")

func init() {
	Register(func(r *Router) {
		h := enrollmentHandlers{enrollments: r.Deps().Enrollments}
		r.Get(enrollmentCredentialsPath, h.list)
		r.Post(enrollmentCredentialsPath, h.create)
		r.Delete(enrollmentCredentialsPath+"/{id}", h.revoke)
		r.PublicPost(enrollPath, h.enroll)
		r.PublicPost(enrollCheckPath, h.check)
	})
}

type enrollmentHandlers struct {
	enrollments *enroll.Service
}

type createEnrollmentCredentialRequest struct {
	LifetimeSeconds *int64 `json:"lifetime_seconds"`
	MaxUses         *int64 `json:"max_uses"`
}

type enrollRequest struct {
	Credential     string `json:"credential"`
	AgentName      string `json:"agent_name"`
	ProductKey     string `json:"product_key"`
	WorktreeFolder string `json:"worktree_folder"`
}

type checkEnrollmentRequest struct {
	Credential string `json:"credential"`
}

type checkedEnrollmentView struct {
	Board     string `json:"board"`
	Status    string `json:"status"`
	ExpiresAt string `json:"expires_at"`
	MaxUses   int64  `json:"max_uses"`
	UseCount  int64  `json:"use_count"`
}

type enrollmentCredentialView struct {
	ID        int64  `json:"id"`
	Board     string `json:"board"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
	CreatedBy string `json:"created_by,omitempty"`
	ExpiresAt string `json:"expires_at"`
	MaxUses   int64  `json:"max_uses"`
	UseCount  int64  `json:"use_count"`
	RevokedAt string `json:"revoked_at,omitempty"`
	RevokedBy string `json:"revoked_by,omitempty"`
}

type issuedEnrollmentCredentialView struct {
	enrollmentCredentialView
	Credential string `json:"credential,omitempty"`
}

type enrolledView struct {
	Account     string `json:"account"`
	WorktreeUID string `json:"worktree_uid"`
	Token       string `json:"token"`
}

func viewEnrollmentCredential(c enroll.Credential) enrollmentCredentialView {
	v := enrollmentCredentialView{
		ID:        c.ID,
		Board:     c.Board,
		Status:    string(c.Status),
		CreatedAt: formatTime(c.CreatedAt),
		CreatedBy: c.CreatedBy,
		ExpiresAt: formatTime(c.ExpiresAt),
		MaxUses:   c.MaxUses,
		UseCount:  c.UseCount,
		RevokedBy: c.RevokedBy,
	}
	if !c.RevokedAt.IsZero() {
		v.RevokedAt = formatTime(c.RevokedAt)
	}
	return v
}

func (h enrollmentHandlers) caller(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if h.enrollments == nil {
		WriteError(w, r, errEnrollmentNotConfigured)
		return auth.Principal{}, false
	}
	return p, true
}

func enrollmentActor(r *http.Request, p auth.Principal, body []byte) enroll.Actor {
	return enroll.Actor{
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

func (h enrollmentHandlers) list(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	list, err := h.enrollments.List(r.Context(), p, r.PathValue("key"))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	views := make([]enrollmentCredentialView, 0, len(list))
	for _, c := range list {
		views = append(views, viewEnrollmentCredential(c))
	}
	WriteData(w, http.StatusOK, views)
}

func (h enrollmentHandlers) create(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	var req createEnrollmentCredentialRequest
	raw, err := decodeBody(r, &req)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	issued, err := h.enrollments.Create(r.Context(), enrollmentActor(r, p, raw), r.PathValue("key"), enroll.Options{LifetimeSeconds: req.LifetimeSeconds, MaxUses: req.MaxUses})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusCreated, issuedEnrollmentCredentialView{
		enrollmentCredentialView: viewEnrollmentCredential(issued.Credential),
		Credential:               issued.Secret,
	}, p.Name)
}

func (h enrollmentHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		WriteError(w, r, errs.With(errs.ErrNotFound, errs.Details{Field: "enrollment_credential", Reason: "no such enrollment credential"}))
		return
	}
	raw, err := readBody(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	revoked, err := h.enrollments.Revoke(r.Context(), enrollmentActor(r, p, raw), r.PathValue("key"), id)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, viewEnrollmentCredential(revoked), p.Name)
}

func (h enrollmentHandlers) enroll(w http.ResponseWriter, r *http.Request) {
	if h.enrollments == nil {
		WriteError(w, r, errEnrollmentNotConfigured)
		return
	}
	var req enrollRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	enrolled, err := h.enrollments.Enroll(r.Context(), enroll.Request{
		Secret:     req.Credential,
		AgentName:  req.AgentName,
		ProductKey: req.ProductKey,
		Folder:     req.WorktreeFolder,
		SourceIP:   remoteHost(r.RemoteAddr),
	})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusCreated, enrolledView{Account: enrolled.Account, WorktreeUID: enrolled.WorktreeUID, Token: enrolled.Token}, enrolled.Account)
}

func (h enrollmentHandlers) check(w http.ResponseWriter, r *http.Request) {
	if h.enrollments == nil {
		WriteError(w, r, errEnrollmentNotConfigured)
		return
	}
	var req checkEnrollmentRequest
	if err := DecodeJSON(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	c, err := h.enrollments.Check(r.Context(), req.Credential, remoteHost(r.RemoteAddr))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, http.StatusOK, checkedEnrollmentView{
		Board:     c.Board,
		Status:    string(c.Status),
		ExpiresAt: formatTime(c.ExpiresAt),
		MaxUses:   c.MaxUses,
		UseCount:  c.UseCount,
	})
}
