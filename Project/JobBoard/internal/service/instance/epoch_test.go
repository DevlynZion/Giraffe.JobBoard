package instance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type epochFixture struct {
	*maintenanceFixture
	epochs *Epochs
	ended  int64
}

func newEpochFixture(t *testing.T) *epochFixture {
	t.Helper()
	f := &epochFixture{maintenanceFixture: newMaintenanceFixture(t)}
	f.epochs = NewEpochs(f.st, write.New(f.st, func() time.Time { return start }), func(_ *write.W, epoch int64) error {
		f.ended = epoch
		return nil
	})
	return f
}

func (f *epochFixture) security(fn func(sec *store.Security) error) {
	f.t.Helper()
	if err := f.st.SecurityWrite(context.Background(), fn); err != nil {
		f.t.Fatal(err)
	}
}

func (f *epochFixture) revoked(kind store.CredentialKind, ref ...byte) {
	f.t.Helper()
	f.security(func(sec *store.Security) error { return sec.RecordRevoked(context.Background(), kind, ref, start) })
}

func (f *epochFixture) state(name string, state store.AccountStatus, at time.Time) {
	f.t.Helper()
	f.security(func(sec *store.Security) error {
		return sec.RecordAccountState(context.Background(), name, state, "left", at)
	})
}

func (f *epochFixture) want(query string, want int64) {
	f.t.Helper()
	var got int64
	if err := f.st.Task.Reader.QueryRow(query).Scan(&got); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	if got != want {
		f.t.Errorf("%s = %d, want %d", query, got, want)
	}
}

func (f *epochFixture) reapply(want Reapplied) {
	f.t.Helper()
	if got, err := f.epochs.Reapply(context.Background()); err != nil || got != want {
		f.t.Fatalf("Reapply = %+v, %v, want %+v", got, err, want)
	}
}

func TestReapplyRevokesEveryKindOfCredentialOnce(t *testing.T) {
	f := newEpochFixture(t)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 1, 1)`)
	f.exec(`INSERT INTO passkey (id, account_id, credential_id, public_key, name, created_at) VALUES (1, 1, x'03', x'00', 'a', 1), (2, 1, x'04', x'00', 'b', 1)`)
	f.exec(`INSERT INTO enrollment_credential (board_id, secret_hash, created_at, expires_at) VALUES (1, x'05', 1, 2)`)
	f.exec(`INSERT INTO invitation (kind, code_hash, account_id, created_at, expires_at, used_at) VALUES ('invite', x'06', NULL, 1, 2, NULL), ('recovery', x'07', 1, 1, 2, NULL), ('invite', x'08', NULL, 1, 2, 2)`)
	f.revoked(store.CredentialToken, 1)
	f.revoked(store.CredentialPasskey, 3)
	f.revoked(store.CredentialEnrollment, 5)
	f.revoked(store.CredentialInvitation, 6)
	f.revoked(store.CredentialInvitation, 7)
	f.revoked(store.CredentialInvitation, 8)
	f.revoked(store.CredentialToken, 99)

	f.reapply(Reapplied{Credentials: 5})
	at := start.UnixMilli()
	f.want(`SELECT revoked_at FROM api_token WHERE id = 11`, at)
	f.want(`SELECT revoked_at FROM passkey WHERE id = 1`, at)
	f.want(`SELECT COUNT(*) FROM passkey WHERE revoked_at IS NULL`, 1)
	f.want(`SELECT revoked_at FROM enrollment_credential`, at)
	f.want(`SELECT COUNT(*) FROM invitation WHERE revoked_at IS NOT NULL AND used_at IS NULL`, 2)
	f.want(`SELECT COUNT(*) FROM invitation WHERE revoked_at IS NULL AND used_at IS NOT NULL`, 1)
	f.reapply(Reapplied{})
}

func TestReapplyFollowsTheLatestAccountStates(t *testing.T) {
	f := newEpochFixture(t)
	created := start.Add(-time.Hour)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, state, disabled_at, disabled_reason, created_at) VALUES
		(3, 'back', 'back', 'agent', 'disabled', 5, 'idle', 1), (4, 'reused', 'reused', 'agent', 'active', NULL, NULL, ?)`, created.UnixMilli())
	f.state("robot", store.AccountDisabled, start)
	f.state("back", store.AccountActive, start)
	f.state("reused", store.AccountDisabled, created.Add(-time.Minute))
	f.state("zion", store.AccountActive, start)
	f.state("lost", store.AccountDisabled, start)

	f.reapply(Reapplied{Accounts: 2})
	f.want(`SELECT COUNT(*) FROM account WHERE name = 'robot' AND state = 'disabled' AND disabled_reason = 'left'`, 1)
	f.want(`SELECT disabled_at FROM account WHERE name = 'robot'`, start.UnixMilli())
	f.want(`SELECT COUNT(*) FROM account WHERE name = 'back' AND state = 'active' AND disabled_at IS NULL`, 1)
	f.want(`SELECT COUNT(*) FROM account WHERE name = 'reused' AND state = 'active'`, 1)
	f.reapply(Reapplied{})
}

