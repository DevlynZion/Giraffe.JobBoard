package ticket

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func (f *fixture) comment(p auth.Principal, tk Ticket, body string) (Comment, error) {
	f.t.Helper()
	return f.svc.AddComment(context.Background(), f.actor(p), tk.Ref, CommentText{Body: body})
}

func (f *fixture) mustComment(p auth.Principal, tk Ticket, body string) Comment {
	f.t.Helper()
	c, err := f.comment(p, tk, body)
	if err != nil {
		f.t.Fatalf("AddComment as %s: %v", p.Name, err)
	}
	return c
}

func (f *fixture) editComment(p auth.Principal, id int64, body string, revision int64) (Comment, error) {
	f.t.Helper()
	return f.svc.EditComment(context.Background(), f.actor(p), id, CommentText{Body: body}, revision)
}

func (f *fixture) removeComment(p auth.Principal, id int64) (Comment, error) {
	f.t.Helper()
	return f.svc.RemoveComment(context.Background(), f.actor(p), id)
}

func (f *fixture) comments(tk Ticket, page Page) CommentPage {
	f.t.Helper()
	list, err := f.svc.ListComments(context.Background(), f.alice.AccountID, tk.Ref, page)
	if err != nil {
		f.t.Fatalf("ListComments(%+v): %v", page, err)
	}
	return list
}

func (f *fixture) lastCommentEvent(id int64) map[string]any {
	f.t.Helper()
	var change string
	if err := f.st.Task.Reader.QueryRow(`SELECT change FROM board_event WHERE entity = 'comment' AND entity_id = ? ORDER BY seq DESC LIMIT 1`, id).Scan(&change); err != nil {
		f.t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(change), &got); err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *fixture) found(word string) bool {
	f.t.Helper()
	return f.count(`SELECT COUNT(*) FROM ticket_fts WHERE ticket_fts MATCH ?`, `comments:`+word) == 1
}

func bodyValue(id int64, body string) string {
	return fmt.Sprintf(`{"id":%d,"body":{"blob":"%s"}}`, id, hex.EncodeToString(write.TextHash(body)))
}

func TestAddComment(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.robot, tk, "Started on **this**.\n")
	if c.ID == 0 || c.Ticket != "GJ-1" || c.Author != "robot" || c.Body != "Started on **this**.\n" || c.Revision != 1 || c.CreatedAt.IsZero() || !c.EditedAt.IsZero() || !c.RemovedAt.IsZero() {
		t.Errorf("comment = %+v", c)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionCommentAdd)
	if field != FieldComment || oldValue != "" || newValue != bodyValue(c.ID, c.Body) {
		t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
	}
	event := f.lastCommentEvent(c.ID)
	if event["ticket_id"] != float64(tk.ID) || event["ticket"] != "GJ-1" || event["author"] != "robot" || event["revision"] != float64(1) {
		t.Errorf("event = %v", event)
	}
	shown, err := f.svc.Show(context.Background(), f.alice.AccountID, "GJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if shown.Comments != 1 || shown.CommentPage == nil || !slices.Equal(shown.CommentPage.Comments, []Comment{c}) || shown.CommentPage.NextCursor != "" {
		t.Errorf("shown comments = %d, %+v", shown.Comments, shown.CommentPage)
	}
	if shown.Revision != tk.Revision || !shown.UpdatedAt.Equal(tk.UpdatedAt) {
		t.Errorf("a comment changed the ticket: revision %d, updated at %v", shown.Revision, shown.UpdatedAt)
	}
}

func TestEveryMemberMayCommentOnHeldAndClosedTickets(t *testing.T) {
	f := newFixture(t)
	for _, kind := range []string{"claim", "review_hold"} {
		tk := f.mustCreate(f.alice, Fields{Title: kind})
		f.claim(tk, f.triage, kind)
		f.mustComment(f.robot, tk, "By an agent")
		f.mustComment(f.alice, tk, "By a human")
	}
	closed := f.mustCreate(f.alice, Fields{Title: "Closed"})
	f.mustClose(f.alice, closed, "")
	f.mustComment(f.robot, closed, "Too late")
}

