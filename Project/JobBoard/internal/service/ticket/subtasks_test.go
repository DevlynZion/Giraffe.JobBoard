package ticket

import (
	"context"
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

func (f *fixture) addSubtask(p auth.Principal, tk Ticket, text string, position *SubtaskPosition) (Subtask, error) {
	f.t.Helper()
	return f.svc.AddSubtask(context.Background(), f.actor(p), tk.Ref, SubtaskText{Text: text}, position)
}

func (f *fixture) mustSubtask(p auth.Principal, tk Ticket, text string, position *SubtaskPosition) Subtask {
	f.t.Helper()
	got, err := f.addSubtask(p, tk, text, position)
	if err != nil {
		f.t.Fatalf("AddSubtask(%s, %q) as %s: %v", tk.Ref, text, p.Name, err)
	}
	return got
}

func (f *fixture) show(tk Ticket) Ticket {
	f.t.Helper()
	got, err := f.svc.Show(context.Background(), f.alice.AccountID, tk.Ref)
	if err != nil {
		f.t.Fatalf("Show(%s): %v", tk.Ref, err)
	}
	return got
}

func (f *fixture) wantSubtasks(tk Ticket, want ...string) {
	f.t.Helper()
	var got []string
	for _, s := range f.show(tk).Subtasks.Items {
		got = append(got, s.Text)
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("subtasks of %s = %q, want %q", tk.Ref, got, want)
	}
}

func subtaskCalls(f *fixture, tk Ticket, id int64) map[string]func(auth.Principal) error {
	ctx := context.Background()
	return map[string]func(auth.Principal) error{
		"add": func(p auth.Principal) error {
			_, err := f.addSubtask(p, tk, "new", nil)
			return err
		},
		"done": func(p auth.Principal) error {
			_, err := f.svc.SetSubtaskDone(ctx, f.actor(p), id, true)
			return err
		},
		"edit": func(p auth.Principal) error {
			_, err := f.svc.EditSubtask(ctx, f.actor(p), id, SubtaskText{Text: "reworded"})
			return err
		},
		"move": func(p auth.Principal) error {
			_, err := f.svc.MoveSubtask(ctx, f.actor(p), id, SubtaskPosition{Top: true})
			return err
		},
		"remove": func(p auth.Principal) error {
			_, err := f.svc.RemoveSubtask(ctx, f.actor(p), id)
			return err
		},
	}
}

func TestAddSubtask(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	first := f.mustSubtask(f.robot, tk, "  Write tests ", nil)
	if first.ID == 0 || first.Text != "Write tests" || first.Done || first.Position != "a0" {
		t.Errorf("added = %+v", first)
	}
	got := f.show(tk)
	if got.Revision != 2 || got.UpdatedBy != "robot" || !got.UpdatedAt.After(tk.UpdatedAt) {
		t.Errorf("after add: revision %d, updated by %q at %v", got.Revision, got.UpdatedBy, got.UpdatedAt)
	}
	item := fmt.Sprintf(`{"id":%d,"text":"Write tests","done":false,"position":"a0"}`, first.ID)
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if field != FieldSubtasks || oldValue != "" || newValue != item {
		t.Errorf("add activity = %s %s -> %s", field, oldValue, newValue)
	}
	var change string
	if err := f.st.Task.Reader.QueryRow(`SELECT change FROM board_event WHERE entity = 'ticket' AND entity_id = ? ORDER BY seq DESC LIMIT 1`, tk.ID).Scan(&change); err != nil {
		t.Fatal(err)
	}
	if change != `{"id":"GJ-1","revision":2,"subtasks":[`+item+`]}` {
		t.Errorf("event change = %s", change)
	}
	last := f.mustSubtask(f.alice, tk, "last", nil)
	f.mustSubtask(f.alice, tk, "top", &SubtaskPosition{Top: true})
	f.mustSubtask(f.alice, tk, "before last", &SubtaskPosition{Before: last.ID})
	f.mustSubtask(f.alice, tk, "after first", &SubtaskPosition{After: first.ID})
	f.mustSubtask(f.alice, tk, "bottom", &SubtaskPosition{Bottom: true})
	f.wantSubtasks(tk, "top", "Write tests", "after first", "before last", "last", "bottom")
}

func TestCheckAndUncheckSubtask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	s := f.mustSubtask(f.alice, tk, "a", nil)
	f.mustSubtask(f.alice, tk, "b", nil)
	for range 2 {
		got, err := f.svc.SetSubtaskDone(ctx, f.actor(f.robot), s.ID, true)
		if err != nil || !got.Done || got.Text != "a" {
			t.Fatalf("checked = %+v, %v", got, err)
		}
	}
	got := f.show(tk)
	if got.Subtasks.Total != 2 || got.Subtasks.Done != 1 || !got.Subtasks.Items[0].Done || got.Subtasks.Items[1].Done {
		t.Errorf("subtasks = %+v", got.Subtasks)
	}
	if got.Revision != 4 || got.UpdatedBy != "robot" {
		t.Errorf("checking twice: revision %d, want 4 (one change), updated by %q", got.Revision, got.UpdatedBy)
	}
	_, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if !strings.Contains(oldValue, `"done":false`) || !strings.Contains(newValue, `"done":true`) {
		t.Errorf("check activity = %s -> %s", oldValue, newValue)
	}
	if got, err := f.svc.SetSubtaskDone(ctx, f.actor(f.robot), s.ID, false); err != nil || got.Done {
		t.Errorf("unchecked = %+v, %v", got, err)
	}
	if got := f.show(tk).Subtasks; got.Done != 0 {
		t.Errorf("done = %d, want 0", got.Done)
	}
}

