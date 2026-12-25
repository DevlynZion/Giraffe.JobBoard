package ticket

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

var privateKey = "-----BEGIN RSA " + "PRIVATE KEY-----\nabc"

type fixture struct {
	t      *testing.T
	st     *store.Store
	svc    *Service
	mu     sync.Mutex
	now    time.Time
	itime  int64
	board  int64
	alice  auth.Principal
	robot  auth.Principal
	triage auth.Principal
	other  auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start, itime: 5000}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.alice = f.principal("alice", auth.KindHuman)
	f.robot = f.principal("robot", auth.KindAgent)
	f.triage = f.principal("sorter", auth.KindAgent)
	f.other = f.principal("stranger", auth.KindAgent)
	f.board = f.addBoard("GJ", "trunk")
	f.member(f.board, f.alice.AccountID, false)
	f.member(f.board, f.robot.AccountID, false)
	f.member(f.board, f.triage.AccountID, true)
	f.svc = New(st, write.New(st, f.clock), func() int64 { return f.itime })
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(time.Millisecond)
	return f.now
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int64 {
	f.t.Helper()
	var n int64
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) principal(name string, kind auth.Kind) auth.Principal {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?, ?, ?, 1)`, name, name, string(kind))
	if err != nil {
		f.t.Fatalf("insert account: %v", err)
	}
	id, _ := res.LastInsertId()
	return auth.Principal{AccountID: id, Kind: kind, Name: name, Scope: auth.ScopeFull}
}

func (f *fixture) addBoard(key, branch string) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO board (key, name, default_branch, created_at, updated_at) VALUES (?, ?, ?, 1, 1)`, key, key, branch)
	if err != nil {
		f.t.Fatalf("insert board: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) member(board, account int64, triage bool) {
	f.t.Helper()
	t := 0
	if triage {
		t = 1
	}
	f.exec(`INSERT INTO board_member (board_id, account_id, triage, added_at) VALUES (?, ?, ?, 1)`, board, account, t)
}

func (f *fixture) setting(key, value string) {
	f.t.Helper()
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (?, ?, ?, 1)`, f.board, key, value)
}

func (f *fixture) actor(p auth.Principal) Actor {
	return Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func (f *fixture) create(p auth.Principal, fields Fields) (Ticket, error) {
	f.t.Helper()
	return f.svc.Create(context.Background(), f.actor(p), "GJ", fields)
}

func (f *fixture) mustCreate(p auth.Principal, fields Fields) Ticket {
	f.t.Helper()
	t, err := f.create(p, fields)
	if err != nil {
		f.t.Fatalf("Create(%+v): %v", fields, err)
	}
	return t
}

func (f *fixture) highWater(key string) int64 {
	f.t.Helper()
	var mark int64
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		mark, err = sec.HighWater(context.Background(), key, store.CounterTicket)
		return err
	})
	if err != nil {
		f.t.Fatalf("HighWater: %v", err)
	}
	return mark
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (code %q), want %q", err, got, code)
	}
}

func wantField(t *testing.T, err error, code contract.Code, field string) {
	t.Helper()
	wantCode(t, err, code)
	if d, _ := errs.DetailsOf(err); d.Field != field {
		t.Fatalf("error = %v, field %q, want %q", err, d.Field, field)
	}
}

func TestCreateNumbersTicketsSequentiallyAtTheEndOfBacklog(t *testing.T) {
	f := newFixture(t)
	var got []Ticket
	for _, title := range []string{"First", "Second", "Third"} {
		got = append(got, f.mustCreate(f.alice, Fields{Title: title}))
	}
	for i, tk := range got {
		if tk.Number != int64(i+1) || tk.Ref != Ref("GJ", int64(i+1)) {
			t.Errorf("ticket %d = %s (number %d)", i, tk.Ref, tk.Number)
		}
		if tk.Column != Backlog || tk.Priority != Medium || tk.Revision != 1 || tk.Closed {
			t.Errorf("%s: column %q, priority %q, revision %d, closed %v", tk.Ref, tk.Column, tk.Priority, tk.Revision, tk.Closed)
		}
		if tk.CreatedBy != "alice" || tk.UpdatedBy != "alice" || tk.CreatedAt.IsZero() || tk.ApprovedBy != "" || !tk.ApprovedAt.IsZero() {
			t.Errorf("%s: created by %q at %v, approved by %q", tk.Ref, tk.CreatedBy, tk.CreatedAt, tk.ApprovedBy)
		}
		if tk.BaseBranch != "trunk" || tk.BaseBranchSource != "board" {
			t.Errorf("%s: base branch %q from %q", tk.Ref, tk.BaseBranch, tk.BaseBranchSource)
		}
		if i > 0 && got[i-1].Rank >= tk.Rank {
			t.Errorf("rank %q of %s is not after %q", tk.Rank, tk.Ref, got[i-1].Rank)
		}
	}
	if n := f.count(`SELECT next_ticket_number FROM board WHERE id = ?`, f.board); n != 4 {
		t.Errorf("next_ticket_number = %d, want 4", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'ticket.create' AND ticket_id IS NOT NULL AND actor_id = ?`, f.alice.AccountID); n != 3 {
		t.Errorf("ticket.create activity entries = %d, want 3", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE board_id = ? AND entity = 'ticket'`, f.board); n != 3 {
		t.Errorf("ticket board events = %d, want 3", n)
	}
}

func TestEachColumnRanksOnItsOwn(t *testing.T) {
	f := newFixture(t)
	backlog := f.mustCreate(f.alice, Fields{Title: "Backlog"})
	ready := f.mustCreate(f.alice, Fields{Title: "Ready", Column: "ready"})
	if backlog.Rank != ready.Rank {
		t.Errorf("first ranks of two columns = %q and %q, want both the first rank", backlog.Rank, ready.Rank)
	}
}

func TestHighWaterIsWrittenInBlocksOfAHundred(t *testing.T) {
	f := newFixture(t)
	if mark := f.highWater("GJ"); mark != 0 {
		t.Fatalf("mark before the first ticket = %d", mark)
	}
	f.mustCreate(f.alice, Fields{Title: "One"})
	if mark := f.highWater("GJ"); mark != 100 {
		t.Errorf("mark after GJ-1 = %d, want 100", mark)
	}
	f.exec(`UPDATE board SET next_ticket_number = 100 WHERE id = ?`, f.board)
	if tk := f.mustCreate(f.alice, Fields{Title: "Hundred"}); tk.Number != 100 {
		t.Errorf("number = %d, want 100", tk.Number)
	}
	if mark := f.highWater("GJ"); mark != 100 {
		t.Errorf("mark after GJ-100 = %d, want 100", mark)
	}
	if tk := f.mustCreate(f.alice, Fields{Title: "Hundred and one"}); tk.Number != 101 {
		t.Errorf("number = %d, want 101", tk.Number)
	}
	if mark := f.highWater("GJ"); mark != 200 {
		t.Errorf("mark after GJ-101 = %d, want 200", mark)
	}
}

func TestHighWaterIsWrittenBeforeTheTaskStore(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE board SET next_ticket_number = 101 WHERE id = ?`, f.board)
	f.exec(`INSERT INTO ticket (board_id, number, title, rank, created_at, updated_at) VALUES (?, 101, 'In the way', 'a0', 1, 1)`, f.board)
	if _, err := f.create(f.alice, Fields{Title: "Blocked by a duplicate number"}); err == nil {
		t.Fatal("Create succeeded over an existing number")
	}
	if mark := f.highWater("GJ"); mark != 200 {
		t.Errorf("mark after a failed task write = %d, want 200 (security store first)", mark)
	}
	if n := f.count(`SELECT next_ticket_number FROM board WHERE id = ?`, f.board); n != 101 {
		t.Errorf("next_ticket_number = %d, want 101 (task write rolled back)", n)
	}
}

func TestCreateInReady(t *testing.T) {
	f := newFixture(t)
	human := f.mustCreate(f.alice, Fields{Title: "By a human", Column: "Ready"})
	if human.Column != Ready || human.ApprovedBy != "alice" || human.ApprovedAt.IsZero() {
		t.Errorf("human create in Ready = column %q, approved by %q at %v", human.Column, human.ApprovedBy, human.ApprovedAt)
	}
	_, err := f.create(f.robot, Fields{Title: "By a plain agent", Column: "ready"})
	wantCode(t, err, contract.Forbidden)
	triage := f.mustCreate(f.triage, Fields{Title: "By a triage agent", Column: "ready"})
	if triage.Column != Ready || triage.ApprovedBy != "sorter" {
		t.Errorf("triage create in Ready = column %q, approved by %q", triage.Column, triage.ApprovedBy)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 2 {
		t.Errorf("tickets = %d, want 2 (the refused one not written)", n)
	}
	f.setting("policy_agents_approve_ready", "true")
	if tk := f.mustCreate(f.robot, Fields{Title: "Policy on", Column: "ready"}); tk.Column != Ready || tk.ApprovedBy != "robot" {
		t.Errorf("agent create in Ready with the policy on = %q by %q", tk.Column, tk.ApprovedBy)
	}
}

func TestPlainAgentCreatesInBacklog(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.robot, Fields{Title: "Agent ticket", Priority: "low"})
	if tk.Column != Backlog || tk.Priority != Low || tk.CreatedBy != "robot" {
		t.Errorf("agent create = %q %q by %q", tk.Column, tk.Priority, tk.CreatedBy)
	}
}

func TestRaisingPriorityFollowsThePolicy(t *testing.T) {
	f := newFixture(t)
	for _, p := range []string{"urgent", "high"} {
		_, err := f.create(f.robot, Fields{Title: "Agent " + p, Priority: p})
		wantCode(t, err, contract.Forbidden)
		if tk := f.mustCreate(f.triage, Fields{Title: "Triage " + p, Priority: p}); string(tk.Priority) != p {
			t.Errorf("triage %s = %q", p, tk.Priority)
		}
		if tk := f.mustCreate(f.alice, Fields{Title: "Human " + p, Priority: strings.ToUpper(p)}); string(tk.Priority) != p {
			t.Errorf("human %s = %q", p, tk.Priority)
		}
	}
	for _, p := range []string{"medium", "low"} {
		if tk := f.mustCreate(f.robot, Fields{Title: "Agent " + p, Priority: p}); string(tk.Priority) != p {
			t.Errorf("agent %s = %q", p, tk.Priority)
		}
	}
	f.setting("policy_agents_raise_priority", "true")
	if tk := f.mustCreate(f.robot, Fields{Title: "Policy on", Priority: "urgent"}); tk.Priority != Urgent {
		t.Errorf("agent urgent with the policy on = %q", tk.Priority)
	}
}

func TestPriorityDefaultsToTheBoardSetting(t *testing.T) {
	f := newFixture(t)
	f.setting("default_priority", `"high"`)
	if tk := f.mustCreate(f.robot, Fields{Title: "Default"}); tk.Priority != High {
		t.Errorf("default priority = %q, want high", tk.Priority)
	}
	if tk := f.mustCreate(f.robot, Fields{Title: "Named default", Priority: "high"}); tk.Priority != High {
		t.Errorf("explicit board default = %q, want high", tk.Priority)
	}
	_, err := f.create(f.robot, Fields{Title: "Above the default", Priority: "urgent"})
	wantCode(t, err, contract.Forbidden)
}

func TestPossibleSecretsAreRefusedUnlessConfirmed(t *testing.T) {
	f := newFixture(t)
	token := "ghp_" + strings.Repeat("aB3", 12)
	_, err := f.create(f.alice, Fields{Title: "Use " + token})
	wantField(t, err, contract.PossibleSecret, "title")
	if strings.Contains(err.Error(), token) {
		t.Errorf("error repeats the secret: %v", err)
	}
	_, err = f.create(f.robot, Fields{Title: "Key", Description: privateKey})
	wantField(t, err, contract.PossibleSecret, "description")
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 0 {
		t.Errorf("tickets after refusals = %d", n)
	}
	tk := f.mustCreate(f.alice, Fields{Title: "Key", Description: privateKey, ConfirmPossibleSecret: true})
	if !strings.HasPrefix(tk.Description, "-----BEGIN") {
		t.Errorf("confirmed description = %q", tk.Description)
	}
}

func TestCreateChecksTheInput(t *testing.T) {
	f := newFixture(t)
	cases := []struct {
		name   string
		fields Fields
		code   contract.Code
		field  string
	}{
		{"empty title", Fields{Title: "  "}, contract.InvalidInput, "title"},
		{"long title", Fields{Title: strings.Repeat("é", 201)}, contract.TooLarge, "title"},
		{"two-line title", Fields{Title: "one\ntwo"}, contract.InvalidInput, "title"},
		{"invalid UTF-8", Fields{Title: "bad \xff"}, contract.InvalidInput, "title"},
		{"long description", Fields{Title: "T", Description: strings.Repeat("x", 65537)}, contract.TooLarge, "description"},
		{"column", Fields{Title: "T", Column: "done"}, contract.InvalidInput, "column"},
		{"priority", Fields{Title: "T", Priority: "soon"}, contract.InvalidInput, "priority"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := f.create(f.alice, c.fields)
			wantField(t, err, c.code, c.field)
		})
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 0 {
		t.Errorf("tickets after refusals = %d", n)
	}
	tk := f.mustCreate(f.alice, Fields{Title: strings.Repeat("é", 200), Description: strings.Repeat("x", 65536)})
	if len([]rune(tk.Title)) != 200 || len(tk.Description) != 65536 {
		t.Errorf("limits: title %d runes, description %d bytes", len([]rune(tk.Title)), len(tk.Description))
	}
}

func TestDescriptionIsStoredAsATextBlob(t *testing.T) {
	f := newFixture(t)
	with := f.mustCreate(f.alice, Fields{Title: "With", Description: "# Plan\n\nDo it."})
	without := f.mustCreate(f.alice, Fields{Title: "Without", Description: "   "})
	if with.Description != "# Plan\n\nDo it." || without.Description != "" {
		t.Errorf("descriptions = %q and %q", with.Description, without.Description)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket t JOIN text_blob b ON b.hash = t.description_blob WHERE t.id = ?`, with.ID); n != 1 {
		t.Errorf("blob rows for the description = %d", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket WHERE id = ? AND description_blob IS NULL`, without.ID); n != 1 {
		t.Error("blank description stored")
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND new_value LIKE '%"description":{"blob":"%'`, with.ID); n != 1 {
		t.Error("activity does not reference the description blob")
	}
}

func TestCreateNeedsBoardMembership(t *testing.T) {
	f := newFixture(t)
	_, err := f.create(f.other, Fields{Title: "Not mine"})
	wantField(t, err, contract.NotFound, "board")
	_, err = f.svc.Create(context.Background(), f.actor(f.alice), "NOPE", Fields{Title: "No board"})
	wantField(t, err, contract.NotFound, "board")
	_, err = f.svc.Create(context.Background(), Actor{}, "GJ", Fields{Title: "Nobody"})
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestKeyedRetryReplaysTheTicket(t *testing.T) {
	f := newFixture(t)
	a := f.actor(f.alice)
	a.Meta.RequestKey = "retry-1"
	a.Meta.RequestHash = write.RequestHash("POST", "/api/v1/boards/GJ/tickets", []byte(`{"title":"Once"}`))
	first, err := f.svc.Create(context.Background(), a, "GJ", Fields{Title: "Once"})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Create(context.Background(), a, "GJ", Fields{Title: "Once"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Ref != first.Ref || again.ID != first.ID {
		t.Errorf("retry = %s, want %s", again.Ref, first.Ref)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 1 {
		t.Errorf("tickets = %d, want 1", n)
	}
}

func TestShowAcceptsTheIDInAnyCase(t *testing.T) {
	f := newFixture(t)
	created := f.mustCreate(f.alice, Fields{Title: "Find me", Description: "Text"})
	for _, id := range []string{"GJ-1", "gj-1", " Gj-1 "} {
		got, err := f.svc.Show(context.Background(), f.robot.AccountID, id)
		if err != nil {
			t.Fatalf("Show(%q): %v", id, err)
		}
		if got.Ref != "GJ-1" || got.Title != "Find me" || got.Description != "Text" || got.ID != created.ID {
			t.Errorf("Show(%q) = %+v", id, got)
		}
	}
}

func TestShowRefusals(t *testing.T) {
	f := newFixture(t)
	f.mustCreate(f.alice, Fields{Title: "Mine"})
	for _, id := range []string{"", "GJ", "GJ-", "GJ-0", "GJ-01", "GJ-1x", "G-1", "TOOLONG-1", "G1-1", "GJ--1"} {
		_, err := f.svc.Show(context.Background(), f.alice.AccountID, id)
		wantField(t, err, contract.InvalidInput, "ticket")
	}
	_, err := f.svc.Show(context.Background(), f.alice.AccountID, "GJ-2")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.svc.Show(context.Background(), f.other.AccountID, "GJ-1")
	wantField(t, err, contract.NotFound, "ticket")
	f.exec(`INSERT INTO clearout (board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (?, 1, 0, 1, 1)`, f.board)
	f.exec(`UPDATE ticket SET clearout_id = 1`)
	_, err = f.svc.Show(context.Background(), f.alice.AccountID, "GJ-1")
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.svc.Show(context.Background(), 0, "GJ-1")
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestShowReturnsTheDerivedFields(t *testing.T) {
	f := newFixture(t)
	blocker := f.mustCreate(f.alice, Fields{Title: "Blocker"})
	done := f.mustCreate(f.alice, Fields{Title: "Finished blocker"})
	tk := f.mustCreate(f.alice, Fields{Title: "Main"})
	dependent := f.mustCreate(f.alice, Fields{Title: "Waits for main"})
	f.exec(`UPDATE ticket SET stage = 'done' WHERE id = ?`, done.ID)
	f.exec(`INSERT INTO epic (board_id, number, title, created_at, updated_at) VALUES (?, 3, 'Login', 1, 1)`, f.board)
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (90, 'claude', 'Claude', 'custom', 1)`)
	f.exec(`INSERT INTO ai_model (id, product_id, model_key, display_name, source, updated_at) VALUES (91, 90, 'claude-opus-5-5', 'Claude Opus 5.5', 'custom', 1)`)
	f.exec(`UPDATE ticket SET epic_id = (SELECT id FROM epic WHERE number = 3), ai_product_id = 90, ai_model_id = 91, assignee_id = ?, author_id = ?, branch = 'feat/main', unfinished_blockers = 1, attention = 1, attention_reason = 'stale' WHERE id = ?`, f.robot.AccountID, f.robot.AccountID, tk.ID)
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, ?, ?, 'claim', 1, 5)`, tk.ID, f.board, f.robot.AccountID)
	f.exec(`INSERT INTO review_claim (ticket_id, board_id, account_id, epoch, claimed_at) VALUES (?, ?, ?, 1, 6)`, tk.ID, f.board, f.triage.AccountID)
	f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (1, ?, 'ui', 1), (2, ?, 'Backend', 1)`, f.board, f.board)
	f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (?, 1, 1), (?, 2, 1)`, tk.ID, tk.ID)
	f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (?, 'url', 'https://example.com/spec', 1), (?, 'branch', 'spike/main', 2)`, tk.ID, tk.ID)
	f.exec(`INSERT INTO subtask (ticket_id, text, done, position, created_at, updated_at) VALUES (?, 'a', 1, 'a0', 1, 1), (?, 'b', 0, 'a1', 1, 1), (?, 'c', 0, 'a2', 1, 1)`, tk.ID, tk.ID, tk.ID)
	f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (randomblob(32), 'hi', 1)`)
	f.exec(`INSERT INTO comment (ticket_id, account_id, body_blob, created_at) SELECT ?, ?, hash, 1 FROM text_blob WHERE content = 'hi'`, tk.ID, f.alice.AccountID)
	f.exec(`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (?, ?, ?, 1), (?, ?, ?, 1), (?, ?, ?, 1)`,
		tk.ID, blocker.ID, f.board, tk.ID, done.ID, f.board, dependent.ID, tk.ID, f.board)

	got, err := f.svc.Show(context.Background(), f.alice.AccountID, "GJ-3")
	if err != nil {
		t.Fatal(err)
	}
	if got.Claim == nil || got.Claim.Holder != "robot" || got.Claim.Kind != "claim" || got.Claim.ClaimedAt.UnixMilli() != 5 {
		t.Errorf("claim = %+v", got.Claim)
	}
	if got.Reviewer == nil || got.Reviewer.Holder != "sorter" {
		t.Errorf("reviewer = %+v", got.Reviewer)
	}
	if got.Epic == nil || got.Epic.Ref != "GJ-E3" || got.Epic.Title != "Login" {
		t.Errorf("epic = %+v", got.Epic)
	}
	if got.AIAgent == nil || got.AIAgent.Name != "Claude" || got.AIModel == nil || got.AIModel.Key != "claude-opus-5-5" {
		t.Errorf("AI = %+v %+v", got.AIAgent, got.AIModel)
	}
	if got.Assignee != "robot" || got.Author != "robot" || got.Branch != "feat/main" || !got.Attention || got.AttentionReason != "stale" {
		t.Errorf("fields = assignee %q author %q branch %q attention %v %q", got.Assignee, got.Author, got.Branch, got.Attention, got.AttentionReason)
	}
	if strings.Join(got.Labels, ",") != "Backend,ui" {
		t.Errorf("labels = %v", got.Labels)
	}
	if len(got.Links) != 2 || got.Links[0] != (Link{ID: got.Links[0].ID, Kind: "url", Value: "https://example.com/spec"}) || got.Links[0].ID == 0 || got.Links[1].Kind != "branch" {
		t.Errorf("links = %+v", got.Links)
	}
	if got.Subtasks.Total != 3 || got.Subtasks.Done != 1 || len(got.Subtasks.Items) != 3 || !got.Subtasks.Items[0].Done || got.Subtasks.Items[2].Text != "c" || got.Comments != 1 {
		t.Errorf("subtasks = %+v, comments = %d", got.Subtasks, got.Comments)
	}
	if !got.Blocked() || len(got.BlockedBy) != 2 || got.BlockedBy[0].Ref != "GJ-1" || got.BlockedBy[0].Finished || !got.BlockedBy[1].Finished || got.BlockedBy[1].Column != Done {
		t.Errorf("blocked by = %+v", got.BlockedBy)
	}
	if len(got.Blocks) != 1 || got.Blocks[0].Ref != "GJ-4" || got.Blocks[0].Title != "Waits for main" {
		t.Errorf("blocks = %+v", got.Blocks)
	}
}

func TestParsePriority(t *testing.T) {
	for in, want := range map[string]Priority{"urgent": Urgent, " High ": High, "MEDIUM": Medium, "low": Low} {
		if got, ok := ParsePriority(in); !ok || got != want {
			t.Errorf("ParsePriority(%q) = %q, %v", in, got, ok)
		}
	}
	if _, ok := ParsePriority("p1"); ok {
		t.Error("ParsePriority(p1) accepted")
	}
	for level, p := range priorities {
		if p.level() != int64(level) || priorityAt(int64(level)) != p {
			t.Errorf("%s level = %d", p, p.level())
		}
	}
	if priorityAt(4) != "" || priorityAt(-1) != "" {
		t.Error("out-of-range level mapped to a priority")
	}
}

func TestConcurrentCreatesAcrossABlockGetDistinctNumbers(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE board SET next_ticket_number = 95 WHERE id = ?`, f.board)
	const n = 12
	var wg sync.WaitGroup
	errc := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.svc.Create(context.Background(), f.actor(f.alice), "GJ", Fields{Title: "Parallel " + strconv.Itoa(i)})
			errc <- err
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	if got := f.count(`SELECT COUNT(DISTINCT number) FROM ticket WHERE number BETWEEN 95 AND 106`); got != n {
		t.Errorf("distinct numbers 95-106 = %d, want %d", got, n)
	}
	if mark := f.highWater("GJ"); mark != 200 {
		t.Errorf("mark = %d, want 200", mark)
	}
}
