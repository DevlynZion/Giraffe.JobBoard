package account

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var fixedNow = time.UnixMilli(1_700_000_000_000).UTC()

func setup(t *testing.T) (*store.Store, *Service) {
	t.Helper()
	s, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	exec(t, s, `INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (1, 'claude', 'Claude', 'builtin', 1)`)
	exec(t, s, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'AB', 'Alpha', 1, 1)`)
	clock := func() time.Time { return fixedNow }
	return s, New(s, write.New(s, clock), clock)
}

func exec(t *testing.T, s *store.Store, query string, args ...any) {
	t.Helper()
	if _, err := s.Task.Writer.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func queryInt(t *testing.T, s *store.Store, query string, args ...any) int64 {
	t.Helper()
	var n sql.NullInt64
	if err := s.Task.Reader.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n.Int64
}

func human(t *testing.T, svc *Service, name string) Account {
	t.Helper()
	a, err := svc.CreateHuman(context.Background(), name, "", 0)
	if err != nil {
		t.Fatalf("CreateHuman(%q): %v", name, err)
	}
	return a
}

func agent(t *testing.T, svc *Service, name string) Account {
	t.Helper()
	a, err := svc.CreateAgent(context.Background(), name, 1, 0)
	if err != nil {
		t.Fatalf("CreateAgent(%q): %v", name, err)
	}
	return a
}

func wantCode(t *testing.T, err error, code contract.Code, reason string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want %s, got nil", code)
	}
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("code = %s, want %s (%v)", got, code, err)
	}
	if reason != "" && !strings.Contains(err.Error(), reason) {
		t.Fatalf("error %q does not mention %q", err, reason)
	}
}

func humanMeta(id int64) write.Meta {
	return write.Meta{ActorID: id, Interface: write.InterfaceWeb}
}

func TestCreateSetsKindAndFields(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	alice, err := svc.CreateHuman(ctx, "alice", "  Alice Smith ", 0)
	if err != nil {
		t.Fatal(err)
	}
	if alice.Kind != auth.KindHuman || alice.DisplayName != "Alice Smith" || alice.State != store.AccountActive || !alice.CreatedAt.Equal(fixedNow) {
		t.Fatalf("human = %+v", alice)
	}
	bot, err := svc.CreateAgent(ctx, "claude@feat-login", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bot.Kind != auth.KindAgent || bot.AgentProductID != 1 || bot.DisplayName != "" {
		t.Fatalf("agent = %+v", bot)
	}
	if got := bot.Label(); got != "claude@feat-login (agent)" {
		t.Fatalf("Label = %q", got)
	}
	if got := human(t, svc, "bob").DisplayName; got != "bob" {
		t.Fatalf("empty display name = %q, want the name", got)
	}
	unknown, err := svc.CreateAgent(ctx, "agent@fix-auth", 0, 0)
	if err != nil || unknown.AgentProductID != 0 {
		t.Fatalf("agent without product = %+v, %v", unknown, err)
	}
}

func TestCreateRecordsActivity(t *testing.T) {
	s, svc := setup(t)
	a := agent(t, svc, "claude@feat-login")
	if n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.create' AND actor_id IS NULL AND board_id IS NULL AND interface = 'system' AND message = ?`, "Created "+a.Label()); n != 1 {
		t.Fatalf("account.create entries = %d", n)
	}
}

func TestKindNeverChanges(t *testing.T) {
	s, svc := setup(t)
	a := agent(t, svc, "claude@feat-login")
	_, err := s.Task.Writer.ExecContext(context.Background(), `UPDATE account SET kind = 'human' WHERE id = ?`, a.ID)
	if err == nil {
		t.Fatal("changing the kind succeeded")
	}
}

func TestInvalidNamesRejected(t *testing.T) {
	_, svc := setup(t)
	for _, name := range []string{"", "-alice", "al ice", "alice\u200b", strings.Repeat("a", 65)} {
		_, err := svc.CreateHuman(context.Background(), name, "", 0)
		wantCode(t, err, contract.InvalidInput, "names are")
	}
}

func TestLookAlikeNamesRejected(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	human(t, svc, "alice")
	_, err := svc.CreateHuman(ctx, "alice", "", 0)
	wantCode(t, err, contract.InvalidInput, "name is already taken")
	for _, name := range []string{"ALICE", "\u0430lice", "ａlice", "alíce"} {
		_, err := svc.CreateAgent(ctx, name, 1, 0)
		wantCode(t, err, contract.InvalidInput, "name looks like an existing account")
	}
}

