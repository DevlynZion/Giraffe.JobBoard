package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

type tokensFixture struct {
	*boardsFixture
	tokens *token.Service
}

func newTokensFixture(t *testing.T) *tokensFixture {
	t.Helper()
	f := &tokensFixture{boardsFixture: newBoardsFixture(t)}
	f.tokens = token.NewService(f.store, nil)
	svc := account.NewTokens(f.store, write.New(f.store, time.Now), f.tokens, f.stepUps)
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, AccountTokens: svc}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func (f *tokensFixture) issue(accountID int64) token.Issued {
	f.t.Helper()
	issued, err := f.tokens.Issue(context.Background(), accountID, "cli", time.Time{}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return issued
}

func tokenAnswer[T any](t *testing.T, rec *httptest.ResponseRecorder, status int, actedAs string) T {
	t.Helper()
	var b struct {
		Data    T      `json:"data"`
		ActedAs string `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || rec.Code != status || b.ActedAs != actedAs {
		t.Fatalf("status %d, body %s, want %d acted as %q", rec.Code, rec.Body.String(), status, actedAs)
	}
	return b.Data
}

func tokenPath(id int64) string {
	return "/" + strconv.FormatInt(id, 10)
}

func TestListAndRevokeOwnTokensOverHTTP(t *testing.T) {
	f := newTokensFixture(t)
	issued := f.issue(3)
	list := tokenAnswer[[]tokenView](t, f.call(http.MethodGet, tokensPath, boardsRobot, "", ""), http.StatusOK, "")
	if len(list) != 1 || list[0].ID != issued.ID || list[0].Label != "cli" || list[0].Hint != issued.Hint || list[0].CreatedAt == "" || list[0].LastUsedAt != "" || list[0].ExpiresAt != "" {
		t.Fatalf("list = %+v", list)
	}
	if got := tokenAnswer[revokedTokenView](t, f.call(http.MethodDelete, tokensPath+tokenPath(issued.ID), boardsRobot, "", ""), http.StatusOK, "robot"); got.ID != issued.ID {
		t.Errorf("revoked = %+v", got)
	}
	if rec := f.call(http.MethodGet, tokensPath, boardsRobot, "", ""); len(tokenAnswer[[]tokenView](t, rec, http.StatusOK, "")) != 0 {
		t.Errorf("list after revoke = %s", rec.Body.String())
	}
}

func TestTokensOfOthersNeedStepUpOverHTTP(t *testing.T) {
	f := newTokensFixture(t)
	issued := f.issue(3)
	path := APIPrefix + "/accounts/robot/tokens"
	if list := tokenAnswer[[]tokenView](t, f.admin(http.MethodGet, path, ""), http.StatusOK, ""); len(list) != 1 || list[0].ID != issued.ID {
		t.Fatalf("list = %+v", list)
	}
	tokenAnswer[revokedTokenView](t, f.admin(http.MethodDelete, path+tokenPath(issued.ID), ""), http.StatusOK, "alice")
	if _, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: issued.Token}); err == nil {
		t.Error("the revoked token still works")
	}
}

func TestCreateTokenOverHTTP(t *testing.T) {
	f := newTokensFixture(t)
	created := tokenAnswer[newTokenView](t, f.admin(http.MethodPost, tokensPath, `{"label":"backup","expires_at":"2999-01-31T02:00:00+02:00"}`), http.StatusCreated, "alice")
	if created.Label != "backup" || created.ExpiresAt != "2999-01-31T00:00:00Z" || created.Hint != token.Hint(created.Token) {
		t.Errorf("created = %+v", created)
	}
	p, err := f.tokens.Authenticate(context.Background(), token.Presented{Token: created.Token})
	if err != nil || p.Name != "alice" {
		t.Errorf("authenticate: %+v, %v", p, err)
	}
}

func TestWhoAmIOverHTTP(t *testing.T) {
	f := newTokensFixture(t)
	if _, err := f.store.Task.Writer.Exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Board', 1, 1); INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 3, 1); INSERT INTO worktree (worktree_uid, account_id, board_id, enrolled_at) VALUES ('w_8f3k', 3, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	rec := f.call(http.MethodGet, whoAmIPath, boardsRobot, "", "")
	if want := `{"data":{"account":"robot","kind":"agent","boards":["GJ"],"worktree_uid":"w_8f3k"}}`; rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
		t.Errorf("status %d, body %q, want %q", rec.Code, rec.Body.String(), want)
	}
}

func TestTokenRefusalsOverHTTP(t *testing.T) {
	f := newTokensFixture(t)
	bobs := f.issue(2)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent creates", http.MethodPost, tokensPath, boardsRobot, `{"label":"x"}`, http.StatusForbidden},
		{"no label", http.MethodPost, tokensPath, boardsAlice, `{}`, http.StatusBadRequest},
		{"bad expiry", http.MethodPost, tokensPath, boardsAlice, `{"label":"x","expires_at":"tomorrow"}`, http.StatusBadRequest},
		{"zero expiry", http.MethodPost, tokensPath, boardsAlice, `{"label":"x","expires_at":"0001-01-01T00:00:00Z"}`, http.StatusBadRequest},
		{"zero expiry in another zone", http.MethodPost, tokensPath, boardsAlice, `{"label":"x","expires_at":"0001-01-01T02:00:00+02:00"}`, http.StatusBadRequest},
		{"zero expiry once rounded", http.MethodPost, tokensPath, boardsAlice, `{"label":"x","expires_at":"0001-01-01T00:00:00.0005Z"}`, http.StatusBadRequest},
		{"bad JSON", http.MethodPost, tokensPath, boardsAlice, `{`, http.StatusBadRequest},
		{"other's token as own", http.MethodDelete, tokensPath + tokenPath(bobs.ID), boardsAlice, "", http.StatusNotFound},
		{"bad token ID", http.MethodDelete, tokensPath + "/x", boardsAlice, "", http.StatusNotFound},
		{"agent lists others", http.MethodGet, APIPrefix + "/accounts/bob/tokens", boardsRobot, "", http.StatusForbidden},
		{"agent revokes others", http.MethodDelete, APIPrefix + "/accounts/bob/tokens" + tokenPath(bobs.ID), boardsRobot, "", http.StatusForbidden},
		{"no caller", http.MethodGet, whoAmIPath, "", "", http.StatusUnauthorized},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, c.path, c.account, c.payload, "")
			if rec.Code != c.status || decodeErr(t, rec).Error.Code == "step_up_required" {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestTokensWithoutServiceAreInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	for _, path := range []string{whoAmIPath, tokensPath, APIPrefix + "/accounts/bob/tokens"} {
		if rec := do(t, h, http.MethodGet, path, nil, nil); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s: status = %d, want 500", path, rec.Code)
		}
	}
}
