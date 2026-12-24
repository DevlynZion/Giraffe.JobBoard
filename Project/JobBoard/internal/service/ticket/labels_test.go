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

func (f *fixture) addLabel(p auth.Principal, tk Ticket, name string) (Ticket, error) {
	f.t.Helper()
	return f.svc.AddLabel(context.Background(), f.actor(p), tk.Ref, LabelName{Name: name})
}

func (f *fixture) removeLabel(p auth.Principal, tk Ticket, name string) (Ticket, error) {
	f.t.Helper()
	return f.svc.RemoveLabel(context.Background(), f.actor(p), tk.Ref, name)
}

func (f *fixture) mustLabel(p auth.Principal, tk Ticket, name string) Ticket {
	f.t.Helper()
	got, err := f.addLabel(p, tk, name)
	if err != nil {
		f.t.Fatalf("AddLabel(%s, %q) as %s: %v", tk.Ref, name, p.Name, err)
	}
	return got
}

func (f *fixture) boardLabels(key string) []string {
	f.t.Helper()
	names, err := f.svc.ListLabels(context.Background(), f.alice.AccountID, key)
	if err != nil {
		f.t.Fatalf("ListLabels(%s): %v", key, err)
	}
	return names
}

func wantLabels(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("labels = %q, want %q", got, want)
	}
}

func TestAddLabelCreatesItOnFirstUse(t *testing.T) {
	f := newFixture(t)
	first := f.mustCreate(f.alice, Fields{Title: "First"})
	second := f.mustCreate(f.alice, Fields{Title: "Second"})
	got := f.mustLabel(f.robot, first, "  Backend ")
	wantLabels(t, got.Labels, "Backend")
	if got.Revision != 2 || got.UpdatedBy != "robot" || !got.UpdatedAt.After(first.UpdatedAt) {
		t.Errorf("after add: revision %d, updated by %q at %v", got.Revision, got.UpdatedBy, got.UpdatedAt)
	}
	field, oldValue, newValue := f.lastActivity(first, ActionEdit)
	if field != FieldLabels || oldValue != "" || newValue != `"Backend"` {
		t.Errorf("add activity = %s %s -> %s", field, oldValue, newValue)
	}
	wantLabels(t, f.mustLabel(f.alice, second, "bACKEND").Labels, "Backend")
	wantLabels(t, f.boardLabels("GJ"), "Backend")
	if n := f.count(`SELECT COUNT(*) FROM label`); n != 1 {
		t.Errorf("label rows = %d, want 1", n)
	}
	var change string
	if err := f.st.Task.Reader.QueryRow(`SELECT change FROM board_event WHERE entity = 'ticket' AND entity_id = ? ORDER BY seq DESC LIMIT 1`, first.ID).Scan(&change); err != nil {
		t.Fatal(err)
	}
	if change != `{"id":"GJ-1","labels":["Backend"],"revision":2}` {
		t.Errorf("event change = %s", change)
	}
}

func TestAddLabelIsIdempotent(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustLabel(f.alice, tk, "ui")
	events := f.count(`SELECT COUNT(*) FROM board_event`)
	got := f.mustLabel(f.robot, tk, "UI")
	wantLabels(t, got.Labels, "ui")
	if got.Revision != 2 || got.UpdatedBy != "alice" {
		t.Errorf("no-op add: revision %d, updated by %q", got.Revision, got.UpdatedBy)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event`); n != events {
		t.Errorf("no-op add wrote %d board events", n-events)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = ?`, ActionEdit); n != 1 {
		t.Errorf("label history entries = %d, want 1", n)
	}
}

func TestLabelNameRules(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for name, code := range map[string]contract.Code{
		"":                      contract.InvalidInput,
		"  \t ":                 contract.InvalidInput,
		"two\nlines":            contract.InvalidInput,
		"esc\x1b[31m":           contract.InvalidInput,
		"next\u0085line":        contract.InvalidInput,
		"bad\xff":               contract.InvalidInput,
		".":                     contract.InvalidInput,
		" .. ":                  contract.InvalidInput,
		strings.Repeat("é", 51): contract.TooLarge,
	} {
		_, err := f.addLabel(f.alice, tk, name)
		wantField(t, err, code, "label")
	}
	if n := f.count(`SELECT COUNT(*) FROM label`); n != 0 {
		t.Errorf("refused names left %d label rows", n)
	}
	longest := strings.Repeat("é", 50)
	wantLabels(t, f.mustLabel(f.alice, tk, " "+longest+" ").Labels, longest)
}