func TestEditSubtaskKeepsItsStateAndPlace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	s := f.mustSubtask(f.alice, tk, "a", nil)
	f.mustSubtask(f.alice, tk, "b", nil)
	if _, err := f.svc.SetSubtaskDone(ctx, f.actor(f.alice), s.ID, true); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		got, err := f.svc.EditSubtask(ctx, f.actor(f.robot), s.ID, SubtaskText{Text: " reworded "})
		if err != nil || got.Text != "reworded" || !got.Done || got.Position != s.Position {
			t.Fatalf("edited = %+v, %v", got, err)
		}
	}
	f.wantSubtasks(tk, "reworded", "b")
	if got := f.show(tk); got.Revision != 5 {
		t.Errorf("revision = %d, want 5 (the second edit changes nothing)", got.Revision)
	}
}

func TestMoveSubtask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	other := f.mustCreate(f.alice, Fields{Title: "Other"})
	a, b, c := f.mustSubtask(f.alice, tk, "a", nil), f.mustSubtask(f.alice, tk, "b", nil), f.mustSubtask(f.alice, tk, "c", nil)
	elsewhere := f.mustSubtask(f.alice, other, "elsewhere", nil)
	for _, step := range []struct {
		id   int64
		at   SubtaskPosition
		want string
	}{
		{c.ID, SubtaskPosition{Top: true}, "c a b"},
		{c.ID, SubtaskPosition{After: a.ID}, "a c b"},
		{b.ID, SubtaskPosition{Before: c.ID}, "a b c"},
		{a.ID, SubtaskPosition{Bottom: true}, "b c a"},
	} {
		if _, err := f.svc.MoveSubtask(ctx, f.actor(f.robot), step.id, step.at); err != nil {
			t.Fatalf("move %d %+v: %v", step.id, step.at, err)
		}
		f.wantSubtasks(tk, strings.Fields(step.want)...)
	}
	revision := f.show(tk).Revision
	for _, at := range []SubtaskPosition{{Bottom: true}, {After: c.ID}} {
		if _, err := f.svc.MoveSubtask(ctx, f.actor(f.alice), a.ID, at); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.show(tk).Revision; got != revision {
		t.Errorf("moves to the same place raised the revision from %d to %d", revision, got)
	}
	for _, at := range []SubtaskPosition{{}, {Top: true, Bottom: true}, {Before: b.ID, After: c.ID}, {Before: a.ID}, {After: a.ID}, {After: elsewhere.ID}, {Before: 999}, {Before: -1}} {
		_, err := f.svc.MoveSubtask(ctx, f.actor(f.alice), a.ID, at)
		wantField(t, err, contract.InvalidInput, "position")
	}
	_, err := f.addSubtask(f.alice, tk, "x", &SubtaskPosition{After: elsewhere.ID})
	wantField(t, err, contract.InvalidInput, "position")
	_, err = f.addSubtask(f.alice, tk, "x", &SubtaskPosition{})
	wantField(t, err, contract.InvalidInput, "position")
	f.wantSubtasks(tk, "b", "c", "a")
}

