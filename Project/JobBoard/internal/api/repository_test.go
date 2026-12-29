package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
)

type fixedRepository github.Repository

func (r fixedRepository) Repository(context.Context, string, string) (github.Repository, error) {
	return github.Repository(r), nil
}

func TestLinkAndUnlinkABoardRepository(t *testing.T) {
	f := newBoardsFixture(t)
	path := APIPrefix + "/boards/GJ/repository"
	decodeBoard(t, f.admin(http.MethodPost, APIPrefix+"/boards", `{"key":"GJ","name":"Board"}`), http.StatusCreated)
	if rec := f.call(http.MethodPut, path, boardsAlice, `{"owner":"zoo","name":"giraffe"}`, ""); rec.Code != http.StatusConflict {
		t.Errorf("without a GitHub App = %d %s", rec.Code, rec.Body.String())
	}
	f.boards.Repositories = fixedRepository{ID: 77, Owner: "Zoo", Name: "Giraffe", DefaultBranch: "trunk"}
	if _, err := f.store.Task.Writer.Exec(`UPDATE board SET next_ticket_number = 2`); err != nil {
		t.Fatal(err)
	}
	if rec := f.call(http.MethodPut, path, boardsRobot, `{"owner":"zoo","name":"giraffe"}`, ""); rec.Code != http.StatusForbidden || decodeErr(t, rec).Error.Code != "forbidden" {
		t.Errorf("agent = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.call(http.MethodPut, path, boardsAlice, `{"name":"giraffe"}`, ""); rec.Code != http.StatusBadRequest || decodeErr(t, rec).Error.Details["field"] != "owner" {
		t.Errorf("no owner = %d %s", rec.Code, rec.Body.String())
	}
	rec := f.admin(http.MethodPut, path, `{"owner":"zoo","name":"giraffe"}`)
	linked := decodeBoard(t, rec, http.StatusOK)
	var extra struct {
		Data struct {
			Branch string `json:"repository_default_branch"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &extra); err != nil {
		t.Fatal(err)
	}
	if linked.ActedAs != "alice" || linked.Data.Key != "GJ" || linked.Data.Repository != "Zoo/Giraffe" || linked.Data.DefaultBranch != "main" || extra.Data.Branch != "trunk" {
		t.Errorf("linked = %s", rec.Body.String())
	}
	if got := decodeBoard(t, f.admin(http.MethodDelete, path, ""), http.StatusOK); got.Data.Repository != "" || got.Data.DefaultBranch != "main" {
		t.Errorf("unlinked = %+v", got)
	}
	if rec := f.call(http.MethodDelete, path, boardsAlice, "", ""); rec.Code != http.StatusConflict {
		t.Errorf("unlink twice = %d %s", rec.Code, rec.Body.String())
	}
}