func TestALabelThatLooksLikeASecretNeedsConfirming(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	secret := "ghp_" + strings.Repeat("aB3", 12)
	_, err := f.addLabel(f.alice, tk, " "+secret+" ")
	wantField(t, err, contract.PossibleSecret, "label")
	if d, _ := errs.DetailsOf(err); strings.Contains(err.Error()+d.Reason, secret) {
		t.Errorf("error repeats the secret: %v", err)
	}
	if n := f.count(`SELECT COUNT(*) FROM label`); n != 0 {
		t.Errorf("the refused name left %d label rows", n)
	}
	wantLabels(t, f.mustLabel(f.alice, tk, "token rotation").Labels, "token rotation")
	got, err := f.svc.AddLabel(context.Background(), f.actor(f.alice), tk.Ref, LabelName{Name: secret, ConfirmPossibleSecret: true})
	if err != nil {
		t.Fatalf("confirmed label: %v", err)
	}
	wantLabels(t, got.Labels, secret, "token rotation")
	again := f.mustLabel(f.alice, tk, secret)
	wantLabels(t, again.Labels, secret, "token rotation")
	if again.Revision != got.Revision {
		t.Errorf("no-op add: revision %d, want %d", again.Revision, got.Revision)
	}
	removed, err := f.removeLabel(f.alice, tk, secret)
	if err != nil {
		t.Fatalf("remove without confirming: %v", err)
	}
	wantLabels(t, removed.Labels, "token rotation")
	_, err = f.addLabel(f.alice, tk, secret)
	wantField(t, err, contract.PossibleSecret, "label")
}

func TestDotsInsideALabelNameAreFine(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustLabel(f.alice, tk, "v1.2")
	wantLabels(t, f.mustLabel(f.alice, tk, "...").Labels, "...", "v1.2")
}

func TestAnExistingDotLabelCanBeRemovedButNotAdded(t *testing.T) {
	for _, name := range []string{".", ".."} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (1, ?, ?, 1)`, f.board, name)
			f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (?, 1, 1)`, tk.ID)
			_, err := f.addLabel(f.alice, tk, name)
			wantField(t, err, contract.InvalidInput, "label")
			got, err := f.removeLabel(f.alice, tk, name)
			if err != nil {
				t.Fatal(err)
			}
			wantLabels(t, got.Labels)
			_, err = f.svc.AddLabel(context.Background(), f.actor(f.alice), tk.Ref, LabelName{Name: name, ConfirmPossibleSecret: true})
			wantField(t, err, contract.InvalidInput, "label")
		})
	}
}

func TestLabelLimitPerTicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for i := 1; i <= validate.MaxLabelsPerTicket; i++ {
		f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (?, ?, ?, 1)`, i, f.board, fmt.Sprintf("label-%d", i))
		if i < validate.MaxLabelsPerTicket {
			f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (?, ?, 1)`, tk.ID, i)
		}
	}
	if got := f.mustLabel(f.alice, tk, "label-100"); len(got.Labels) != 100 {
		t.Fatalf("labels = %d, want 100", len(got.Labels))
	}
	_, err := f.addLabel(f.alice, tk, "one more")
	wantField(t, err, contract.TooLarge, "labels")
	if n := f.count(`SELECT COUNT(*) FROM label WHERE name = 'one more'`); n != 0 {
		t.Error("the refused label was created on the board")
	}
	if got := f.mustLabel(f.alice, tk, "LABEL-1"); len(got.Labels) != 100 {
		t.Errorf("existing label at the limit: %d labels", len(got.Labels))
	}
}

func TestRemoveLabel(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	other := f.mustCreate(f.alice, Fields{Title: "Other"})
	f.mustLabel(f.alice, tk, "Backend")
	f.mustLabel(f.alice, tk, "ui")
	f.mustLabel(f.alice, other, "Backend")
	got, err := f.removeLabel(f.robot, tk, " backend ")
	if err != nil {
		t.Fatal(err)
	}
	wantLabels(t, got.Labels, "ui")
	if got.Revision != 4 || got.UpdatedBy != "robot" {
		t.Errorf("after remove: revision %d, updated by %q", got.Revision, got.UpdatedBy)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if field != FieldLabels || oldValue != `"Backend"` || newValue != "" {
		t.Errorf("remove activity = %s %s -> %s", field, oldValue, newValue)
	}
	_, err = f.removeLabel(f.robot, tk, "Backend")
	wantField(t, err, contract.NotFound, "label")
	_, err = f.removeLabel(f.robot, tk, "never used")
	wantField(t, err, contract.NotFound, "label")
	kept, err := f.svc.Show(context.Background(), f.alice.AccountID, other.Ref)
	if err != nil {
		t.Fatal(err)
	}
	wantLabels(t, kept.Labels, "Backend")
	wantLabels(t, f.boardLabels("GJ"), "Backend", "ui")
}

func TestLabelsOfAHeldTicketAreForItsHolderAndHumans(t *testing.T) {
	for _, kind := range []string{"claim", "review_hold"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			tk := f.mustCreate(f.alice, Fields{Title: "Work"})
			f.mustLabel(f.alice, tk, "ui")
			f.claim(tk, f.robot, kind)
			for _, call := range []func(auth.Principal, Ticket, string) (Ticket, error){f.addLabel, f.removeLabel} {
				_, err := call(f.triage, tk, "ui")
				wantCode(t, err, contract.Forbidden)
				if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
					t.Errorf("holder = %q, want robot", d.Holder)
				}
			}
			f.mustLabel(f.robot, tk, "holder")
			wantLabels(t, f.mustLabel(f.alice, tk, "human").Labels, "holder", "human", "ui")
		})
	}
}

