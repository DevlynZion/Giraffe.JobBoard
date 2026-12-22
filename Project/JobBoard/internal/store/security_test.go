package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func openSecurityTest(t *testing.T) *Store {
	t.Helper()
	return openTest(t, t.TempDir(), Options{SecurityMigrations: embeddedSecurityMigrations()})
}

func securityWrite(t *testing.T, s *Store, fn func(sec *Security) error) {
	t.Helper()
	if err := s.SecurityWrite(context.Background(), fn); err != nil {
		t.Fatalf("SecurityWrite: %v", err)
	}
}

func readEvents(t *testing.T, s *Store) []SecurityEvent {
	t.Helper()
	var events []SecurityEvent
	err := s.SecurityRead(context.Background(), func(sec *Security) error {
		var err error
		events, err = sec.Events(context.Background())
		return err
	})
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return events
}

func highWaterCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.Security.Reader.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM counter_high_water").Scan(&n); err != nil {
		t.Fatalf("count counter_high_water: %v", err)
	}
	return n
}

func TestSecurityMigrationCreatesTables(t *testing.T) {
	s := openSecurityTest(t)
	for _, name := range []string{"security_event", "revoked_credential", "account_state", "counter_high_water", "security_event_at"} {
		var found string
		err := s.Security.Reader.QueryRowContext(context.Background(), "SELECT name FROM sqlite_schema WHERE name = ?", name).Scan(&found)
		if err != nil {
			t.Errorf("%s missing from security.db: %v", name, err)
		}
	}
	var fks int
	if err := s.Security.Reader.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM sqlite_schema s, pragma_foreign_key_list(s.name) WHERE s.type = 'table'").Scan(&fks); err != nil {
		t.Fatalf("foreign keys: %v", err)
	}
	if fks != 0 {
		t.Errorf("security.db has %d foreign keys, want none", fks)
	}
}

