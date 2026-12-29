package ticket

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const pullURL = "https://github.com/DevlynZion/Giraffe.JobBoard/pull/37"

func (f *fixture) addLink(p auth.Principal, tk Ticket, kind, value string) (Link, error) {
	f.t.Helper()
	return f.svc.AddLink(context.Background(), f.actor(p), tk.Ref, NewLink{Kind: kind, Value: value})
}

func (f *fixture) removeLink(p auth.Principal, id int64) (Link, error) {
	f.t.Helper()
	return f.svc.RemoveLink(context.Background(), f.actor(p), id)
}

func (f *fixture) mustLink(p auth.Principal, tk Ticket, kind, value string) Link {
	f.t.Helper()
	l, err := f.addLink(p, tk, kind, value)
	if err != nil {
		f.t.Fatalf("AddLink(%s, %s, %q) as %s: %v", tk.Ref, kind, value, p.Name, err)
	}
	return l
}

func TestAddLinkOfEachKind(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for i, c := range []struct{ kind, value string }{
		{LinkPR, pullURL},
		{LinkBranch, "spike/login"},
		{LinkIssue, "https://github.com/o/r/issues/7"},
		{LinkURL, "http://example.com/spec?a=b#c"},
	} {
		got := f.mustLink(f.robot, tk, " "+strings.ToUpper(c.kind), "  "+c.value+" ")
		if got.ID == 0 || got.Kind != c.kind || got.Value != c.value {
			t.Errorf("added %+v, want %s %s", got, c.kind, c.value)
		}
		if (got.PullRequest != nil) != (c.kind == LinkPR) {
			t.Errorf("%s: pull request = %+v", c.kind, got.PullRequest)
		}
		field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
		want, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if field != FieldLinks || oldValue != "" || newValue != string(want) {
			t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
		}
		shown := f.show(tk)
		if len(shown.Links) != i+1 || shown.Links[i].ID != got.ID || shown.Links[i].Value != c.value {
			t.Errorf("links = %+v", shown.Links)
		}
		if shown.Revision != int64(i+2) || shown.UpdatedBy != "robot" || !shown.UpdatedAt.After(tk.UpdatedAt) {
			t.Errorf("revision %d, updated by %q at %v", shown.Revision, shown.UpdatedBy, shown.UpdatedAt)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket_link WHERE created_by = ? AND pull_request_id IS NULL`, f.robot.AccountID); n != 4 {
		t.Errorf("link rows = %d, want 4", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM pull_request`); n != 0 {
		t.Errorf("pull_request rows = %d, want 0", n)
	}
}

func TestPullRequestLinkIsParsed(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	added := f.mustLink(f.alice, tk, LinkPR, pullURL)
	want := PullRequest{Owner: "DevlynZion", Repo: "Giraffe.JobBoard", Number: 37}
	if added.PullRequest == nil || *added.PullRequest != want {
		t.Errorf("added = %+v", added.PullRequest)
	}
	if shown := f.show(tk).Links[0].PullRequest; shown == nil || *shown != want {
		t.Errorf("shown = %+v", shown)
	}
	var change string
	if err := f.st.Task.Reader.QueryRow(`SELECT change FROM board_event WHERE entity = 'ticket' AND entity_id = ? ORDER BY seq DESC LIMIT 1`, tk.ID).Scan(&change); err != nil {
		t.Fatal(err)
	}
	wantChange := fmt.Sprintf(`{"id":"GJ-1","links":[{"id":%d,"kind":"pr","value":"%s","pull_request":{"owner":"DevlynZion","repo":"Giraffe.JobBoard","number":37}}],"revision":2}`, added.ID, pullURL)
	if change != wantChange {
		t.Errorf("event change = %s, want %s", change, wantChange)
	}
}

func TestLinkRules(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for _, c := range []struct {
		kind, value string
		code        contract.Code
		field       string
	}{
		{"", "https://example.com", contract.InvalidInput, "kind"},
		{"commit", "https://example.com", contract.InvalidInput, "kind"},
		{LinkURL, "", contract.InvalidInput, "link"},
		{LinkURL, "javascript:alert(1)", contract.InvalidInput, "link"},
		{LinkURL, "ftp://example.com/a", contract.InvalidInput, "link"},
		{LinkURL, "https://user:pass@example.com/x", contract.InvalidInput, "link"},
		{LinkIssue, "file:///etc/passwd", contract.InvalidInput, "link"},
		{LinkIssue, "GJ-1", contract.InvalidInput, "link"},
		{LinkPR, "https://github.com/o/r/issues/1", contract.InvalidInput, "link"},
		{LinkPR, "https://example.com/o/r/pull/1", contract.InvalidInput, "link"},
		{LinkPR, "https://github.com/o/r/pull/1/files", contract.InvalidInput, "link"},
		{LinkBranch, "", contract.InvalidInput, "link"},
		{LinkBranch, "a..b", contract.InvalidInput, "link"},
		{LinkBranch, strings.Repeat("a", 256), contract.TooLarge, "link"},
		{LinkURL, "https://example.com/" + strings.Repeat("a", 2048), contract.TooLarge, "link"},
	} {
		_, err := f.addLink(f.alice, tk, c.kind, c.value)
		wantField(t, err, c.code, c.field)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket_link`); n != 0 {
		t.Errorf("refused links left %d rows", n)
	}
}

func TestAddLinkTwiceIsANoOp(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	other := f.mustCreate(f.alice, Fields{Title: "Other"})
	first := f.mustLink(f.alice, tk, LinkPR, pullURL)
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	again := f.mustLink(f.robot, tk, LinkPR, pullURL)
	if again.ID != first.ID || again.PullRequest == nil {
		t.Errorf("again = %+v, want %+v", again, first)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events {
		t.Errorf("no-op add wrote %d board events", n-events)
	}
	if got := f.show(tk); got.Revision != 2 || got.UpdatedBy != "alice" || len(got.Links) != 1 {
		t.Errorf("after no-op: revision %d, updated by %q, links %+v", got.Revision, got.UpdatedBy, got.Links)
	}
	if l := f.mustLink(f.alice, tk, LinkURL, pullURL); l.ID == first.ID {
		t.Error("the same value under another kind reused the link")
	}
	if l := f.mustLink(f.alice, other, LinkPR, pullURL); l.ID == first.ID {
		t.Error("the same link on another ticket reused the link")
	}
}

func TestLinkLimitPerTicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for i := 1; i < validate.MaxLinksPerTicket; i++ {
		f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (?, 'branch', ?, 1)`, tk.ID, fmt.Sprintf("b-%d", i))
	}
	f.mustLink(f.alice, tk, LinkBranch, "b-100")
	_, err := f.addLink(f.alice, tk, LinkBranch, "b-101")
	wantField(t, err, contract.TooLarge, "links")
	f.mustLink(f.alice, tk, LinkBranch, "b-1")
	if n := f.count(`SELECT COUNT(*) FROM ticket_link`); n != 100 {
		t.Errorf("links = %d, want 100", n)
	}
}