func TestLabelChangesNeedMembershipAndATicket(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustLabel(f.alice, tk, "ui")
	_, err := f.addLabel(f.other, tk, "x")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.removeLabel(f.other, tk, "ui")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.addLabel(f.alice, Ticket{Ref: "GJ-99"}, "x")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.addLabel(f.alice, Ticket{Ref: "nope"}, "x")
	wantField(t, err, contract.InvalidInput, "ticket")
	_, err = f.addLabel(auth.Principal{}, tk, "x")
	wantCode(t, err, contract.CodeOf(errs.ErrIdentityNotResolved))
	_, err = f.svc.ListLabels(context.Background(), f.other.AccountID, "GJ")
	wantField(t, err, contract.NotFound, "board")
	_, err = f.svc.ListLabels(context.Background(), 0, "GJ")
	wantCode(t, err, contract.CodeOf(errs.ErrIdentityNotResolved))
}

func TestListLabelsIsPerBoardAndSorted(t *testing.T) {
	f := newFixture(t)
	second := f.addBoard("ZZ", "main")
	f.member(second, f.alice.AccountID, false)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	for _, name := range []string{"ui", "Backend", "api"} {
		f.mustLabel(f.alice, tk, name)
	}
	wantLabels(t, f.boardLabels(" gj "), "api", "Backend", "ui")
	wantLabels(t, f.boardLabels("ZZ"))
	there, err := f.svc.Create(context.Background(), f.actor(f.alice), "ZZ", Fields{Title: "There"})
	if err != nil {
		t.Fatal(err)
	}
	wantLabels(t, f.mustLabel(f.alice, there, "UI").Labels, "UI")
	wantLabels(t, f.boardLabels("ZZ"), "UI")
}

func TestLabelOnAReadyTicketKeepsItsApproval(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Column: "ready"})
	if got := f.mustLabel(f.robot, tk, "ui"); got.Column != Ready || got.ApprovedBy != "alice" {
		t.Errorf("column %q, approved by %q", got.Column, got.ApprovedBy)
	}
}

func TestConcurrentLabelChangesAllApply(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustLabel(f.alice, tk, "old")
	const adders = 8
	failures := make(chan error, adders+1)
	var wg sync.WaitGroup
	for i := range adders {
		wg.Go(func() {
			_, err := f.svc.AddLabel(context.Background(), f.actor(f.robot), tk.Ref, LabelName{Name: fmt.Sprintf("label-%d", i)})
			failures <- err
		})
	}
	wg.Go(func() {
		_, err := f.svc.RemoveLabel(context.Background(), f.actor(f.alice), tk.Ref, "old")
		failures <- err
	})
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Errorf("concurrent change: %v", err)
		}
	}
	got, err := f.svc.Show(context.Background(), f.alice.AccountID, tk.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Labels) != adders || slices.Contains(got.Labels, "old") || got.Revision != adders+3 {
		t.Errorf("labels = %q, revision %d", got.Labels, got.Revision)
	}
}

func TestRemoveLabelReplaysAKeyedRetry(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	a := f.actor(f.alice)
	a.Meta.RequestKey = "label-key"
	a.Meta.RequestHash = write.RequestHash("DELETE", "/labels/ui", nil)
	f.mustLabel(f.alice, tk, "ui")
	for range 2 {
		got, err := f.svc.RemoveLabel(context.Background(), a, tk.Ref, "ui")
		if err != nil || len(got.Labels) != 0 || got.Revision != 3 {
			t.Fatalf("keyed remove: labels %q, revision %d, err %v", got.Labels, got.Revision, err)
		}
	}
}
