package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

var errSettingsNotConfigured = errors.New("api: the settings service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(APIPrefix+"/settings", settingsHandler(deps, listInstanceSettings))
		r.Put(APIPrefix+"/settings/{setting}", settingsHandler(deps, setInstanceSetting))
		r.Get(APIPrefix+"/boards/{key}/settings", settingsHandler(deps, listBoardSettings))
		r.Put(APIPrefix+"/boards/{key}/settings/{setting}", settingsHandler(deps, setBoardSetting))
		r.Delete(APIPrefix+"/boards/{key}/settings/{setting}", settingsHandler(deps, removeBoardSetting))
	})
}

type setSettingRequest struct {
	Value json.RawMessage `json:"value"`
}

type settingsCall func(w http.ResponseWriter, r *http.Request, s *settings.Service, p auth.Principal) error

func settingsHandler(deps Deps, call settingsCall) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Settings == nil {
			WriteError(w, r, errSettingsNotConfigured)
			return
		}
		if err := call(w, r, deps.Settings, principal); err != nil {
			WriteError(w, r, err)
		}
	}
}

func listInstanceSettings(w http.ResponseWriter, r *http.Request, s *settings.Service, _ auth.Principal) error {
	values, err := s.ListInstance(r.Context())
	if err != nil {
		return err
	}
	WriteData(w, http.StatusOK, values)
	return nil
}

func listBoardSettings(w http.ResponseWriter, r *http.Request, s *settings.Service, p auth.Principal) error {
	values, err := s.ListBoard(r.Context(), p.AccountID, r.PathValue("key"))
	if err != nil {
		return err
	}
	WriteData(w, http.StatusOK, values)
	return nil
}

func setInstanceSetting(w http.ResponseWriter, r *http.Request, s *settings.Service, p auth.Principal) error {
	raw, value, err := settingValue(r)
	if err != nil {
		return err
	}
	saved, err := s.SetInstance(r.Context(), boardActor(r, p, raw), r.PathValue("setting"), value)
	if err != nil {
		return err
	}
	WriteActed(w, http.StatusOK, saved, p.Name)
	return nil
}

func setBoardSetting(w http.ResponseWriter, r *http.Request, s *settings.Service, p auth.Principal) error {
	raw, value, err := settingValue(r)
	if err != nil {
		return err
	}
	saved, err := s.SetBoard(r.Context(), boardActor(r, p, raw), r.PathValue("key"), r.PathValue("setting"), value)
	if err != nil {
		return err
	}
	WriteActed(w, http.StatusOK, saved, p.Name)
	return nil
}

func removeBoardSetting(w http.ResponseWriter, r *http.Request, s *settings.Service, p auth.Principal) error {
	raw, err := readBody(r)
	if err != nil {
		return err
	}
	left, err := s.RemoveBoard(r.Context(), boardActor(r, p, raw), r.PathValue("key"), r.PathValue("setting"))
	if err != nil {
		return err
	}
	WriteActed(w, http.StatusOK, left, p.Name)
	return nil
}

func settingValue(r *http.Request) ([]byte, json.RawMessage, error) {
	var req setSettingRequest
	raw, err := decodeBody(r, &req)
	if err != nil {
		return nil, nil, err
	}
	if len(req.Value) == 0 {
		return nil, nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: "value", Reason: "must be given"})
	}
	return raw, req.Value, nil
}
