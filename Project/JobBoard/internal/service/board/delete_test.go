package board

import (
	"context"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func (f *fixture) delete(key string) (Board, error) {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.svc.Delete(ctx, f.actor(f.alice, ""), key)
	if contract.CodeOf(err) != contract.StepUpRequired {
		return Board{}, err
	}
	return f.svc.Delete(ctx, f.actor(f.alice, f.approve(err)), key)
}

func TestDeleteRefusesABoardThatStillHasTickets(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJ", "Giraffe", "")
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (1, ?, 1, 0, 1, 1)`, b.ID)
	insert := `INSERT INTO ticket (id, board_id, number, title, rank, closed, closed_at, clearout_id, created_at, updated_at) VALUES (?1, ?2, ?1, 'T', 'a', 1, 1, ?3, 1, 1)`
	f.exec(insert, 1, b.ID, 1)
	f.exec(insert, 2, b.ID, nil)
	for _, want := range []string{"GJ still has tickets; close them and clear them out first", "GJ has cleared-out tickets that are not purged yet; delete it after the purge"} {
		_, err := f.delete("GJ")
		wantCode(t, err, contract.Conflict)
		if d, _ := errs.DetailsOf(err); d.Reason != want {
			t.Errorf("reason = %q, want %q", d.Reason, want)
		}
		f.exec(`DELETE FROM ticket WHERE id = 2`)
	}
	f.exec(`DELETE FROM ticket`)
	if _, err := f.delete("GJ"); err != nil {
		t.Errorf("Delete once the tickets are purged: %v", err)
	}
}

func TestATicketCreatedAfterTheApprovalStopsTheDeletion(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJ", "Giraffe", "")
	_, err := f.svc.Delete(context.Background(), f.actor(f.alice, ""), "GJ")
	id := f.approve(err)
	f.exec(`INSERT INTO ticket (board_id, number, title, rank, created_at, updated_at) VALUES (?, 1, 'T', 'a', 1, 1)`, b.ID)
	_, err = f.svc.Delete(context.Background(), f.actor(f.alice, id), "GJ")
	wantCode(t, err, contract.Conflict)
	if n := f.count(`SELECT COUNT(*) FROM board WHERE deleted_at IS NOT NULL`); n != 0 {
		t.Error("the board was deleted")
	}
}

func TestDeleteHidesTheBoardAndKeepsItsKey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create("GJ", "Giraffe", "")
	b, err := f.delete("GJ")
	if err != nil || b.Key != "GJ" || b.Name != "Giraffe" {
		t.Fatalf("Delete = %+v, %v", b, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM board WHERE key = 'GJ' AND deleted_at = ? AND deleted_by = ?`, f.clock().UnixMilli(), f.alice.AccountID); n != 1 {
		t.Error("the row does not say when and by whom it was deleted")
	}
	_, err = f.svc.Get(ctx, f.alice.AccountID, "GJ")
	wantCode(t, err, contract.NotFound)
	if boards, err := f.svc.List(ctx, f.alice.AccountID, false); err != nil || len(boards) != 0 {
		t.Errorf("List = %+v, %v", boards, err)
	}
	_, err = f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Again", "")
	wantCode(t, err, contract.InvalidInput)
	_, err = f.delete("GJ")
	wantCode(t, err, contract.NotFound)
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'board.delete' AND board_id = ? AND message = 'Deleted board GJ "Giraffe"'`, b.ID); n != 1 {
		t.Errorf("%d activity entries, want 1", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE board_id = ? AND change = '{"deleted":true}'`, b.ID); n != 1 {
		t.Errorf("%d board events, want 1", n)
	}
	err = f.st.SecurityRead(ctx, func(sec *store.Security) error {
		events, err := sec.Events(ctx)
		if err != nil {
			return err
		}
		if last := events[len(events)-1]; last.Event != "board.delete" || last.BoardKey != "GJ" || last.AccountName != "alice" {
			t.Errorf("last security event = %+v", last)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOnlyAnAdministratorDeletesABoard(t *testing.T) {
	f := newFixture(t)
	f.create("GJ", "Giraffe", "")
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{f.robot, noAdmin} {
		_, err := f.svc.Delete(context.Background(), f.actor(p, ""), "GJ")
		wantCode(t, err, contract.Forbidden)
	}
}