func TestLinkThatLooksLikeASecretNeedsConfirmation(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	link := NewLink{Kind: LinkURL, Value: "https://example.com/?token=ghp_" + strings.Repeat("aB3", 12)}
	_, err := f.svc.AddLink(context.Background(), f.actor(f.alice), tk.Ref, link)
	wantField(t, err, contract.PossibleSecret, "link")
	link.ConfirmPossibleSecret = true
	if _, err := f.svc.AddLink(context.Background(), f.actor(f.alice), tk.Ref, link); err != nil {
		t.Errorf("confirmed: %v", err)
	}
}

func TestRemoveLink(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	pr := f.mustLink(f.alice, tk, LinkPR, pullURL)
	branch := f.mustLink(f.alice, tk, LinkBranch, "spike")
	removed, err := f.removeLink(f.robot, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if removed.ID != pr.ID || removed.Value != pullURL {
		t.Errorf("removed = %+v", removed)
	}
	got := f.show(tk)
	if !slices.Equal(got.Links, []Link{branch}) || got.Revision != 4 || got.UpdatedBy != "robot" {
		t.Errorf("after remove: links %+v, revision %d, updated by %q", got.Links, got.Revision, got.UpdatedBy)
	}
	want, err := json.Marshal(pr)
	if err != nil {
		t.Fatal(err)
	}
	if field, oldValue, newValue := f.lastActivity(tk, ActionEdit); field != FieldLinks || oldValue != string(want) || newValue != "" {
		t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
	}
	_, err = f.removeLink(f.robot, pr.ID)
	wantField(t, err, contract.NotFound, "link")
}

func TestLinksOfAHeldTicketAreForItsHolderAndHumans(t *testing.T) {
	for _, kind := range []string{"claim", "review_hold"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			l := f.mustLink(f.alice, tk, LinkBranch, "spike")
			f.claim(tk, f.robot, kind)
			_, addErr := f.addLink(f.triage, tk, LinkBranch, "other")
			_, removeErr := f.removeLink(f.triage, l.ID)
			for _, err := range []error{addErr, removeErr} {
				wantCode(t, err, contract.Forbidden)
				if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
					t.Errorf("holder = %q, want robot", d.Holder)
				}
			}
			f.mustLink(f.robot, tk, LinkBranch, "holder")
			if _, err := f.removeLink(f.alice, l.ID); err != nil {
				t.Errorf("remove by a human: %v", err)
			}
		})
	}
}

func TestLinkChangesNeedMembershipAndATicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	l := f.mustLink(f.alice, tk, LinkBranch, "spike")
	_, err := f.addLink(f.other, tk, LinkBranch, "x")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.removeLink(f.other, l.ID)
	wantField(t, err, contract.NotFound, "link")
	_, err = f.addLink(f.alice, Ticket{Ref: "GJ-99"}, LinkBranch, "x")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.addLink(f.alice, Ticket{Ref: "nope"}, LinkBranch, "x")
	wantField(t, err, contract.InvalidInput, "ticket")
	_, err = f.addLink(auth.Principal{}, tk, LinkBranch, "x")
	wantCode(t, err, contract.CodeOf(errs.ErrIdentityNotResolved))
	_, err = f.removeLink(auth.Principal{}, l.ID)
	wantCode(t, err, contract.CodeOf(errs.ErrIdentityNotResolved))
}

func TestLinkOnAReadyTicketKeepsItsApproval(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Column: "ready"})
	f.mustLink(f.robot, tk, LinkPR, pullURL)
	if got := f.show(tk); got.Column != Ready || got.ApprovedBy != "alice" {
		t.Errorf("column %q, approved by %q", got.Column, got.ApprovedBy)
	}
}

func TestConcurrentLinkChangesAllApply(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	const adders = 8
	failures := make(chan error, 2*adders)
	var wg sync.WaitGroup
	for i := range adders {
		for _, value := range []string{"same", fmt.Sprintf("b-%d", i)} {
			wg.Go(func() {
				_, err := f.svc.AddLink(context.Background(), f.actor(f.robot), tk.Ref, NewLink{Kind: LinkBranch, Value: value})
				failures <- err
			})
		}
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Errorf("concurrent add: %v", err)
		}
	}
	if got := f.show(tk); len(got.Links) != adders+1 || got.Revision != adders+2 {
		t.Errorf("links = %d, revision %d", len(got.Links), got.Revision)
	}
}

func TestRemoveLinkReplaysAKeyedRetry(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	l := f.mustLink(f.alice, tk, LinkPR, pullURL)
	a := f.actor(f.alice)
	a.Meta.RequestKey = "link-key"
	a.Meta.RequestHash = write.RequestHash("DELETE", "/links/1", nil)
	for range 2 {
		got, err := f.svc.RemoveLink(context.Background(), a, l.ID)
		if err != nil || got.ID != l.ID || got.PullRequest == nil || *got.PullRequest != *l.PullRequest {
			t.Fatalf("keyed remove = %+v, %v", got, err)
		}
	}
}

func TestRemovedLinkIDsAreNeverReused(t *testing.T) {
	for _, where := range []string{"same ticket", "another ticket"} {
		t.Run(where, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			next := tk
			if where == "another ticket" {
				next = f.mustCreate(f.alice, Fields{Title: "Other"})
			}
			f.mustLink(f.alice, tk, LinkBranch, "a")
			newest := f.mustLink(f.alice, tk, LinkBranch, "b")
			if _, err := f.removeLink(f.alice, newest.ID); err != nil {
				t.Fatal(err)
			}
			added := f.mustLink(f.alice, next, LinkBranch, "c")
			if added.ID == newest.ID {
				t.Errorf("the new link got the removed ID %d", newest.ID)
			}
			_, err := f.removeLink(f.alice, newest.ID)
			wantField(t, err, contract.NotFound, "link")
			if links := f.show(next).Links; !slices.Contains(links, added) {
				t.Errorf("links = %+v, want %+v among them", links, added)
			}
		})
	}
}

func TestAPullRequestOfTheLinkedRepositoryIsAttached(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE board SET repo_host = 'github.com', repo_owner = 'DevlynZion', repo_name = 'Giraffe.JobBoard', repo_github_id = 77`)
	first := f.mustCreate(f.alice, Fields{Title: "One"})
	second := f.mustCreate(f.alice, Fields{Title: "Two"})
	f.mustLink(f.robot, first, LinkPR, pullURL)
	f.mustLink(f.robot, second, LinkPR, strings.ToLower(pullURL))
	f.mustLink(f.robot, second, LinkPR, "https://github.com/o/r/pull/37")
	f.mustLink(f.robot, second, LinkURL, pullURL)
	if n := f.count(`SELECT COUNT(*) FROM pull_request WHERE repo_github_id = 77 AND number = 37 AND url = ? AND synced_at IS NULL`, pullURL); n != 1 {
		t.Errorf("%d rows for the pull request, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM pull_request`); n != 1 {
		t.Errorf("%d pull requests, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket_link WHERE pull_request_id IS NOT NULL`); n != 2 {
		t.Errorf("%d attached links, want 2", n)
	}
	if got := f.list(Filter{}, Page{}).Tickets[0].PullRequests; len(got) != 1 || got[0].State != "" || !got[0].SyncedAt.IsZero() {
		t.Errorf("an attached pull request without a sync = %+v", got)
	}
}