func TestStartRaisesTheEpochAndTheCountersAndRecordsTheRestore(t *testing.T) {
	f := newEpochFixture(t)
	f.exec(`INSERT INTO board (id, key, name, next_ticket_number, next_epic_number, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 5, 2, 1, 1), (2, 'AB', 'AB', 205, 1, 1, 1)`)
	f.security(func(sec *store.Security) error {
		for _, m := range []struct {
			key    string
			kind   store.CounterKind
			number int64
		}{{"GJ", store.CounterTicket, 101}, {"GJ", store.CounterEpic, 3}, {"AB", store.CounterTicket, 150}} {
			if _, err := sec.EnsureHighWater(context.Background(), m.key, m.kind, m.number); err != nil {
				return err
			}
		}
		return nil
	})
	epoch, err := f.epochs.Start(context.Background(), "the-backup")
	if err != nil || epoch != (Epoch{Number: 2, RestoredAt: start}) || f.ended != 2 {
		t.Fatalf("Start = %+v, %v, claims ended for epoch %d", epoch, err, f.ended)
	}
	f.want(`SELECT next_ticket_number FROM board WHERE key = 'GJ'`, 201)
	f.want(`SELECT next_epic_number FROM board WHERE key = 'GJ'`, 101)
	f.want(`SELECT next_ticket_number FROM board WHERE key = 'AB'`, 205)
	f.want(`SELECT next_epic_number FROM board WHERE key = 'AB'`, 1)
	f.want(`SELECT COUNT(*) FROM activity WHERE action = 'instance.restore' AND old_value = '1' AND new_value = '2'`, 1)
	status, err := f.m.Status(context.Background())
	if err != nil || !status.RestoredAt.Equal(start) {
		t.Errorf("status = %+v, %v, want restored at %v", status, err, start)
	}
	var found []store.SecurityEvent
	f.security(func(sec *store.Security) error {
		found, err = sec.Events(context.Background())
		return err
	})
	if len(found) != 1 || found[0].Event != EventRestore || found[0].Interface != "cli" || string(found[0].Details) != `{"backup":"the-backup","epoch":2}` {
		t.Errorf("security events = %+v", found)
	}
}

func TestStartRefusesToLockOutEveryHuman(t *testing.T) {
	f := newEpochFixture(t)
	f.state("zion", store.AccountDisabled, start)
	if _, err := f.epochs.Start(context.Background(), "b"); !errors.Is(err, errs.ErrConflict) {
		t.Fatalf("Start = %v, want a conflict", err)
	}
	if row := readRow(t, f.st); row.Epoch != 1 || row.RestoredAt.Valid {
		t.Errorf("a refused restore left epoch %d, restored at %v", row.Epoch, row.RestoredAt)
	}
	f.reapply(Reapplied{Accounts: 1})
}

func TestInitReportsARestoreOnTheFirstStartOnly(t *testing.T) {
	f := newEpochFixture(t)
	if _, err := f.epochs.Start(context.Background(), "b"); err != nil {
		t.Fatal(err)
	}
	clk, started := initService(t, f.st, start.Add(time.Minute))
	if !started.RestoredAt.Equal(start) || started.Created {
		t.Fatalf("first start after a restore = %+v", started)
	}
	tick(t, clk, start.Add(time.Minute+TickInterval))
	if _, started = initService(t, f.st, start.Add(time.Hour)); !started.RestoredAt.IsZero() {
		t.Errorf("second start = %+v, want no restore", started)
	}
}