func TestDisabledNamesStayReserved(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	_, err := svc.CreateAgent(ctx, "claude@feat-login", 1, 0)
	wantCode(t, err, contract.InvalidInput, "name is already taken")
	_, err = svc.CreateAgent(ctx, "Claude@Feat-Login", 1, 0)
	wantCode(t, err, contract.InvalidInput, "name looks like an existing account")
}

func TestUniqueAgentNameAddsSuffix(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	got, err := svc.UniqueAgentName(ctx, "claude@feat-login")
	if err != nil || got != "claude@feat-login" {
		t.Fatalf("free name = %q, %v", got, err)
	}
	agent(t, svc, "claude@feat-login")
	got, err = svc.UniqueAgentName(ctx, "claude@feat-login")
	if err != nil || got != "claude@feat-login-2" {
		t.Fatalf("taken once = %q, %v", got, err)
	}
	second := agent(t, svc, "claude@feat-login-2")
	if err := svc.Disable(ctx, second.ID, write.Meta{}, ""); err != nil {
		t.Fatal(err)
	}
	agent(t, svc, "CLAUDE@feat-login-3")
	got, err = svc.UniqueAgentName(ctx, "claude@feat-login")
	if err != nil || got != "claude@feat-login-4" {
		t.Fatalf("taken by disabled and look-alike = %q, %v", got, err)
	}
	if _, err := svc.CreateAgent(ctx, got, 1, 0); err != nil {
		t.Fatalf("CreateAgent(%q): %v", got, err)
	}
}

func TestUniqueAgentNameRejectsBadBase(t *testing.T) {
	_, svc := setup(t)
	_, err := svc.UniqueAgentName(context.Background(), "bad name")
	wantCode(t, err, contract.InvalidInput, "names are")
	long := strings.Repeat("a", 64)
	agent(t, svc, long)
	_, err = svc.UniqueAgentName(context.Background(), long)
	wantCode(t, err, contract.InvalidInput, "too long to add a suffix")
}

func TestCreateChecksReferences(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	_, err := svc.CreateAgent(ctx, "claude@x", 99, 0)
	wantCode(t, err, contract.NotFound, "no such product")
	_, err = svc.CreateAgent(ctx, "claude@x", 1, 99)
	wantCode(t, err, contract.NotFound, "no such enrollment credential")
	_, err = svc.CreateHuman(ctx, "carol", "", 99)
	wantCode(t, err, contract.NotFound, "no such invitation")
}

func TestDisableWritesSecurityStoreFirst(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	if err := s.Task.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err == nil {
		t.Fatal("Disable succeeded with the task store closed")
	}
	var states []store.AccountState
	var events []store.SecurityEvent
	err := s.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		if states, err = sec.AccountStates(ctx); err != nil {
			return err
		}
		events, err = sec.Events(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].AccountName != bot.Name || states[0].State != store.AccountDisabled || states[0].Reason != "unused for 14 days" || !states[0].ChangedAt.Equal(fixedNow) {
		t.Fatalf("account_state = %+v", states)
	}
	if len(events) != 1 || events[0].Event != EventDisable || events[0].AccountID != bot.ID || events[0].Interface != "system" {
		t.Fatalf("security events = %+v", events)
	}
	if got := queryInt(t, s, `SELECT count(*) FROM account WHERE id = ? AND state = 'active'`, bot.ID); got != 1 {
		t.Fatal("task store changed although its write failed")
	}
}

func TestDisableBySystem(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Disabled() || got.DisabledBy != 0 || got.DisabledReason != "unused for 14 days" || !got.DisabledAt.Equal(fixedNow) {
		t.Fatalf("disabled account = %+v", got)
	}
	n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.disable' AND actor_id IS NULL AND interface = 'system' AND message = ?`,
		"Disabled claude@feat-login (agent), reason: unused for 14 days")
	if n != 1 {
		t.Fatalf("system account.disable entries = %d", n)
	}
}

func TestDisableByHuman(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	bob := human(t, svc, "bob")
	if err := svc.Disable(ctx, bob.ID, humanMeta(alice.ID), "left the team"); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Get(ctx, bob.ID)
	if got.DisabledBy != alice.ID {
		t.Fatalf("disabled_by = %d", got.DisabledBy)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.disable' AND actor_id = ? AND interface = 'web'`, alice.ID); n != 1 {
		t.Fatalf("human account.disable entries = %d", n)
	}
	var events []store.SecurityEvent
	_ = s.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		events, err = sec.Events(ctx)
		return err
	})
	if len(events) != 1 || events[0].Interface != "web" || !strings.Contains(string(events[0].Details), `"by":"alice"`) {
		t.Fatalf("security events = %+v", events)
	}
}

