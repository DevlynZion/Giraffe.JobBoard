package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/issueimport"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

type fixedIssues struct{ fixedRepository }

func (fixedIssues) OpenIssues(context.Context, string, string, int) (github.IssuePage, error) {
	return github.IssuePage{Issues: []github.Issue{{Number: 3, Title: "Bug"}}}, nil
}

func (fixedIssues) AllowScheduled(context.Context) (bool, error) {
	return true, nil
}

func TestImportIssues(t *testing.T) {
	f := newBoardsFixture(t)
	path := APIPrefix + "/boards/GJ/import-issues"
	decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards", `{"key":"GJ","name":"Board"}`), http.StatusCreated)
	if rec := f.call(http.MethodPost, path, boardsAlice, "", ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("without the service = %d %s", rec.Code, rec.Body.String())
	}
	pipeline := write.New(f.store, time.Now)
	imports := issueimport.New(f.store, pipeline, f.stepUps, ticket.New(f.store, pipeline, func() int64 { return 1 }))
	hub := fixedIssues{fixedRepository{ID: 77, Owner: "Zoo", Name: "Giraffe", DefaultBranch: "main"}}
	imports.GitHub, imports.Budget = hub, hub
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Boards: f.boards, IssueImports: imports}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	if rec := f.call(http.MethodPost, path, boardsAlice, "", ""); rec.Code != http.StatusConflict {
		t.Errorf("not linked = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := f.store.Task.Writer.Exec(`UPDATE board SET repo_host = 'github.com', repo_owner = 'Zoo', repo_name = 'Giraffe', repo_github_id = 77`); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodPost, path, boardsRobot, "", ""); rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
		t.Errorf("agent = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.call(http.MethodPost, path, boardsAlice, `{"confirm_possible_secret":1}`, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad body = %d %s", rec.Code, rec.Body.String())
	}
	for i, payload := range []string{"", `{"confirm_possible_secret":true}`} {
		rec := f.admin(http.MethodPost, path, payload)
		var got struct {
			Data    map[string]any `json:"data"`
			ActedAs string         `json:"acted_as"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		confirm, isList := got.Data["needs_confirmation"].([]any)
		if rec.Code != http.StatusOK || got.ActedAs != "alice" || got.Data["board"] != "GJ" || got.Data["repository"] != "Zoo/Giraffe" ||
			got.Data["imported"] != float64(1-i) || got.Data["already_imported"] != float64(i) || got.Data["complete"] != true || !isList || len(confirm) != 0 {
			t.Errorf("import = %d %s", rec.Code, rec.Body.String())
		}
	}
}