func TestRemoveSubtask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.mustSubtask(f.alice, tk, "a", nil)
	f.mustSubtask(f.alice, tk, "b", nil)
	removed, err := f.svc.RemoveSubtask(ctx, f.actor(f.robot), a.ID)
	if err != nil || removed != a {
		t.Fatalf("removed = %+v, %v", removed, err)
	}
	f.wantSubtasks(tk, "b")
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if field != FieldSubtasks || !strings.Contains(oldValue, `"text":"a"`) || newValue != "" {
		t.Errorf("remove activity = %s %s -> %s", field, oldValue, newValue)
	}
	for name, call := range subtaskCalls(f, tk, a.ID) {
		if name != "add" {
			wantField(t, call(f.alice), contract.NotFound, "subtask")
		}
	}
}

func TestSubtaskTextRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	s := f.mustSubtask(f.alice, tk, "a", nil)
	token := "ghp_" + strings.Repeat("a1B2", 9)
	for text, code := range map[string]contract.Code{
		"":                       contract.InvalidInput,
		" \t ":                   contract.InvalidInput,
		"two\nlines":             contract.InvalidInput,
		"nul\x00":                contract.InvalidInput,
		"bad\xff":                contract.InvalidInput,
		strings.Repeat("é", 501): contract.TooLarge,
		"use " + token:           contract.PossibleSecret,
	} {
		_, err := f.addSubtask(f.alice, tk, text, nil)
		wantField(t, err, code, "subtask")
		_, err = f.svc.EditSubtask(ctx, f.actor(f.alice), s.ID, SubtaskText{Text: text})
		wantField(t, err, code, "subtask")
	}
	f.wantSubtasks(tk, "a")
	longest := strings.Repeat("é", 500)
	f.mustSubtask(f.alice, tk, longest, nil)
	confirmed := SubtaskText{Text: token, ConfirmPossibleSecret: true}
	if _, err := f.svc.AddSubtask(ctx, f.actor(f.alice), tk.Ref, confirmed, nil); err != nil {
		t.Errorf("confirmed add: %v", err)
	}
	if _, err := f.svc.EditSubtask(ctx, f.actor(f.alice), s.ID, confirmed); err != nil {
		t.Errorf("confirmed edit: %v", err)
	}
	f.wantSubtasks(tk, token, longest, token)
}

func TestSubtaskLimitPerTicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for i := 1; i < validate.MaxSubtasksPerTicket; i++ {
		f.exec(`INSERT INTO subtask (ticket_id, text, position, created_at, updated_at) VALUES (?, 'x', ?, 1, 1)`, tk.ID, fmt.Sprintf("a%c%c", 'A'+i/26, 'a'+i%26))
	}
	hundredth := f.mustSubtask(f.alice, tk, "hundredth", nil)
	_, err := f.addSubtask(f.alice, tk, "one more", nil)
	wantField(t, err, contract.TooLarge, "subtasks")
	if _, err := f.svc.SetSubtaskDone(context.Background(), f.actor(f.alice), hundredth.ID, true); err != nil {
		t.Errorf("checking an item at the limit: %v", err)
	}
	if _, err := f.svc.RemoveSubtask(context.Background(), f.actor(f.alice), hundredth.ID); err != nil {
		t.Fatal(err)
	}
	f.mustSubtask(f.alice, tk, "replacement", nil)
}

func TestSubtasksOfAHeldTicketAreForItsHolderAndHumans(t *testing.T) {
	for _, kind := range []string{"claim", "review_hold"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			f.mustSubtask(f.alice, tk, "a", nil)
			s := f.mustSubtask(f.alice, tk, "b", nil)
			f.claim(tk, f.robot, kind)
			calls := subtaskCalls(f, tk, s.ID)
			for name, call := range calls {
				err := call(f.triage)
				wantCode(t, err, contract.Forbidden)
				if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
					t.Errorf("%s: holder = %q, want robot", name, d.Holder)
				}
			}
			f.wantSubtasks(tk, "a", "b")
			for _, name := range []string{"add", "done", "edit", "move", "remove"} {
				if err := calls[name](f.robot); err != nil {
					t.Errorf("%s by the holder: %v", name, err)
				}
			}
			f.mustSubtask(f.alice, tk, "human", nil)
			f.wantSubtasks(tk, "a", "new", "human")
		})
	}
}