func TestDisableNeedsActiveHuman(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	bob := human(t, svc, "bob")
	bot := agent(t, svc, "claude@feat-login")
	wantCode(t, svc.Disable(ctx, alice.ID, humanMeta(bot.ID), ""), contract.Forbidden, "human")
	wantCode(t, svc.Disable(ctx, alice.ID, humanMeta(99), ""), contract.Forbidden, "human")
	if err := svc.Disable(ctx, bob.ID, write.Meta{}, ""); err != nil {
		t.Fatal(err)
	}
	wantCode(t, svc.Disable(ctx, alice.ID, humanMeta(bob.ID), ""), contract.Forbidden, "human")
	wantCode(t, svc.Enable(ctx, bob.ID, humanMeta(bot.ID)), contract.Forbidden, "human")
	wantCode(t, svc.Disable(ctx, 99, write.Meta{}, ""), contract.NotFound, "no such account")
	wantCode(t, svc.Disable(ctx, alice.ID, write.Meta{}, strings.Repeat("x", 201)), contract.TooLarge, "reason")
}

func TestDisableTwiceIsANoOp(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	for range 2 {
		if err := svc.Disable(ctx, bot.ID, write.Meta{}, ""); err != nil {
			t.Fatal(err)
		}
	}
	if n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.disable'`); n != 1 {
		t.Fatalf("account.disable entries = %d", n)
	}
}

func TestDisablingAnAgentClearsAssignments(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	bot := agent(t, svc, "claude@feat-login")
	other := agent(t, svc, "codex@fix-auth")
	exec(t, s, `INSERT INTO ticket (id, board_id, number, title, rank, assignee_id, created_at, updated_at) VALUES
		(1, 1, 1, 'One', 'a', ?, 1, 1), (2, 1, 2, 'Two', 'b', ?, 1, 1), (3, 1, 3, 'Three', 'c', ?, 1, 1)`, bot.ID, bot.ID, other.ID)
	if err := svc.Disable(ctx, bot.ID, humanMeta(alice.ID), ""); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM ticket WHERE assignee_id = ?`, bot.ID); n != 0 {
		t.Fatalf("tickets still assigned = %d", n)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM ticket WHERE id = 3 AND assignee_id = ?`, other.ID); n != 1 {
		t.Fatal("another agent's assignment was cleared")
	}
	if n := queryInt(t, s, `SELECT count(*) FROM ticket WHERE id IN (1, 2) AND revision = 2 AND updated_by = ? AND updated_at = ?`, alice.ID, fixedNow.UnixMilli()); n != 2 {
		t.Fatalf("updated tickets = %d", n)
	}
	n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'ticket.assign' AND field = 'assignee' AND board_id = 1
		AND ticket_id IN (1, 2) AND old_value = '"claude@feat-login"' AND new_value IS NULL AND actor_id = ?`, alice.ID)
	if n != 2 {
		t.Fatalf("ticket.assign entries = %d", n)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM board_event WHERE board_id = 1 AND entity = 'ticket' AND change = '{"assignee":null,"revision":2}'`); n != 2 {
		t.Fatalf("board events = %d", n)
	}
}

