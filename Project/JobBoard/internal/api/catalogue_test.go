package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestCatalogueIsListed(t *testing.T) {
	f := newSettingsFixture(t)
	products := APIPrefix + "/catalogue/products"
	f.admin(http.MethodPost, products, `{"key":"aider","display_name":"Aider","detect":{"env":["AIDER"]}}`)
	f.admin(http.MethodPost, products, `{"key":"gone","display_name":"Gone"}`)
	f.admin(http.MethodPost, products+"/gone/retire", "")
	f.admin(http.MethodPost, products+"/aider/models", `{"key":"one","display_name":"One"}`)
	f.admin(http.MethodPost, products+"/aider/models", `{"key":"two","display_name":"Two"}`)
	f.admin(http.MethodPost, products+"/aider/models/two/retire", "")

	list := func(account, query string) []listedAIProductView {
		t.Helper()
		rec := f.call(http.MethodGet, products+query, account, "", "")
		var got struct {
			Data []listedAIProductView `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
			t.Fatalf("list = %d %s (%v)", rec.Code, rec.Body.String(), err)
		}
		return got.Data
	}
	current := list(boardsRobot, "")
	if len(current) != 1 || current[0].Key != "aider" || len(current[0].Detect.Env) != 1 || len(current[0].Models) != 1 ||
		current[0].Models[0].Key != "one" || current[0].Models[0].Product != "aider" {
		t.Errorf("current = %+v", current)
	}
	all := list(boardsAlice, "?include_retired=true")
	if len(all) != 2 || len(all[0].Models) != 2 || all[1].State != "retired" || all[1].Models == nil {
		t.Errorf("with the retired ones = %+v", all)
	}
	if rec := f.call(http.MethodGet, products+"?include_retired=maybe", boardsAlice, "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad filter = %d %s", rec.Code, rec.Body.String())
	}
}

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