func TestCommentsAreHiddenFromNonMembers(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.alice, tk, "Hello")
	_, err := f.comment(f.other, tk, "Hello")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.svc.ListComments(context.Background(), f.other.AccountID, tk.Ref, Page{})
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.editComment(f.other, c.ID, "Changed", 1)
	wantField(t, err, contract.NotFound, "comment")
	_, err = f.removeComment(f.other, c.ID)
	wantField(t, err, contract.NotFound, "comment")
	_, err = f.removeComment(f.alice, c.ID+1)
	wantField(t, err, contract.NotFound, "comment")
}

func TestCommentsNeedAnAccount(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	_, err := f.comment(auth.Principal{}, tk, "Hello")
	wantCode(t, err, contract.IdentityNotResolved)
	_, err = f.svc.ListComments(context.Background(), 0, tk.Ref, Page{})
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestCommentBodyRules(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	longest := strings.Repeat("é", validate.MaxCommentBytes/2)
	c := f.mustComment(f.alice, tk, longest)
	for name, tc := range map[string]struct {
		body string
		code contract.Code
	}{
		"empty":         {"", contract.InvalidInput},
		"blank":         {" \n\t", contract.InvalidInput},
		"invalid UTF-8": {"bad\xff", contract.InvalidInput},
		"too large":     {longest + "x", contract.TooLarge},
		"secret":        {privateKey, contract.PossibleSecret},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.comment(f.alice, tk, tc.body)
			wantField(t, err, tc.code, "comment")
			_, err = f.editComment(f.alice, c.ID, tc.body, 1)
			wantField(t, err, tc.code, "comment")
		})
	}
	if n := f.count(`SELECT COUNT(*) FROM comment`); n != 1 {
		t.Errorf("comments = %d, want 1", n)
	}
	confirmed, err := f.svc.AddComment(context.Background(), f.actor(f.alice), tk.Ref, CommentText{Body: privateKey, ConfirmPossibleSecret: true})
	if err != nil || confirmed.Body != privateKey {
		t.Errorf("confirmed secret = %+v, %v", confirmed, err)
	}
}

func TestEditCommentKeepsTheOldBodyInHistory(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.robot, tk, "First")
	got, err := f.editComment(f.robot, c.ID, "Second", 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "Second" || got.Revision != 2 || !got.EditedAt.After(c.CreatedAt) || !got.CreatedAt.Equal(c.CreatedAt) {
		t.Errorf("edited = %+v", got)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionCommentEdit)
	if field != FieldComment || oldValue != bodyValue(c.ID, "First") || newValue != bodyValue(c.ID, "Second") {
		t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
	}
	if n := f.count(`SELECT COUNT(*) FROM text_blob WHERE hash = ? AND content = 'First'`, write.TextHash("First")); n != 1 {
		t.Error("the old body is gone")
	}
	if event := f.lastCommentEvent(c.ID); event["ticket_id"] != float64(tk.ID) || event["revision"] != float64(2) {
		t.Errorf("event = %v", event)
	}
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	if same, err := f.editComment(f.robot, c.ID, "Second", 2); err != nil || same != got {
		t.Errorf("no-op edit = %+v, %v", same, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events {
		t.Errorf("a no-op edit wrote %d events", n-events)
	}
}

func TestOnlyTheAuthorEditsAComment(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.robot, tk, "Mine")
	for _, p := range []auth.Principal{f.alice, f.triage} {
		_, err := f.editComment(p, c.ID, "Changed", 1)
		wantField(t, err, contract.Forbidden, "comment")
	}
	if got := f.comments(tk, Page{}).Comments[0]; got != c {
		t.Errorf("comment = %+v, want %+v", got, c)
	}
}

func TestCommentEditNeedsTheCurrentRevision(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.alice, tk, "One")
	if _, err := f.editComment(f.alice, c.ID, "Two", 1); err != nil {
		t.Fatal(err)
	}
	for _, base := range []int64{0, 1, 3} {
		_, err := f.editComment(f.alice, c.ID, "Three", base)
		wantField(t, err, contract.Conflict, "revision")
		if d, _ := errs.DetailsOf(err); d.Revision != 2 {
			t.Errorf("based on %d: current revision = %d, want 2", base, d.Revision)
		}
	}
	if got := f.comments(tk, Page{}).Comments[0]; got.Body != "Two" {
		t.Errorf("body = %q", got.Body)
	}
}

