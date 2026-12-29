package github

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestOpenIssuesLeavesOutPullRequests(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusOK, `[{"number":3,"title":"Bug","body":"It breaks","labels":[{"name":"bug"},{"name":"good first issue"}]},
		{"number":4,"title":"A change","pull_request":{"url":"https://api.github.com/repos/Zoo/Giraffe/pulls/4"}},
		{"number":5,"title":"No text","body":null,"labels":[],"pull_request":null}]`)
	got, err := f.client.OpenIssues(context.Background(), "Zoo", "Giraffe", 2)
	want := IssuePage{Issues: []Issue{{Number: 3, Title: "Bug", Body: "It breaks", Labels: []string{"bug", "good first issue"}}, {Number: 5, Title: "No text"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("OpenIssues = %+v, %v, want %+v", got, err, want)
	}
	if len(f.calls) != 1 || f.calls[0].URL.String() != "/repos/Zoo/Giraffe/issues?state=open&sort=created&direction=asc&per_page=100&page=2" {
		t.Errorf("%d calls, first %s", len(f.calls), f.calls[0].URL)
	}
}

func TestAFullPageOfPullRequestsHasMore(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusOK, "["+strings.Repeat(`{"number":1,"pull_request":{}},`, IssuesPerPage-1)+`{"number":2,"pull_request":{}}]`)
	got, err := f.client.OpenIssues(context.Background(), "Zoo", "Giraffe", 1)
	if err != nil || !got.More || len(got.Issues) != 0 {
		t.Errorf("OpenIssues = %+v, %v", got, err)
	}
}

func TestOpenIssuesRefusesAnUnusableAnswer(t *testing.T) {
	f := newFixture(t)
	for _, body := range []string{`{}`, `<html>`, `[{"title":"No number"}]`} {
		f.respond = answerWith(http.StatusOK, body)
		if got, err := f.client.OpenIssues(context.Background(), "Zoo", "Giraffe", 1); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s gives %+v, %v", body, got, err)
		}
	}
}
