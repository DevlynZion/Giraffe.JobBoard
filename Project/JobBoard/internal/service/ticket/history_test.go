package ticket

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func (f *fixture) history(tk Ticket, page Page) HistoryPage {
	f.t.Helper()
	got, err := f.svc.History(context.Background(), f.alice.AccountID, strings.ToLower(tk.Ref), page)
	if err != nil {
		f.t.Fatalf("History(%s, %+v): %v", tk.Ref, page, err)
	}
	return got
}

func actionsOf(p HistoryPage) string {
	actions := make([]string, len(p.Entries))
	for i, e := range p.Entries {
		actions[i] = e.Action
	}
	return strings.Join(actions, " ")
}

func TestHistoryIsNewestFirstAndPaged(t *testing.T) {
	f := newFixture(t)
	other := f.mustCreate(f.alice, Fields{Title: "Other"})
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustLabel(f.robot, tk, "bug")
	f.mustComment(f.alice, tk, "Hello")
	f.mustLabel(f.alice, other, "ui")
	all := f.history(tk, Page{})
	if got := actionsOf(all); got != "comment.add ticket.edit ticket.create" || all.NextCursor != "" {
		t.Fatalf("history = %q, next %q", got, all.NextCursor)
	}
	edit := all.Entries[1]
	if edit.Actor == nil || *edit.Actor != (Person{Name: "robot", Kind: "agent"}) || edit.Field != FieldLabels || string(edit.NewValue) != `"bug"` || edit.OldValue != nil ||
		edit.Message == "" || edit.At.IsZero() || edit.Interface != "api" || edit.Redacted {
		t.Errorf("entry = %+v", edit)
	}
	first := f.history(tk, Page{Limit: 2})
	if actionsOf(first) != "comment.add ticket.edit" || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	if rest := f.history(tk, Page{Limit: 2, Cursor: first.NextCursor}); actionsOf(rest) != "ticket.create" || rest.NextCursor != "" {
		t.Errorf("second page = %+v", rest)
	}
}

func TestHistoryShowsTheSystemAndRedactions(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	ctx := context.Background()
	for _, statement := range []string{
		`UPDATE activity SET new_value = '"redacted by alice, reason: leak"', message = 'redacted by alice, reason: leak', redacted_at = 5, redacted_by = %d WHERE ticket_id = %d`,
		`INSERT INTO activity (board_id, ticket_id, at, interface, action) SELECT board_id, id, 1 + 0 * %d, 'system', 'ticket.close' FROM ticket WHERE id = %d`,
	} {
		if _, err := f.st.Task.Writer.ExecContext(ctx, fmt.Sprintf(statement, f.alice.AccountID, tk.ID)); err != nil {
			t.Fatal(err)
		}
	}
	got := f.history(tk, Page{}).Entries
	if len(got) != 2 || got[0].Actor != nil || got[0].Interface != "system" || got[0].Redacted {
		t.Fatalf("history = %+v", got)
	}
	if !got[1].Redacted || got[1].Message != "redacted by alice, reason: leak" || string(got[1].NewValue) != `"redacted by alice, reason: leak"` {
		t.Errorf("redacted entry = %+v", got[1])
	}
}

func TestHistoryRefusals(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for _, tc := range []struct {
		name    string
		account int64
		id      string
		page    Page
		want    contract.Code
	}{
		{"nobody", 0, tk.Ref, Page{}, contract.IdentityNotResolved},
		{"not a member", f.other.AccountID, tk.Ref, Page{}, contract.NotFound},
		{"no such ticket", f.alice.AccountID, "GJ-99", Page{}, contract.NotFound},
		{"bad ID", f.alice.AccountID, "GJ", Page{}, contract.InvalidInput},
		{"bad limit", f.alice.AccountID, tk.Ref, Page{Limit: 201}, contract.InvalidInput},
		{"bad cursor", f.alice.AccountID, tk.Ref, Page{Cursor: "x"}, contract.InvalidInput},
	} {
		if _, err := f.svc.History(context.Background(), tc.account, tc.id, tc.page); contract.CodeOf(err) != tc.want {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.want)
		}
	}
}

func TestListedTicketsNameTheirPullRequests(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustCreate(f.alice, Fields{Title: "Other"})
	f.mustLink(f.alice, tk, LinkURL, "https://example.com/spec")
	f.mustLink(f.alice, tk, LinkPR, pullURL)
	synced := f.mustLink(f.alice, tk, LinkPR, "https://github.com/o/r/pull/8")
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	if _, err := f.st.Task.Writer.ExecContext(ctx, `INSERT INTO pull_request (id, repo_github_id, number, url, state, draft, review_decision, checks_status, synced_at)
VALUES (1, 5, 8, 'https://github.com/o/r/pull/8', 'open', 1, 'APPROVED', 'success', ?)`, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.Task.Writer.ExecContext(ctx, `UPDATE ticket_link SET pull_request_id = 1 WHERE id = ?`, synced.ID); err != nil {
		t.Fatal(err)
	}
	got := f.list(Filter{}, Page{}).Tickets
	if len(got) != 2 || len(got[0].PullRequests) != 2 || got[1].PullRequests != nil {
		t.Fatalf("tickets = %+v", got)
	}
	if first := got[0].PullRequests[0]; first != (PullRequestStatus{PullRequest: PullRequest{Owner: "DevlynZion", Repo: "Giraffe.JobBoard", Number: 37}}) {
		t.Errorf("never synchronised = %+v", first)
	}
	want := PullRequestStatus{PullRequest: PullRequest{Owner: "o", Repo: "r", Number: 8}, State: "open", Draft: true, ReviewDecision: "APPROVED", Checks: "success", SyncedAt: at}
	if second := got[0].PullRequests[1]; second != want {
		t.Errorf("synchronised = %+v, want %+v", second, want)
	}
}