func TestRemoveCommentLeavesATombstone(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct {
		name   string
		author auth.Principal
		by     auth.Principal
	}{
		{"by its author", f.robot, f.robot},
		{"by a human", f.robot, f.alice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			c := f.mustComment(tc.author, tk, "Oops")
			removed, err := f.removeComment(tc.by, c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if removed.Body != "" || removed.RemovedBy != tc.by.Name || removed.RemovedAt.IsZero() || removed.Author != tc.author.Name || removed.Revision != 2 {
				t.Errorf("tombstone = %+v", removed)
			}
			shown, err := f.svc.Show(context.Background(), f.alice.AccountID, tk.Ref)
			if err != nil {
				t.Fatal(err)
			}
			if shown.Comments != 0 || !slices.Equal(shown.CommentPage.Comments, []Comment{removed}) {
				t.Errorf("shown = %d, %+v", shown.Comments, shown.CommentPage)
			}
			field, oldValue, newValue := f.lastActivity(tk, ActionCommentRemove)
			if field != FieldComment || oldValue != bodyValue(c.ID, "Oops") || newValue != "" {
				t.Errorf("activity = %s %s -> %s", field, oldValue, newValue)
			}
			if event := f.lastCommentEvent(c.ID); event["removed_by"] != tc.by.Name || event["ticket_id"] != float64(tk.ID) {
				t.Errorf("event = %v", event)
			}
			_, err = f.removeComment(tc.by, c.ID)
			wantField(t, err, contract.Conflict, "comment")
			_, err = f.editComment(tc.author, c.ID, "Back", 2)
			wantField(t, err, contract.Conflict, "comment")
		})
	}
}

func TestAnotherAgentCannotRemoveAComment(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.robot, tk, "Mine")
	_, err := f.removeComment(f.triage, c.ID)
	wantField(t, err, contract.Forbidden, "comment")
}

