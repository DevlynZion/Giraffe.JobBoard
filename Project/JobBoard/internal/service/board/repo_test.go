package board

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

type fakeGitHub struct {
	repo  github.Repository
	err   error
	asked []string
}

func (g *fakeGitHub) Repository(_ context.Context, owner, name string) (github.Repository, error) {
	g.asked = append(g.asked, owner+"/"+name)
	return g.repo, g.err
}

func newRepoFixture(t *testing.T) (*fixture, *fakeGitHub) {
	t.Helper()
	f := newFixture(t)
	hub := &fakeGitHub{repo: github.Repository{ID: 77, Owner: "Zoo", Name: "Giraffe", DefaultBranch: "trunk"}}
	f.svc.Repositories = hub
	f.create("GJ", "Giraffe", "")
	return f, hub
}

func (f *fixture) link(name, description string) (Linked, error) {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.svc.LinkRepository(ctx, f.actor(f.alice, ""), "GJ", "zoo", name)
	if contract.CodeOf(err) != contract.StepUpRequired {
		return Linked{}, err
	}
	id := f.approve(err)
	shown, err := f.stepUps.Get(ctx, f.alice.AccountID, id)
	if err != nil {
		f.t.Fatal(err)
	}
	if shown.Action != "board.link_repository" || shown.Description != description {
		f.t.Errorf("%s shows %q, want %q", shown.Action, shown.Description, description)
	}
	return f.svc.LinkRepository(ctx, f.actor(f.alice, id), "GJ", "zoo", name)
}

func (f *fixture) mustLink(name, description string) Linked {
	f.t.Helper()
	got, err := f.link(name, description)
	if err != nil {
		f.t.Fatalf("link %s: %v", name, err)
	}
	return got
}

func (f *fixture) wantRow(host, owner, name string, id int64, branch string) {
	f.t.Helper()
	n := f.count(`SELECT COUNT(*) FROM board WHERE key = 'GJ' AND repo_host IS ? AND repo_owner IS ? AND repo_name IS ? AND repo_github_id IS ? AND default_branch = ?`,
		host, owner, name, id, branch)
	if n != 1 {
		f.t.Errorf("the board is not linked to %s/%s/%s (%d) with branch %s", host, owner, name, id, branch)
	}
}

func TestLinkRecordsTheRepositoryAndItsDefaultBranch(t *testing.T) {
	f, hub := newRepoFixture(t)
	got := f.mustLink("giraffe", "Link board GJ to the GitHub repository Zoo/Giraffe and change the board's default branch from main to trunk")
	if got.Board.Repository != "Zoo/Giraffe" || got.Board.RepositoryID != 77 || got.Board.DefaultBranch != "trunk" || got.RepositoryDefaultBranch != "trunk" {
		t.Errorf("linked = %+v", got)
	}
	f.wantRow("github.com", "Zoo", "Giraffe", 77, "trunk")
	if len(hub.asked) != 1 || hub.asked[0] != "zoo/giraffe" {
		t.Errorf("GitHub was asked for %q, want one question, before the confirmation", hub.asked)
	}
	for field, value := range map[string]string{"repository": `"Zoo/Giraffe"`, "default_branch": `"trunk"`} {
		if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'board.link_repository' AND field = ? AND new_value = ?`, field, value); n != 1 {
			t.Errorf("%d history entries for %s, want 1", n, field)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE change = '{"default_branch":"trunk","repository":"Zoo/Giraffe"}'`); n != 1 {
		t.Errorf("%d board events, want 1", n)
	}
	_, err := f.link("giraffe", "")
	wantCode(t, err, contract.Conflict)
}

