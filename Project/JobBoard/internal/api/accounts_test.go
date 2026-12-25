package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newAccountsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	accounts := account.NewAdmin(f.store, write.New(f.store, time.Now), f.stepUps)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Accounts: accounts}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func TestAccountsOverHTTP(t *testing.T) {
	f := newAccountsFixture(t)
	const active = `{"id":1,"name":"alice","kind":"human","state":"active","created_at":"1970-01-01T00:00:00.001Z"},{"id":2,"name":"bob","kind":"human","state":"active","created_at":"1970-01-01T00:00:00.001Z"}`
	rec := f.admin(http.MethodPost, accountsPath+"/robot/disable", `{"reason":"gone"}`)
	const disabled = `{"id":3,"name":"robot","kind":"agent","state":"disabled","created_at":"1970-01-01T00:00:00.001Z","disabled_at":"`
	if got := rec.Body.String(); rec.Code != http.StatusOK || !strings.HasPrefix(got, `{"data":`+disabled) || !strings.HasSuffix(got, `","disabled_by":"alice","disabled_reason":"gone"},"acted_as":"alice"}`+"\n") {
		t.Errorf("disable: %d %s", rec.Code, got)
	}
	rec = f.call(http.MethodGet, accountsPath, boardsAlice, "", "")
	if want := `{"data":[` + active + "]}\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("list: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodGet, accountsPath+"?include_disabled=true", boardsAlice, "", "")
	if !strings.HasPrefix(rec.Body.String(), `{"data":[`+active+","+disabled) {
		t.Errorf("list with disabled: %d %s", rec.Code, rec.Body.String())
	}
	first, second, _ := strings.Cut(active, `,{"id":2`)
	rec = f.call(http.MethodGet, accountsPath+"?limit=1", boardsAlice, "", "")
	if want := `{"data":[` + first + `],"next_cursor":"YWxpY2U"}` + "\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("first page: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.call(http.MethodGet, accountsPath+"?limit=1&cursor=YWxpY2U", boardsAlice, "", "")
	if want := `{"data":[{"id":2` + second + "]}\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("last page: %d %s", rec.Code, rec.Body.String())
	}
	rec = f.admin(http.MethodPost, accountsPath+"/robot/enable", "")
	if want := `{"data":{"id":3,"name":"robot","kind":"agent","state":"active","created_at":"1970-01-01T00:00:00.001Z"},"acted_as":"alice"}` + "\n"; rec.Code != http.StatusOK || rec.Body.String() != want {
		t.Errorf("enable: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAccountRefusalsOverHTTP(t *testing.T) {
	f := newAccountsFixture(t)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent lists", http.MethodGet, accountsPath, boardsRobot, "", http.StatusForbidden},
		{"agent disables", http.MethodPost, accountsPath + "/bob/disable", boardsRobot, `{}`, http.StatusForbidden},
		{"agent enables", http.MethodPost, accountsPath + "/bob/enable", boardsRobot, "", http.StatusForbidden},
		{"no caller", http.MethodGet, accountsPath, "", "", http.StatusUnauthorized},
		{"bad filter", http.MethodGet, accountsPath + "?include_disabled=maybe", boardsAlice, "", http.StatusBadRequest},
		{"bad JSON", http.MethodPost, accountsPath + "/bob/disable", boardsAlice, `{`, http.StatusBadRequest},
		{"unknown account", http.MethodPost, accountsPath + "/nobody/disable", boardsAlice, `{}`, http.StatusNotFound},
		{"already active", http.MethodPost, accountsPath + "/bob/enable", boardsAlice, "", http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, c.path, c.account, c.payload, "")
			if rec.Code != c.status || decodeErr(t, rec).Error.Code == "step_up_required" {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestAccountListRefusesABadPage(t *testing.T) {
	f := newAccountsFixture(t)
	for _, query := range []string{"limit=0", "limit=201", "cursor=!"} {
		rec := f.call(http.MethodGet, accountsPath+"?"+query, boardsAlice, "", "")
		if rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Code != "invalid_input" {
			t.Errorf("%s: %d %s, want invalid_input", query, rec.Code, rec.Body.String())
		}
	}
}

func TestAccountsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, accountsPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