func TestRedactedCommentShowsItsTombstoneAndIsNotEdited(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.alice, tk, "Personal")
	tombstone := "redacted by alice, reason: private"
	f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (?, ?, 5)`, write.TextHash(tombstone), tombstone)
	f.exec(`UPDATE comment SET body_blob = ?, redacted_at = 5, redacted_by = ?, redaction_reason = 'private' WHERE id = ?`, write.TextHash(tombstone), f.alice.AccountID, c.ID)
	got := f.comments(tk, Page{}).Comments[0]
	if got.Body != tombstone || got.RedactedAt != millis(5) || got.RedactedBy != "alice" || got.RedactionReason != "private" {
		t.Errorf("redacted comment = %+v", got)
	}
	_, err := f.editComment(f.alice, c.ID, "Again", 1)
	wantField(t, err, contract.Conflict, "comment")
}

func TestCommentsUpdateTheSearchIndex(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	c := f.mustComment(f.alice, tk, "about giraffes")
	if !f.found("giraffes") {
		t.Error("an added comment is not indexed")
	}
	if _, err := f.editComment(f.alice, c.ID, "about zebras", 1); err != nil {
		t.Fatal(err)
	}
	if f.found("giraffes") || !f.found("zebras") {
		t.Error("an edited comment keeps its old index entry")
	}
	if _, err := f.removeComment(f.alice, c.ID); err != nil {
		t.Fatal(err)
	}
	if f.found("zebras") {
		t.Error("a removed comment is still indexed")
	}
}

func TestListCommentsPagesOldestFirst(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	other := f.mustCreate(f.alice, Fields{Title: "Other"})
	if got := f.comments(tk, Page{}); got.Comments == nil || len(got.Comments) != 0 || got.NextCursor != "" {
		t.Errorf("no comments = %+v", got)
	}
	f.mustComment(f.alice, other, "Elsewhere")
	var want []int64
	for i := range DefaultPageLimit + 1 {
		want = append(want, f.mustComment(f.alice, tk, fmt.Sprintf("Comment %d", i)).ID)
	}
	f.exec(`UPDATE comment SET created_at = 7 WHERE id IN (?, ?, ?)`, want[0], want[1], want[2])
	var got []int64
	page := Page{Limit: 2}
	for {
		list := f.comments(tk, page)
		for _, c := range list.Comments {
			got = append(got, c.ID)
		}
		if list.NextCursor == "" {
			break
		}
		if len(list.Comments) != 2 {
			t.Fatalf("page = %+v", list)
		}
		page.Cursor = list.NextCursor
	}
	if !slices.Equal(got, want) {
		t.Errorf("paged = %v, want %v", got, want)
	}
	shown, err := f.svc.Show(context.Background(), f.alice.AccountID, tk.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown.CommentPage.Comments) != DefaultPageLimit || shown.CommentPage.NextCursor == "" {
		t.Fatalf("shown %d comments, cursor %q", len(shown.CommentPage.Comments), shown.CommentPage.NextCursor)
	}
	if rest := f.comments(tk, Page{Cursor: shown.CommentPage.NextCursor}); len(rest.Comments) != 1 || rest.Comments[0].ID != want[DefaultPageLimit] || rest.NextCursor != "" {
		t.Errorf("after the shown page = %+v", rest)
	}
}

func TestListCommentsRefusesABadPage(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for _, tc := range []struct {
		page  Page
		field string
	}{{Page{Limit: -1}, FieldLimit}, {Page{Limit: MaxPageLimit + 1}, FieldLimit}, {Page{Cursor: "x"}, FieldCursor}} {
		_, err := f.svc.ListComments(context.Background(), f.alice.AccountID, tk.Ref, tc.page)
		wantField(t, err, contract.InvalidInput, tc.field)
	}
}

func TestCommentRetryWithTheSameKeyAddsItOnce(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.actor(f.alice)
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.RequestHash("POST", "/comments", nil)
	first, err := f.svc.AddComment(context.Background(), a, tk.Ref, CommentText{Body: "Once"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.svc.AddComment(context.Background(), a, tk.Ref, CommentText{Body: "Once"})
	if err != nil || second != first {
		t.Errorf("retry = %+v, %v, want %+v", second, err, first)
	}
	if n := f.count(`SELECT COUNT(*) FROM comment`); n != 1 {
		t.Errorf("comments = %d, want 1", n)
	}
}

type touch struct{ ticket, account, itime int64 }

type fakeClaims struct {
	touched []touch
	err     error
}

func (c *fakeClaims) Touch(_ *write.W, ticketID, accountID, itime int64) error {
	c.touched = append(c.touched, touch{ticketID, accountID, itime})
	return c.err
}

func TestCommentWritesByTheHolderTouchTheClaim(t *testing.T) {
	f := newFixture(t)
	claims := &fakeClaims{}
	f.svc.TouchClaims(claims)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustComment(f.robot, tk, "Before the claim")
	f.claim(tk, f.robot, "claim")
	f.mustComment(f.alice, tk, "Not the holder")
	if len(claims.touched) != 0 {
		t.Fatalf("touched without the claim: %v", claims.touched)
	}
	c := f.mustComment(f.robot, tk, "Progress")
	if _, err := f.editComment(f.robot, c.ID, "More progress", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.removeComment(f.robot, c.ID); err != nil {
		t.Fatal(err)
	}
	beat := touch{tk.ID, f.robot.AccountID, 5000}
	if !slices.Equal(claims.touched, []touch{beat, beat, beat}) {
		t.Errorf("touched = %v, want %v three times", claims.touched, beat)
	}
	claims.err = errors.New("claims are down")
	if _, err := f.comment(f.robot, tk, "Lost"); !errors.Is(err, claims.err) {
		t.Errorf("error = %v", err)
	}
	if n := f.count(`SELECT COUNT(*) FROM comment WHERE ticket_id = ?`, tk.ID); n != 3 {
		t.Errorf("comments = %d, want 3: a failed touch must roll back", n)
	}
}

func TestCommentsDuringReviewTouchOnlyTheReviewClaim(t *testing.T) {
	f := newFixture(t)
	claims := &fakeClaims{}
	f.svc.TouchClaims(claims)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.claim(tk, f.robot, "review_hold")
	f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, epoch, claimed_at) VALUES (?, ?, ?, 1, 6)`, tk.ID, f.board, f.triage.AccountID)
	f.mustComment(f.robot, tk, "The author's review hold has no heartbeat")
	f.mustComment(f.triage, tk, "Reviewing")
	if want := []touch{{tk.ID, f.triage.AccountID, 5000}}; !slices.Equal(claims.touched, want) {
		t.Errorf("touched = %v, want %v", claims.touched, want)
	}
}