func TestLinkOnlyShowsTheDefaultBranchOnceTheBoardHadATicket(t *testing.T) {
	f, _ := newRepoFixture(t)
	f.exec(`UPDATE board SET next_ticket_number = 2`)
	got := f.mustLink("giraffe", "Link board GJ to the GitHub repository Zoo/Giraffe. The repository's default branch is trunk; the board keeps main, because it already had tickets")
	if got.Board.DefaultBranch != "main" || got.RepositoryDefaultBranch != "trunk" {
		t.Errorf("linked = %+v", got)
	}
	f.wantRow("github.com", "Zoo", "Giraffe", 77, "main")
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE field = 'default_branch'`); n != 0 {
		t.Error("a default branch change is in the history")
	}
}

func TestATicketCreatedAfterTheApprovalStopsTheBranchChange(t *testing.T) {
	f, _ := newRepoFixture(t)
	_, err := f.svc.LinkRepository(context.Background(), f.actor(f.alice, ""), "GJ", "zoo", "giraffe")
	id := f.approve(err)
	f.exec(`UPDATE board SET next_ticket_number = 2`)
	_, err = f.svc.LinkRepository(context.Background(), f.actor(f.alice, id), "GJ", "zoo", "giraffe")
	wantCode(t, err, contract.StepUpRequired)
	if f.stepUpUsed(id) || f.count(`SELECT COUNT(*) FROM board WHERE repo_name IS NOT NULL`) != 0 {
		t.Error("the board was linked with another effect than the one confirmed")
	}
}

func TestAnotherLinkMadeAfterTheApprovalNeedsANewConfirmation(t *testing.T) {
	f, _ := newRepoFixture(t)
	ctx := context.Background()
	_, err := f.svc.LinkRepository(ctx, f.actor(f.alice, ""), "GJ", "zoo", "giraffe")
	id := f.approve(err)
	f.exec(`UPDATE board SET repo_host = 'github.com', repo_owner = 'Other', repo_name = 'Repo', repo_github_id = 5`)
	_, err = f.svc.LinkRepository(ctx, f.actor(f.alice, id), "GJ", "zoo", "giraffe")
	wantCode(t, err, contract.StepUpRequired)
	f.wantRow("github.com", "Other", "Repo", 5, "main")
	if f.stepUpUsed(id) {
		t.Error("the step-up was used")
	}
}

func TestARenamedRepositoryIsMatchedByItsID(t *testing.T) {
	f, hub := newRepoFixture(t)
	f.mustLink("giraffe", "Link board GJ to the GitHub repository Zoo/Giraffe and change the board's default branch from main to trunk")
	hub.repo.Name = "Okapi"
	f.mustLink("giraffe", "Update the name of the GitHub repository linked to board GJ from Zoo/Giraffe to Zoo/Okapi. The default branch stays trunk")
	f.wantRow("github.com", "Zoo", "Okapi", 77, "trunk")

	hub.repo.ID = 78
	f.mustLink("okapi", "Link board GJ to the GitHub repository that is now named Zoo/Okapi instead of the one linked before. The default branch stays trunk")
	f.wantRow("github.com", "Zoo", "Okapi", 78, "trunk")

	hub.repo = github.Repository{ID: 79, Owner: "Zoo", Name: "Zebra", DefaultBranch: "trunk"}
	f.mustLink("zebra", "Link board GJ to the GitHub repository Zoo/Zebra instead of Zoo/Okapi. The default branch stays trunk")
	f.wantRow("github.com", "Zoo", "Zebra", 79, "trunk")

	hub.repo.DefaultBranch = "next"
	f.mustLink("zebra", "Keep board GJ linked to the GitHub repository Zoo/Zebra and change the board's default branch from trunk to next")
	f.wantRow("github.com", "Zoo", "Zebra", 79, "next")
}

func TestLinkNeedsAStepUpForExactlyThisRepository(t *testing.T) {
	f, hub := newRepoFixture(t)
	ctx := context.Background()
	_, err := f.svc.LinkRepository(ctx, f.actor(f.alice, ""), "GJ", "zoo", "giraffe")
	wantCode(t, err, contract.StepUpRequired)
	pending, _ := errs.DetailsOf(err)
	id := f.approve(err)
	_, err = f.svc.Archive(ctx, f.actor(f.alice, ""), "GJ")
	archive := f.approve(err)
	_, err = f.svc.LinkRepository(ctx, f.actor(f.alice, ""), "GJ", "zoo", "giraffe")
	undecided, _ := errs.DetailsOf(err)
	if pending.StepUpID == undecided.StepUpID {
		t.Fatal("the step-ups are the same")
	}
	asked := len(hub.asked)
	for name, tc := range map[string]struct {
		who        auth.Principal
		stepUp, to string
	}{
		"unknown":            {f.alice, "NOSUCHSTEPUP", "giraffe"},
		"not approved":       {f.alice, undecided.StepUpID, "giraffe"},
		"another action":     {f.alice, archive, "giraffe"},
		"another repository": {f.alice, id, "zebra"},
		"another account":    {f.bob, id, "giraffe"},
	} {
		_, err := f.svc.LinkRepository(ctx, f.actor(tc.who, tc.stepUp), "GJ", "zoo", tc.to)
		if contract.CodeOf(err) != contract.StepUpRequired {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(hub.asked) != asked {
		t.Errorf("GitHub was asked for %q", hub.asked[asked:])
	}
	if n := f.count(`SELECT COUNT(*) FROM board WHERE repo_name IS NOT NULL`); n != 0 {
		t.Error("the board was linked")
	}
}

func TestLinkIsReplayedWithoutGitHub(t *testing.T) {
	f, hub := newRepoFixture(t)
	ctx := context.Background()
	_, err := f.svc.LinkRepository(ctx, f.actor(f.alice, ""), "GJ", "zoo", "giraffe")
	a := f.actor(f.alice, f.approve(err))
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.TextHash("body")
	hub.err = errors.New("GitHub is down")
	first, err := f.svc.LinkRepository(ctx, a, "GJ", "zoo", "giraffe")
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.LinkRepository(ctx, a, "GJ", "zoo", "giraffe")
	if err != nil || again != first {
		t.Errorf("replay = %+v, %v, want %+v", again, err, first)
	}
}

func TestLinkRefusalsAskGitHubNothing(t *testing.T) {
	f, hub := newRepoFixture(t)
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for name, tc := range map[string]struct {
		who              auth.Principal
		key, owner, repo string
		want             contract.Code
	}{
		"agent":         {f.robot, "GJ", "zoo", "giraffe", contract.Forbidden},
		"no admin":      {noAdmin, "GJ", "zoo", "giraffe", contract.Forbidden},
		"nobody":        {auth.Principal{}, "GJ", "zoo", "giraffe", contract.IdentityNotResolved},
		"unknown board": {f.alice, "NO", "zoo", "giraffe", contract.NotFound},
		"path as owner": {f.alice, "GJ", "zoo/x", "giraffe", contract.InvalidInput},
		"path as name":  {f.alice, "GJ", "zoo", "..", contract.InvalidInput},
	} {
		_, err := f.svc.LinkRepository(context.Background(), f.actor(tc.who, ""), tc.key, tc.owner, tc.repo)
		if contract.CodeOf(err) != tc.want {
			t.Errorf("%s: %v, want %s", name, err, tc.want)
		}
	}
	if len(hub.asked) != 0 {
		t.Errorf("GitHub was asked for %q", hub.asked)
	}
	f.svc.Repositories = nil
	_, err := f.link("giraffe", "")
	wantCode(t, err, contract.Conflict)
}

func TestLinkSaysWhyGitHubGaveNoRepository(t *testing.T) {
	f, hub := newRepoFixture(t)
	for name, tc := range map[string]struct {
		err    error
		code   contract.Code
		reason string
	}{
		"no App":         {fmt.Errorf("wrapped: %w", github.ErrNotConfigured), contract.Conflict, "has no GitHub App"},
		"missing":        {&github.StatusError{Status: http.StatusNotFound}, contract.NotFound, "no such repository"},
		"no access":      {&github.StatusError{Status: http.StatusForbidden}, contract.NotFound, "no such repository"},
		"App refused":    {fmt.Errorf("%w: %w", github.ErrAppRefused, &github.StatusError{Status: http.StatusNotFound}), contract.GitHubUnavailable, "refuses the instance's GitHub App"},
		"token refused":  {&github.StatusError{Status: http.StatusUnauthorized}, contract.GitHubUnavailable, "refuses the instance's GitHub App"},
		"GitHub is down": {&github.StatusError{Status: http.StatusBadGateway}, contract.GitHubUnavailable, "status 502"},
		"no answer":      {fmt.Errorf("github: %w", context.DeadlineExceeded), contract.GitHubUnavailable, "did not answer in time"},
		"no network":     {fmt.Errorf("github: %w", &url.Error{Op: "Get", URL: "https://api.github.com", Err: errors.New("no such host")}), contract.GitHubUnavailable, "cannot be reached: no such host"},
		"rate limit":     {&github.RateLimitError{RetryAt: time.Now().Add(time.Hour)}, contract.GitHubUnavailable, "limits the calls"},
		"bad answer":     {fmt.Errorf("%w: cut off", github.ErrBadAnswer), contract.GitHubUnavailable, "unusable answer; try again later"},
		"anything else":  {errors.New("disk full"), contract.Internal, ""},
	} {
		hub.err = tc.err
		_, err := f.link("giraffe", "")
		d, _ := errs.DetailsOf(err)
		if contract.CodeOf(err) != tc.code || !strings.Contains(d.Reason, tc.reason) {
			t.Errorf("%s: %v, want %s with %q", name, err, tc.code, tc.reason)
		}
		if limited := name == "rate limit"; limited != (d.RetryAfter > 59*time.Minute) {
			t.Errorf("%s: retry after %s", name, d.RetryAfter)
		}
	}
	hub.err = nil
	for _, repo := range []github.Repository{{ID: 1, Owner: "a/b", Name: "c", DefaultBranch: "main"}, {ID: 1, Owner: "a", Name: "c", DefaultBranch: "a..b"}} {
		hub.repo = repo
		_, err := f.link("giraffe", "")
		wantCode(t, err, contract.InvalidInput)
	}
}

func TestUnlink(t *testing.T) {
	f, hub := newRepoFixture(t)
	ctx := context.Background()
	_, err := f.svc.UnlinkRepository(ctx, f.actor(f.alice, ""), "GJ")
	wantCode(t, err, contract.Conflict)
	f.mustLink("giraffe", "Link board GJ to the GitHub repository Zoo/Giraffe and change the board's default branch from main to trunk")
	asked := len(hub.asked)
	_, err = f.svc.UnlinkRepository(ctx, f.actor(f.robot, ""), "GJ")
	wantCode(t, err, contract.Forbidden)
	_, err = f.svc.UnlinkRepository(ctx, f.actor(f.alice, ""), "GJ")
	b, err := f.svc.UnlinkRepository(ctx, f.actor(f.alice, f.approve(err)), "GJ")
	if err != nil || b.Repository != "" || b.RepositoryID != 0 || b.DefaultBranch != "trunk" {
		t.Fatalf("unlinked = %+v, %v", b, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM board WHERE repo_host IS NULL AND repo_owner IS NULL AND repo_name IS NULL AND repo_github_id IS NULL AND key = 'GJ'`); n != 1 {
		t.Error("the row still names a repository")
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'board.unlink_repository' AND old_value = '"Zoo/Giraffe"' AND new_value IS NULL`); n != 1 {
		t.Errorf("%d history entries, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE change = '{"repository":null}'`); n != 1 {
		t.Errorf("%d board events, want 1", n)
	}
	if len(hub.asked) != asked {
		t.Error("unlinking asked GitHub")
	}
}
