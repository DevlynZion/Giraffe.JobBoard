package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

const openNode = `{"number":12,"state":"OPEN","isDraft":true,"reviewDecision":"CHANGES_REQUESTED","headRefName":"feat/x","baseRefName":"main","isCrossRepository":true,"updatedAt":"2026-12-24T09:00:00Z","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"EXPECTED"}}}]}}`

func TestPullRequestsAsksOnceForAll(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusOK, `{"data":{"repository":{"databaseId":77,"p0":`+openNode+`,
		"p1":{"number":13,"state":"MERGED","reviewDecision":null,"commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}},
		"p2":null,"p4":{"number":15,"state":"LOCKED"},"p5":{"number":16,"state":"OPEN","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"NEW"}}}]}},
		"p6":{"number":17,"state":"OPEN","commits":{"nodes":[{"commit":{"statusCheckRollup":null}}]}},"p7":{"number":99,"state":"OPEN"}}},
		"errors":[{"type":"NOT_FOUND","path":["repository","p2"],"message":"Could not resolve to a PullRequest"},
		{"type":"FORBIDDEN","path":["repository","p6","commits","nodes",0,"commit","statusCheckRollup"],"message":"Resource not accessible by integration"}]}`)
	got, err := f.client.PullRequests(context.Background(), 77, "Zoo", "Giraffe", []int64{12, 13, 14, 1 << 40, 15, 16, 17, 18})
	if err != nil || len(got) != 8 {
		t.Fatalf("answers = %+v, %v", got, err)
	}
	first := PullRequest{Number: 12, State: "open", Draft: true, ReviewDecision: "changes_requested", Checks: "pending", HeadRef: "feat/x", BaseRef: "main", FromFork: true, UpdatedAt: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)}
	if got[0].Err != nil || got[0].PullRequest != first {
		t.Errorf("first = %+v, want %+v", got[0], first)
	}
	if got[1].Err != nil || got[1].State != "merged" || got[1].Checks != "none" || got[1].ReviewDecision != "" {
		t.Errorf("merged = %+v", got[1])
	}
	for i, want := range map[int]error{2: ErrNoPullRequest, 3: ErrNoPullRequest, 4: ErrBadAnswer, 5: ErrBadAnswer, 7: ErrBadAnswer} {
		if !errors.Is(got[i].Err, want) {
			t.Errorf("answer %d = %+v, want %v", i, got[i], want)
		}
	}
	var refused GraphQLErrors
	if !errors.As(got[6].Err, &refused) || refused.Reason() != "Resource not accessible by integration" {
		t.Errorf("without the checks permission = %+v", got[6])
	}
	if len(f.calls) != 1 || f.calls[0].URL.Path != "/graphql" {
		t.Fatalf("%d calls", len(f.calls))
	}
	var sent struct {
		Query     string
		Variables map[string]string
	}
	if err := json.Unmarshal([]byte(f.bodies[0]), &sent); err != nil {
		t.Fatal(err)
	}
	if sent.Variables["owner"] != "Zoo" || sent.Variables["name"] != "Giraffe" || !strings.Contains(sent.Query, "p1:pullRequest(number:13)") || strings.Contains(sent.Query, "p3:") {
		t.Errorf("sent %+v", sent)
	}
}

func TestPullRequestsWithoutAUsableRepository(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"missing":      {`{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"}]}`, ErrNoRepository},
		"another one":  {`{"data":{"repository":{"databaseId":78,"p0":` + openNode + `}}}`, ErrOtherRepository},
		"no ID":        {`{"data":{"repository":{"p0":` + openNode + `}}}`, ErrBadAnswer},
		"no data":      {`{"data":null}`, ErrBadAnswer},
		"not JSON":     {`<html>`, ErrBadAnswer},
		"cut off":      {`{"data":{"repository":{"databaseId":77`, ErrBadAnswer},
		"other fields": {`{"data":{"repository":[]}}`, ErrBadAnswer},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.respond = answerWith(http.StatusOK, tc.body)
			if got, err := f.client.PullRequests(context.Background(), 77, "Zoo", "Giraffe", []int64{12}); !errors.Is(err, tc.want) || got != nil {
				t.Errorf("= %+v, %v, want %v", got, err, tc.want)
			}
		})
	}
	f := newFixture(t)
	f.respond = answerWith(http.StatusOK, `{"data":null,"errors":[{"message":"Something went wrong"}]}`)
	var failed GraphQLErrors
	if _, err := f.client.PullRequests(context.Background(), 77, "Zoo", "Giraffe", []int64{12}); !errors.As(err, &failed) {
		t.Errorf("a failed query = %v", err)
	}
}

func TestPullRequestsSendsNothingItNeedNot(t *testing.T) {
	f := newFixture(t)
	got, err := f.client.PullRequests(context.Background(), 77, "Zoo", "Giraffe", []int64{1 << 31})
	if err != nil || !errors.Is(got[0].Err, ErrNoPullRequest) {
		t.Errorf("an impossible number = %+v, %v", got, err)
	}
	if _, err := f.client.PullRequests(context.Background(), 77, "Zoo", "Giraffe", make([]int64, MaxPullRequests+1)); err == nil {
		t.Error("too many pull requests: want an error")
	}
	if len(f.calls) != 0 {
		t.Errorf("%d calls", len(f.calls))
	}
}