func TestSubtaskChangesNeedMembershipAndATicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	s := f.mustSubtask(f.alice, tk, "a", nil)
	for name, call := range subtaskCalls(f, tk, s.ID) {
		field := "subtask"
		if name == "add" {
			field = "ticket"
		}
		wantField(t, call(f.other), contract.NotFound, field)
		wantCode(t, call(auth.Principal{}), contract.CodeOf(errs.ErrIdentityNotResolved))
	}
	_, err := f.addSubtask(f.alice, Ticket{Ref: "GJ-99"}, "x", nil)
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.addSubtask(f.alice, Ticket{Ref: "nope"}, "x", nil)
	wantField(t, err, contract.InvalidInput, "ticket")
}

func TestSubtaskOnAReadyTicketKeepsItsApproval(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Column: "ready"})
	f.mustSubtask(f.robot, tk, "a", nil)
	if got := f.show(tk); got.Column != Ready || got.ApprovedBy != "alice" {
		t.Errorf("column %q, approved by %q", got.Column, got.ApprovedBy)
	}
}

func TestConcurrentSubtaskChangesAllApply(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	old := f.mustSubtask(f.alice, tk, "old", nil)
	const adders = 8
	failures := make(chan error, adders+1)
	var wg sync.WaitGroup
	for i := range adders {
		wg.Go(func() {
			_, err := f.svc.AddSubtask(context.Background(), f.actor(f.robot), tk.Ref, SubtaskText{Text: fmt.Sprintf("item-%d", i)}, nil)
			failures <- err
		})
	}
	wg.Go(func() {
		_, err := f.svc.SetSubtaskDone(context.Background(), f.actor(f.alice), old.ID, true)
		failures <- err
	})
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Errorf("concurrent change: %v", err)
		}
	}
	if got := f.show(tk); got.Subtasks.Total != adders+1 || got.Subtasks.Done != 1 || got.Revision != adders+3 {
		t.Errorf("subtasks = %+v, revision %d", got.Subtasks, got.Revision)
	}
}

func TestAddSubtaskReplaysAKeyedRetry(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.actor(f.alice)
	a.Meta.RequestKey = "subtask-key"
	a.Meta.RequestHash = write.RequestHash("POST", "/subtasks", nil)
	var ids []int64
	for range 2 {
		s, err := f.svc.AddSubtask(context.Background(), a, tk.Ref, SubtaskText{Text: "once"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	if ids[0] != ids[1] {
		t.Errorf("retry returned subtask %d, want %d", ids[1], ids[0])
	}
	f.wantSubtasks(tk, "once")
}

func TestRemovedSubtaskIDsAreNeverReused(t *testing.T) {
	for _, where := range []string{"same ticket", "another ticket"} {
		t.Run(where, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			next := tk
			if where == "another ticket" {
				next = f.mustCreate(f.alice, Fields{Title: "Other"})
			}
			f.mustSubtask(f.alice, tk, "a", nil)
			newest := f.mustSubtask(f.alice, tk, "b", nil)
			if _, err := f.svc.RemoveSubtask(context.Background(), f.actor(f.alice), newest.ID); err != nil {
				t.Fatal(err)
			}
			added := f.mustSubtask(f.alice, next, "c", nil)
			if added.ID == newest.ID {
				t.Errorf("the new subtask got the removed ID %d", newest.ID)
			}
			for name, call := range subtaskCalls(f, tk, newest.ID) {
				if name != "add" {
					wantField(t, call(f.alice), contract.NotFound, "subtask")
				}
			}
			if items := f.show(next).Subtasks.Items; !slices.Contains(items, added) {
				t.Errorf("subtasks = %+v, want %+v among them", items, added)
			}
		})
	}
}
