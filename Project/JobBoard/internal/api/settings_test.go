package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const boardSettingsPath = APIPrefix + "/boards/GJ/settings"

func newSettingsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 3, 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	pipeline := write.New(f.store, time.Now)
	values := settings.New(f.store, pipeline)
	values.ConfirmWith(f.stepUps)
	cat := catalogue.New(f.store, pipeline)
	cat.ConfirmWith(f.stepUps)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Settings: values, Catalogue: cat}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func decodeActed[T any](t *testing.T, rec *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var b struct {
		Data    T      `json:"data"`
		ActedAs string `json:"acted_as"`
	}
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.ActedAs != "alice" {
		t.Errorf("acted_as = %q, want alice", b.ActedAs)
	}
	return b.Data
}

func (f *boardsFixture) setting(path, account, key string) string {
	f.t.Helper()
	rec := f.call(http.MethodGet, path, account, "", "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
	}
	var b struct {
		Data []settings.Value `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		f.t.Fatal(err)
	}
	for _, v := range b.Data {
		if v.Key == key {
			return string(v.Value) + " " + string(v.Source)
		}
	}
	return ""
}

func TestSettingsAreReadWithTheirSourceAndChangedWithStepUp(t *testing.T) {
	f := newSettingsFixture(t)
	const key = settings.StaleTimeout
	want := func(path, value string) {
		t.Helper()
		if got := f.setting(path, boardsRobot, key); got != value {
			t.Errorf("%s from %s = %q, want %q", key, path, got, value)
		}
	}
	instance := APIPrefix + "/settings"
	want(instance, "1800000 default")
	want(boardSettingsPath, "1800000 default")

	v := decodeActed[settings.Value](t, f.admin(http.MethodPut, instance+"/"+key, `{"value":2400000}`), http.StatusOK)
	if v.Key != key || string(v.Value) != "2400000" || v.Source != settings.SourceInstance {
		t.Errorf("instance answer = %+v", v)
	}
	want(boardSettingsPath, "2400000 instance")

	decodeActed[settings.Value](t, f.admin(http.MethodPut, boardSettingsPath+"/"+key, `{"value":3600000}`), http.StatusOK)
	want(boardSettingsPath, "3600000 board")
	want(instance, "2400000 instance")

	v = decodeActed[settings.Value](t, f.admin(http.MethodDelete, boardSettingsPath+"/"+key, ""), http.StatusOK)
	if string(v.Value) != "2400000" || v.Source != settings.SourceInstance {
		t.Errorf("answer after the removal = %+v", v)
	}
	want(boardSettingsPath, "2400000 instance")
}

func TestSettingsRefusals(t *testing.T) {
	f := newSettingsFixture(t)
	instance := APIPrefix + "/settings/"
	board := boardSettingsPath + "/"
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code, field                          string
	}{
		{"agent sets instance", http.MethodPut, instance + "backup_keep", boardsRobot, `{"value":3}`, http.StatusForbidden, "forbidden", ""},
		{"agent sets board", http.MethodPut, board + "review_model", boardsRobot, `{"value":"agent"}`, http.StatusForbidden, "forbidden", ""},
		{"agent removes", http.MethodDelete, board + "review_model", boardsRobot, "", http.StatusForbidden, "forbidden", ""},
		{"no value", http.MethodPut, instance + "backup_keep", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input", "value"},
		{"wrong type", http.MethodPut, instance + "backup_keep", boardsAlice, `{"value":"3"}`, http.StatusBadRequest, "invalid_input", "backup_keep"},
		{"unknown setting", http.MethodPut, instance + "nope", boardsAlice, `{"value":3}`, http.StatusBadRequest, "invalid_input", "nope"},
		{"invalid combination", http.MethodPut, instance + "heartbeat_interval_ms", boardsAlice, `{"value":600000}`, http.StatusBadRequest, "invalid_input", "heartbeat_interval_ms"},
		{"nothing to remove", http.MethodDelete, board + "review_model", boardsAlice, "", http.StatusConflict, "conflict", "review_model"},
		{"not a member reads", http.MethodGet, boardSettingsPath, boardsBob, "", http.StatusNotFound, "not_found", "board"},
		{"not a member sets", http.MethodPut, board + "review_model", boardsBob, `{"value":"agent"}`, http.StatusNotFound, "not_found", "board"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, c.path, c.account, c.payload, "")
			e := decodeErr(t, rec)
			field, _ := e.Error.Details["field"].(string)
			if rec.Code != c.status || e.Error.Code != c.code || field != c.field {
				t.Errorf("answer = %d %s, want %d %s on %q", rec.Code, rec.Body.String(), c.status, c.code, c.field)
			}
		})
	}
}

func TestPolicyChangeHasTheNetworkSource(t *testing.T) {
	f := newSettingsFixture(t)
	decodeActed[settings.Value](t, f.admin(http.MethodPut, boardSettingsPath+"/policy_agents_approve_ready", `{"value":true}`), http.StatusOK)
	var source string
	if err := f.store.Security.Reader.QueryRow(`SELECT source_ip FROM security_event WHERE event = 'policy.change'`).Scan(&source); err != nil {
		t.Fatal(err)
	}
	if source != "192.0.2.1" {
		t.Errorf("source_ip = %q, want the address of the request", source)
	}
}

func TestSettingsWithoutServiceIsInternal(t *testing.T) {
	h, err := buildHandler(quietLogger(), Deps{}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	headers := map[string]string{testAccountHeader: boardsAlice, HeaderIdempotencyKey: "k"}
	for method, path := range map[string]string{http.MethodGet: "/settings", http.MethodPost: "/catalogue/products"} {
		if rec := do(t, h, method, APIPrefix+path, nil, headers); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s %s = %d, want 500", method, path, rec.Code)
		}
	}
}
