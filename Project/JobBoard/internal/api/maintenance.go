package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	instancePath    = APIPrefix + "/instance"
	maintenancePath = instancePath + "/maintenance"
)

var errMaintenanceNotConfigured = errors.New("api: maintenance mode is not configured")

var maintenanceWrites = map[string]bool{
	http.MethodPost + " " + maintenancePath:                               true,
	http.MethodPost + " " + APIPrefix + "/sessions/{public_id}/heartbeat": true,
	http.MethodPost + " " + webauthnPrefix + "/login/begin":               true,
	http.MethodPost + " " + webauthnPrefix + "/login/finish":              true,
	http.MethodPost + " " + webauthnPrefix + "/reauth/begin":              true,
	http.MethodPost + " " + webauthnPrefix + "/reauth/finish":             true,
}

func allowedInMaintenance(rt Route) bool {
	return maintenanceWrites[rt.Method+" "+rt.Pattern]
}

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(instancePath, instanceHandler(deps))
		r.Post(maintenancePath, maintenanceHandler(deps))
	})
}

type maintenanceRequest struct {
	On *bool `json:"on"`
}

func instanceCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Maintenance == nil {
		WriteError(w, r, errMaintenanceNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func instanceHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := instanceCaller(w, r, deps); !ok {
			return
		}
		status, err := deps.Maintenance.Status(r.Context())
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, status)
	}
}

func maintenanceHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := instanceCaller(w, r, deps)
		if !ok {
			return
		}
		var req maintenanceRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if req.On == nil {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "on", Reason: "must be true or false"}))
			return
		}
		status, err := deps.Maintenance.Set(r.Context(), boardActor(r, principal, raw), *req.On)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, status, principal.Name)
	}
}
