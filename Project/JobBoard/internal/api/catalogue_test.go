package api

import (
	"net/http"
	"testing"
)

func TestCatalogueIsAdministeredWithStepUp(t *testing.T) {
	f := newSettingsFixture(t)
	products := APIPrefix + "/catalogue/products"
	models := products + "/aider/models"

	p := decodeActed[aiProductView](t, f.admin(http.MethodPost, products, `{"key":"aider","display_name":"Aider","detect":{"env":["AIDER"]}}`), http.StatusCreated)
	if p.Key != "aider" || p.Source != "custom" || p.State != "current" || len(p.Detect.Env) != 1 || p.UpdatedAt == "" {
		t.Errorf("added product = %+v", p)
	}
	p = decodeActed[aiProductView](t, f.admin(http.MethodPatch, products+"/aider", `{"display_name":"Aider Chat"}`), http.StatusOK)
	if p.DisplayName != "Aider Chat" || len(p.Detect.Env) != 1 {
		t.Errorf("edited product = %+v", p)
	}
	m := decodeActed[aiModelView](t, f.admin(http.MethodPost, models, `{"key":"aider-1.5","display_name":"One"}`), http.StatusCreated)
	if m.Product != "aider" || m.Key != "aider-1.5" || m.Source != "custom" || m.State != "current" {
		t.Errorf("added model = %+v", m)
	}
	m = decodeActed[aiModelView](t, f.admin(http.MethodPatch, models+"/aider-1.5", `{"display_name":"One and a half"}`), http.StatusOK)
	if m.DisplayName != "One and a half" {
		t.Errorf("edited model = %+v", m)
	}
	m = decodeActed[aiModelView](t, f.admin(http.MethodPost, models+"/aider-1.5/retire", ""), http.StatusOK)
	p = decodeActed[aiProductView](t, f.admin(http.MethodPost, products+"/aider/retire", ""), http.StatusOK)
	if m.State != "retired" || p.State != "retired" {
		t.Errorf("retired = %+v, %+v", m, p)
	}

	rec := f.call(http.MethodPost, products+"/aider/retire", boardsAlice, "", "")
	if rec.Code != http.StatusConflict {
		t.Errorf("retire again = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodPost, products, boardsRobot, `{"key":"x","display_name":"X"}`, "")
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
		t.Errorf("add by an agent = %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodPost, products, boardsAlice, "", "")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("add without a body = %d %s", rec.Code, rec.Body.String())
	}
}