func TestDisablingAHumanKeepsAssignments(t *testing.T) {
	s, svc := setup(t)
	human(t, svc, "alice")
	bob := human(t, svc, "bob")
	exec(t, s, `INSERT INTO ticket (id, board_id, number, title, rank, assignee_id, created_at, updated_at) VALUES (1, 1, 1, 'One', 'a', ?, 1, 1)`, bob.ID)
	if err := svc.Disable(context.Background(), bob.ID, write.Meta{}, ""); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM ticket WHERE assignee_id = ?`, bob.ID); n != 1 {
		t.Fatal("a human's assignment was cleared")
	}
}

func TestEnable(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	bot := agent(t, svc, "claude@feat-login")
	if err := svc.Enable(ctx, bot.ID, humanMeta(alice.ID)); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.enable'`); n != 0 {
		t.Fatal("enabling an active account recorded activity")
	}
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Enable(ctx, bot.ID, humanMeta(alice.ID)); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Get(ctx, bot.ID)
	if got.Disabled() || got.DisabledReason != "" || !got.DisabledAt.IsZero() || got.DisabledBy != 0 {
		t.Fatalf("enabled account = %+v", got)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM activity WHERE action = 'account.enable' AND actor_id = ? AND message = 'Enabled claude@feat-login (agent)'`, alice.ID); n != 1 {
		t.Fatalf("account.enable entries = %d", n)
	}
	var states []store.AccountState
	var events []store.SecurityEvent
	_ = s.SecurityRead(ctx, func(sec *store.Security) error {
		states, _ = sec.AccountStates(ctx)
		events, _ = sec.Events(ctx)
		return nil
	})
	if len(states) != 1 || states[0].State != store.AccountActive || states[0].Reason != "" {
		t.Fatalf("account_state = %+v", states)
	}
	if len(events) != 2 || events[0].Event != EventDisable || events[1].Event != EventEnable {
		t.Fatalf("security events = %+v", events)
	}
}

func TestListHidesDisabled(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	human(t, svc, "carol")
	bot := agent(t, svc, "claude@feat-login")
	human(t, svc, "alice")
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, ""); err != nil {
		t.Fatal(err)
	}
	list := func(includeDisabled bool) []string {
		accounts, err := svc.List(ctx, includeDisabled)
		if err != nil {
			t.Fatal(err)
		}
		labels := make([]string, len(accounts))
		for i, a := range accounts {
			labels[i] = a.Label()
		}
		return labels
	}
	if got := strings.Join(list(false), ", "); got != "alice (human), carol (human)" {
		t.Fatalf("List(false) = %s", got)
	}
	if got := strings.Join(list(true), ", "); got != "alice (human), carol (human), claude@feat-login (agent)" {
		t.Fatalf("List(true) = %s", got)
	}
}

func TestGetAndGetByName(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	got, err := svc.GetByName(ctx, "alice")
	if err != nil || got.ID != alice.ID {
		t.Fatalf("GetByName = %+v, %v", got, err)
	}
	_, err = svc.GetByName(ctx, "ALICE")
	wantCode(t, err, contract.NotFound, "no such account")
	_, err = svc.Get(ctx, 99)
	if !errors.Is(err, errs.ErrNotFound) {
		t.Fatalf("Get(99) = %v", err)
	}
}

func securityFacts(t *testing.T, s *store.Store) ([]store.AccountState, []string) {
	t.Helper()
	ctx := context.Background()
	var states []store.AccountState
	var names []string
	err := s.SecurityRead(ctx, func(sec *store.Security) error {
		var err error
		if states, err = sec.AccountStates(ctx); err != nil {
			return err
		}
		events, err := sec.Events(ctx)
		for _, ev := range events {
			names = append(names, ev.Event)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return states, names
}

func TestEnableWritesSecurityStoreFirst(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	if err := s.Task.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := svc.Enable(ctx, bot.ID, write.Meta{}); err == nil {
		t.Fatal("Enable succeeded with the task store closed")
	}
	states, events := securityFacts(t, s)
	if len(states) != 1 || states[0].State != store.AccountActive || states[0].Reason != "" {
		t.Fatalf("account_state = %+v", states)
	}
	if strings.Join(events, ",") != EventDisable+","+EventEnable {
		t.Fatalf("security events = %v", events)
	}
	if got := queryInt(t, s, `SELECT count(*) FROM account WHERE id = ? AND state = 'disabled'`, bot.ID); got != 1 {
		t.Fatal("task store changed although its write failed")
	}
}

func TestNoOpRepairsADifferingSecurityFact(t *testing.T) {
	s, svc := setup(t)
	ctx := context.Background()
	bot := agent(t, svc, "claude@feat-login")
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	if err := s.Task.Writer.Close(); err != nil {
		t.Fatal(err)
	}
	_ = svc.Enable(ctx, bot.ID, write.Meta{})
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, "ignored"); err != nil {
		t.Fatalf("Disable of a disabled account: %v", err)
	}
	states, events := securityFacts(t, s)
	if len(states) != 1 || states[0].State != store.AccountDisabled || states[0].Reason != "unused for 14 days" {
		t.Fatalf("account_state = %+v", states)
	}
	if strings.Join(events, ",") != EventDisable+","+EventEnable+","+EventDisable {
		t.Fatalf("security events = %v", events)
	}
	if err := svc.Disable(ctx, bot.ID, write.Meta{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, events := securityFacts(t, s); len(events) != 3 {
		t.Fatalf("a matching fact was written again: %v", events)
	}
}

func TestLastActiveHumanCannotBeDisabled(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	alice := human(t, svc, "alice")
	agent(t, svc, "claude@feat-login")
	wantCode(t, svc.Disable(ctx, alice.ID, humanMeta(alice.ID), ""), contract.Forbidden, "last active human")
	wantCode(t, svc.Disable(ctx, alice.ID, write.Meta{}, ""), contract.Forbidden, "last active human")
	bob := human(t, svc, "bob")
	if err := svc.Disable(ctx, alice.ID, humanMeta(alice.ID), "leaving"); err != nil {
		t.Fatalf("self-disable with another human active: %v", err)
	}
	wantCode(t, svc.Disable(ctx, bob.ID, write.Meta{}, ""), contract.Forbidden, "last active human")
}

func TestTextMustBeValidUTF8(t *testing.T) {
	_, svc := setup(t)
	ctx := context.Background()
	_, err := svc.CreateHuman(ctx, "alice", "Al\xffice", 0)
	wantCode(t, err, contract.InvalidInput, "UTF-8")
	_, err = svc.CreateHuman(ctx, "carol", strings.Repeat("é", 201), 0)
	wantCode(t, err, contract.TooLarge, "display_name")
	bot := agent(t, svc, "claude@feat-login")
	wantCode(t, svc.Disable(ctx, bot.ID, write.Meta{}, "bad \xff"), contract.InvalidInput, "UTF-8")
}

func TestNewHumanJoinsEveryBoardButAgentsDoNot(t *testing.T) {
	s, svc := setup(t)
	exec(t, s, `INSERT INTO board (id, key, name, created_at, updated_at) VALUES (2, 'CD', 'Gamma', 1, 1)`)
	exec(t, s, `INSERT INTO board (id, key, name, created_at, updated_at, deleted_at) VALUES (3, 'EF', 'Gone', 1, 1, 1)`)
	alice := human(t, svc, "alice")
	robot := agent(t, svc, "robot")
	if n := queryInt(t, s, `SELECT count(*) FROM board_member WHERE account_id = ? AND board_id IN (1, 2)`, alice.ID); n != 2 {
		t.Errorf("human is a member of %d live boards, want 2", n)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM board_member WHERE account_id = ? AND board_id = 3`, alice.ID); n != 0 {
		t.Error("human joined a deleted board")
	}
	if n := queryInt(t, s, `SELECT count(*) FROM board_member WHERE account_id = ?`, robot.ID); n != 0 {
		t.Errorf("agent is a member of %d boards, want 0", n)
	}
}