func TestAppendEventsReadBackInOrder(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	want := []SecurityEvent{
		{At: base, Event: "signin.ok", AccountID: 7, AccountName: "ana", SessionID: 3, Interface: "web", SourceIP: "10.0.0.1"},
		{At: base.Add(time.Second), Event: "token.create", AccountID: 7, AccountName: "ana", TokenID: 11, Interface: "cli", BoardKey: "GJ", Details: json.RawMessage(`{"name":"laptop"}`)},
		{At: base.Add(2 * time.Second), Event: "restore"},
	}
	securityWrite(t, s, func(sec *Security) error {
		for _, ev := range want[:2] {
			if err := sec.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	securityWrite(t, s, func(sec *Security) error { return sec.AppendEvent(ctx, want[2]) })
	got := readEvents(t, s)
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i := range want {
		w := want[i]
		g := got[i]
		if g.ID == 0 {
			t.Errorf("event %d has no ID", i)
		}
		if i > 0 && g.ID <= got[i-1].ID {
			t.Errorf("event %d ID %d not after %d", i, g.ID, got[i-1].ID)
		}
		if !g.At.Equal(w.At) || g.Event != w.Event || g.AccountID != w.AccountID || g.AccountName != w.AccountName ||
			g.TokenID != w.TokenID || g.SessionID != w.SessionID || g.Interface != w.Interface ||
			g.SourceIP != w.SourceIP || g.BoardKey != w.BoardKey || !bytes.Equal(g.Details, w.Details) {
			t.Errorf("event %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestAppendEventStoresEmptyFieldsAsNull(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	securityWrite(t, s, func(sec *Security) error {
		return sec.AppendEvent(ctx, SecurityEvent{At: time.UnixMilli(1), Event: "restore"})
	})
	var nulls int
	err := s.Security.Reader.QueryRowContext(ctx, `SELECT
		(account_id IS NULL) + (account_name IS NULL) + (token_id IS NULL) + (session_id IS NULL) +
		(interface IS NULL) + (source_ip IS NULL) + (board_key IS NULL) + (details IS NULL)
		FROM security_event`).Scan(&nulls)
	if err != nil {
		t.Fatalf("read nulls: %v", err)
	}
	if nulls != 8 {
		t.Fatalf("%d of 8 optional columns are NULL", nulls)
	}
}

func TestAppendEventRejectsBadInput(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	for name, ev := range map[string]SecurityEvent{
		"no time":     {Event: "signin.ok"},
		"no event":    {At: time.UnixMilli(1)},
		"bad details": {At: time.UnixMilli(1), Event: "signin.ok", Details: json.RawMessage(`{`)},
		"long event":  {At: time.UnixMilli(1), Event: string(bytes.Repeat([]byte("x"), 65))},
	} {
		if err := s.SecurityWrite(ctx, func(sec *Security) error { return sec.AppendEvent(ctx, ev) }); err == nil {
			t.Errorf("%s: AppendEvent accepted it", name)
		}
	}
	if got := readEvents(t, s); len(got) != 0 {
		t.Fatalf("got %d events, want none", len(got))
	}
}

func TestEnsureHighWaterRaisesInBlocks(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	steps := []struct {
		number int64
		want   int64
	}{
		{number: 1, want: 100},
		{number: 2, want: 100},
		{number: 99, want: 100},
		{number: 100, want: 100},
		{number: 101, want: 200},
		{number: 150, want: 200},
		{number: 450, want: 500},
		{number: 3, want: 500},
	}
	for _, step := range steps {
		var got int64
		securityWrite(t, s, func(sec *Security) error {
			var err error
			got, err = sec.EnsureHighWater(ctx, "GJ", CounterTicket, step.number)
			return err
		})
		if got != step.want {
			t.Fatalf("EnsureHighWater(%d) = %d, want %d", step.number, got, step.want)
		}
	}
	var marks []CounterHighWater
	if err := s.SecurityRead(ctx, func(sec *Security) error {
		var err error
		marks, err = sec.HighWaters(ctx)
		return err
	}); err != nil {
		t.Fatalf("HighWaters: %v", err)
	}
	if len(marks) != 1 || marks[0] != (CounterHighWater{BoardKey: "GJ", Kind: CounterTicket, HighWater: 500}) {
		t.Fatalf("marks = %+v", marks)
	}
}

func TestEnsureHighWaterWritesOnlyWhenPassed(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	securityWrite(t, s, func(sec *Security) error {
		mark, err := sec.EnsureHighWater(ctx, "GJ", CounterEpic, 0)
		if err != nil {
			return err
		}
		if mark != 0 {
			t.Errorf("mark for 0 = %d, want 0", mark)
		}
		return nil
	})
	if n := highWaterCount(t, s); n != 0 {
		t.Fatalf("number 0 wrote %d rows", n)
	}
	securityWrite(t, s, func(sec *Security) error {
		_, err := sec.EnsureHighWater(ctx, "GJ", CounterEpic, 1)
		return err
	})
	var changes int
	err := s.Security.Writer.QueryRowContext(ctx, "SELECT total_changes()").Scan(&changes)
	if err != nil {
		t.Fatalf("total_changes: %v", err)
	}
	securityWrite(t, s, func(sec *Security) error {
		for n := int64(1); n <= 100; n++ {
			if _, err := sec.EnsureHighWater(ctx, "GJ", CounterEpic, n); err != nil {
				return err
			}
		}
		return nil
	})
	var after int
	if err := s.Security.Writer.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		t.Fatalf("total_changes: %v", err)
	}
	if after != changes {
		t.Fatalf("numbers below the mark changed %d rows", after-changes)
	}
}

func TestEnsureHighWaterKeepsBoardsAndKindsApart(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	securityWrite(t, s, func(sec *Security) error {
		for _, c := range []struct {
			board  string
			kind   CounterKind
			number int64
		}{{"GJ", CounterTicket, 250}, {"GJ", CounterEpic, 5}, {"OPS", CounterTicket, 101}} {
			if _, err := sec.EnsureHighWater(ctx, c.board, c.kind, c.number); err != nil {
				return err
			}
		}
		return nil
	})
	var marks []CounterHighWater
	if err := s.SecurityRead(ctx, func(sec *Security) error {
		var err error
		marks, err = sec.HighWaters(ctx)
		return err
	}); err != nil {
		t.Fatalf("HighWaters: %v", err)
	}
	want := []CounterHighWater{
		{BoardKey: "GJ", Kind: CounterEpic, HighWater: 100},
		{BoardKey: "GJ", Kind: CounterTicket, HighWater: 300},
		{BoardKey: "OPS", Kind: CounterTicket, HighWater: 200},
	}
	if len(marks) != len(want) {
		t.Fatalf("marks = %+v, want %+v", marks, want)
	}
	for i := range want {
		if marks[i] != want[i] {
			t.Errorf("mark %d = %+v, want %+v", i, marks[i], want[i])
		}
	}
}

func TestEnsureHighWaterRejectsUnknownKind(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	err := s.SecurityWrite(ctx, func(sec *Security) error {
		_, err := sec.EnsureHighWater(ctx, "GJ", CounterKind("comment"), 1)
		return err
	})
	if err == nil {
		t.Fatal("EnsureHighWater accepted an unknown kind")
	}
}

func readRevoked(t *testing.T, s *Store) []RevokedCredential {
	t.Helper()
	var revoked []RevokedCredential
	err := s.SecurityRead(context.Background(), func(sec *Security) error {
		var err error
		revoked, err = sec.RevokedCredentials(context.Background())
		return err
	})
	if err != nil {
		t.Fatalf("RevokedCredentials: %v", err)
	}
	return revoked
}

func TestRecordRevokedIsIdempotent(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	first := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	ref := []byte{0xde, 0xad, 0xbe, 0xef}
	for i := range 3 {
		securityWrite(t, s, func(sec *Security) error {
			return sec.RecordRevoked(ctx, CredentialToken, ref, first.Add(time.Duration(i)*time.Hour))
		})
	}
	securityWrite(t, s, func(sec *Security) error { return sec.RecordRevoked(ctx, CredentialPasskey, ref, first) })
	got := readRevoked(t, s)
	want := []RevokedCredential{
		{Kind: CredentialPasskey, Ref: ref, RevokedAt: first},
		{Kind: CredentialToken, Ref: ref, RevokedAt: first},
	}
	if len(got) != len(want) {
		t.Fatalf("revoked = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || !bytes.Equal(got[i].Ref, want[i].Ref) || !got[i].RevokedAt.Equal(want[i].RevokedAt) {
			t.Errorf("revoked %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestRecordRevokedRejectsBadInput(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	for name, call := range map[string]func(sec *Security) error{
		"unknown kind": func(sec *Security) error {
			return sec.RecordRevoked(ctx, CredentialKind("password"), []byte{1}, time.UnixMilli(1))
		},
		"empty ref": func(sec *Security) error { return sec.RecordRevoked(ctx, CredentialToken, nil, time.UnixMilli(1)) },
		"no time":   func(sec *Security) error { return sec.RecordRevoked(ctx, CredentialToken, []byte{1}, time.Time{}) },
	} {
		if err := s.SecurityWrite(ctx, call); err == nil {
			t.Errorf("%s: RecordRevoked accepted it", name)
		}
	}
	if got := readRevoked(t, s); len(got) != 0 {
		t.Fatalf("revoked = %+v, want none", got)
	}
}

func TestRecordAccountStateKeepsLatest(t *testing.T) {
	s := openSecurityTest(t)
	ctx := context.Background()
	at := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	securityWrite(t, s, func(sec *Security) error {
		if err := sec.RecordAccountState(ctx, "ana", AccountDisabled, "idle", at); err != nil {
			return err
		}
		if err := sec.RecordAccountState(ctx, "bob", AccountDisabled, "left", at); err != nil {
			return err
		}
		return sec.RecordAccountState(ctx, "ana", AccountActive, "re-enabled by owner", at.Add(time.Hour))
	})
	var states []AccountState
	if err := s.SecurityRead(ctx, func(sec *Security) error {
		var err error
		states, err = sec.AccountStates(ctx)
		return err
	}); err != nil {
		t.Fatalf("AccountStates: %v", err)
	}
	want := []AccountState{
		{AccountName: "ana", State: AccountActive, Reason: "re-enabled by owner", ChangedAt: at.Add(time.Hour)},
		{AccountName: "bob", State: AccountDisabled, Reason: "left", ChangedAt: at},
	}
	if len(states) != len(want) {
		t.Fatalf("states = %+v, want %+v", states, want)
	}
	for i := range want {
		if states[i] != want[i] {
			t.Errorf("state %d = %+v, want %+v", i, states[i], want[i])
		}
	}
	var one AccountState
	var found, missing bool
	if err := s.SecurityRead(ctx, func(sec *Security) error {
		var err error
		if one, found, err = sec.AccountState(ctx, "ana"); err != nil {
			return err
		}
		_, missing, err = sec.AccountState(ctx, "carol")
		return err
	}); err != nil {
		t.Fatalf("AccountState: %v", err)
	}
	if !found || one != want[0] || missing {
		t.Errorf("AccountState(ana) = %+v, %v; AccountState(carol) found = %v", one, found, missing)
	}
	if err := s.SecurityWrite(ctx, func(sec *Security) error {
		return sec.RecordAccountState(ctx, "ana", AccountStatus("deleted"), "", at)
	}); err == nil {
		t.Error("RecordAccountState accepted an unknown state")
	}
}

func TestWriteSecurityThenTaskOrder(t *testing.T) {
	ctx := context.Background()
	event := SecurityEvent{At: time.UnixMilli(1), Event: "token.revoke"}

	t.Run("security first, kept when task fails", func(t *testing.T) {
		s := openSecurityTest(t)
		taskErr := errors.New("task failed")
		err := s.WriteSecurityThenTask(ctx,
			func(sec *Security) error { return sec.AppendEvent(ctx, event) },
			func(_ *Queries) error {
				if got := readEvents(t, s); len(got) != 1 {
					t.Errorf("security write not committed before task: %d events", len(got))
				}
				return taskErr
			})
		if !errors.Is(err, taskErr) {
			t.Fatalf("err = %v, want task error", err)
		}
		if got := readEvents(t, s); len(got) != 1 {
			t.Fatalf("got %d events, want 1", len(got))
		}
	})

	t.Run("task skipped when security fails", func(t *testing.T) {
		s := openSecurityTest(t)
		ran := false
		err := s.WriteSecurityThenTask(ctx,
			func(sec *Security) error { return sec.AppendEvent(ctx, SecurityEvent{Event: "token.revoke"}) },
			func(_ *Queries) error {
				ran = true
				return nil
			})
		if !errors.Is(err, ErrMissingTime) {
			t.Fatalf("err = %v, want ErrMissingTime", err)
		}
		if ran {
			t.Fatal("task write ran after the security write failed")
		}
	})

	t.Run("both commit", func(t *testing.T) {
		s := openSecurityTest(t)
		err := s.WriteSecurityThenTask(ctx,
			func(sec *Security) error { return sec.AppendEvent(ctx, event) },
			func(q *Queries) error { return insertVersion(ctx, q, 100) })
		if err != nil {
			t.Fatalf("WriteSecurityThenTask: %v", err)
		}
		if got := readEvents(t, s); len(got) != 1 {
			t.Fatalf("got %d events, want 1", len(got))
		}
		if got := versionsOf(appliedVersions(t, s.ReadTx)); len(got) != 1 || got[0] != 100 {
			t.Fatalf("task versions = %v, want [100]", got)
		}
	})
}

func TestSecurityEventPageReadsItsIndexInOrder(t *testing.T) {
	s := openSecurityTest(t)
	plan := queryPlan(t, s.Security.Reader, "security.sql", "ListSecurityEventPage")
	if plan != "SEARCH security_event USING INDEX security_event_at (at>? AND at<?)" {
		t.Errorf("ListSecurityEventPage does not read security_event_at in order:\n%s", plan)
	}
}