func TestCreateHumanInJoinsTheCallersTransaction(t *testing.T) {
	s, _ := setup(t)
	p := write.New(s, func() time.Time { return fixedNow })
	boom := errors.New("later step failed")
	_, err := p.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		a, err := CreateHumanIn(w, "zion", "Zion", 0)
		if err != nil || a.ID == 0 || a.Kind != auth.KindHuman {
			t.Fatalf("CreateHumanIn = %+v, %v", a, err)
		}
		return write.Result{}, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Do = %v", err)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM account`); n != 0 {
		t.Fatalf("accounts after rollback = %d", n)
	}
	_, err = p.Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		_, err := CreateHumanIn(w, "zion", "", 0)
		return write.Result{}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s, `SELECT count(*) FROM board_member WHERE account_id = (SELECT id FROM account WHERE name = 'zion')`); n != 1 {
		t.Fatalf("board memberships = %d", n)
	}
}

func TestCheckHumanAppliesTheCreateRules(t *testing.T) {
	s, svc := setup(t)
	agent(t, svc, "claude")
	cases := []struct {
		name, display string
		code          contract.Code
	}{
		{"zion", "", ""},
		{"-bad", "", contract.InvalidInput},
		{"claude", "", contract.InvalidInput},
		{"zion", strings.Repeat("x", MaxDisplayNameRunes+1), contract.TooLarge},
	}
	for _, c := range cases {
		err := s.ReadTx(context.Background(), func(q *store.Queries) error { return CheckHuman(context.Background(), q, c.name, c.display) })
		if c.code == "" && err != nil || c.code != "" && contract.CodeOf(err) != c.code {
			t.Errorf("CheckHuman(%q, %d runes) = %v, want %q", c.name, len(c.display), err, c.code)
		}
	}
}

func TestUnassigningATicketTellsItsEpic(t *testing.T) {
	s, svc := setup(t)
	admin, bot := human(t, svc, "alice"), agent(t, svc, "bot")
	exec(t, s, `INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, 1, 1, 'Login', 1, 1)`)
	exec(t, s, `INSERT INTO ticket (id, board_id, number, title, rank, assignee_id, epic_id, created_at, updated_at) VALUES (1, 1, 1, 'One', 'a', ?, 8, 1, 1)`, bot.ID)
	if err := svc.Disable(context.Background(), bot.ID, humanMeta(admin.ID), ""); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s, `SELECT json_extract(change, '$.epic_id') FROM board_event WHERE entity = 'ticket' AND entity_id = 1`); n != 8 {
		t.Errorf("epic_id of the event = %d, want 8", n)
	}
}
