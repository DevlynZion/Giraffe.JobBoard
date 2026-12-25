package board

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var start = time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)

type fixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	stepUps *stepup.Service
	mu      sync.Mutex
	now     time.Time
	alice   auth.Principal
	bob     auth.Principal
	carol   int64
	robot   auth.Principal
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.alice = auth.Principal{AccountID: f.account("alice", "human", "active"), Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	f.bob = auth.Principal{AccountID: f.account("bob", "human", "active"), Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull}
	f.carol = f.account("carol", "human", "disabled")
	f.robot = auth.Principal{AccountID: f.account("robot", "agent", "active"), Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	f.stepUps = stepup.New(st)
	f.stepUps.Now = f.clock
	f.stepUps.BaseURL = "http://127.0.0.1:7420"
	f.svc = New(st, write.New(st, f.clock), f.stepUps)
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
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

func (f *fixture) account(name, kind, state string) int64 {
	f.t.Helper()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO account (name, name_skeleton, kind, state, created_at) VALUES (?, ?, ?, ?, 1)`, name, name, kind, state)
	if err != nil {
		f.t.Fatalf("insert account: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (f *fixture) actor(p auth.Principal, stepUpID string) Actor {
	return Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID}
}

func (f *fixture) approve(err error) string {
	f.t.Helper()
	wantCode(f.t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	if d.StepUpID == "" || d.URL != "http://127.0.0.1:7420/step-up/"+d.StepUpID {
		f.t.Fatalf("step_up_required details = %+v", d)
	}
	now := f.clock()
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES ((SELECT requested_by FROM step_up WHERE public_id = ?), randomblob(32), (SELECT epoch FROM instance), ?, ?, ?)`,
		d.StepUpID, now.UnixMilli(), now.Add(time.Hour).UnixMilli(), now.UnixMilli())
	if err != nil {
		f.t.Fatalf("insert web session: %v", err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatalf("Approve: %v", err)
	}
	return d.StepUpID
}

func (f *fixture) create(key, name, branch string) Board {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), key, name, branch)
	id := f.approve(err)
	b, err := f.svc.Create(ctx, f.actor(f.alice, id), key, name, branch)
	if err != nil {
		f.t.Fatalf("Create(%q): %v", key, err)
	}
	return b
}

func (f *fixture) update(key string, c Changes) (Board, error) {
	f.t.Helper()
	ctx := context.Background()
	_, err := f.svc.Update(ctx, f.actor(f.alice, ""), key, c)
	if contract.CodeOf(err) != contract.StepUpRequired {
		return Board{}, err
	}
	return f.svc.Update(ctx, f.actor(f.alice, f.approve(err)), key, c)
}

func (f *fixture) archive(key string, archive bool) (Board, error) {
	f.t.Helper()
	ctx := context.Background()
	call := f.svc.Restore
	if archive {
		call = f.svc.Archive
	}
	_, err := call(ctx, f.actor(f.alice, ""), key)
	if contract.CodeOf(err) != contract.StepUpRequired {
		return Board{}, err
	}
	return call(ctx, f.actor(f.alice, f.approve(err)), key)
}

func (f *fixture) stepUpUsed(id string) bool {
	f.t.Helper()
	return f.count(`SELECT used_at IS NOT NULL FROM step_up WHERE public_id = ?`, id) == 1
}

func wantCode(t *testing.T, err error, code contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != code {
		t.Fatalf("error = %v (%s), want %s", err, got, code)
	}
}

func ptr(s string) *string {
	return &s
}

func TestValidKey(t *testing.T) {
	for _, key := range []string{"GJ", "GJB", "ABCDEF"} {
		if !ValidKey(key) {
			t.Errorf("ValidKey(%q) = false", key)
		}
	}
	for _, key := range []string{"", "G", "ABCDEFG", "gj", "Gj", "G1", "G-J", "GÉ", " GJ"} {
		if ValidKey(key) {
			t.Errorf("ValidKey(%q) = true", key)
		}
	}
}

func TestCreateRefusesBadInputBeforeAnyStepUp(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cases := []struct {
		key, name, branch string
		code              contract.Code
	}{
		{"G", "Board", "", contract.InvalidInput},
		{"GJBOARD", "Board", "", contract.InvalidInput},
		{"gj", "Board", "", contract.InvalidInput},
		{"G1", "Board", "", contract.InvalidInput},
		{"GJ", "", "", contract.InvalidInput},
		{"GJ", strings.Repeat("n", MaxNameRunes+1), "", contract.TooLarge},
		{"GJ", "Board", "bad..branch", contract.InvalidInput},
		{"GJ", "Board", "HEAD", contract.InvalidInput},
	}
	for _, c := range cases {
		_, err := f.svc.Create(ctx, f.actor(f.alice, ""), c.key, c.name, c.branch)
		wantCode(t, err, c.code)
	}
	if n := f.count(`SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("%d step-ups recorded for refused input", n)
	}
}

func TestCreateWithoutStepUpAsksForOne(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(context.Background(), f.actor(f.alice, ""), "GJB", " Giraffe JobBoard ", "")
	wantCode(t, err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	var action, params, description string
	if err := f.st.Task.Reader.QueryRow(`SELECT action, params, description FROM step_up WHERE public_id = ?`, d.StepUpID).Scan(&action, &params, &description); err != nil {
		t.Fatal(err)
	}
	if action != ActionCreate || params != `{"default_branch":"main","key":"GJB","name":"Giraffe JobBoard"}` {
		t.Errorf("step-up = %s %s", action, params)
	}
	if !strings.Contains(description, "GJB") || !strings.Contains(description, "main") {
		t.Errorf("description = %q", description)
	}
	if n := f.count(`SELECT count(*) FROM board`); n != 0 {
		t.Errorf("%d boards created without a step-up", n)
	}
}

func TestCreateWithApprovedStepUp(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJB", "Giraffe JobBoard", "")
	if b.Key != "GJB" || b.Name != "Giraffe JobBoard" || b.DefaultBranch != "main" || b.Archived || b.NextTicketNumber != 1 || !b.CreatedAt.Equal(start) {
		t.Errorf("board = %+v", b)
	}
	if n := f.count(`SELECT count(*) FROM board WHERE id = ? AND next_ticket_number = 1 AND next_epic_number = 1 AND created_by = ?`, b.ID, f.alice.AccountID); n != 1 {
		t.Error("counters or creator not set")
	}
	for _, id := range []int64{f.alice.AccountID, f.bob.AccountID, f.carol} {
		if f.count(`SELECT count(*) FROM board_member WHERE board_id = ? AND account_id = ?`, b.ID, id) != 1 {
			t.Errorf("human %d is not a member", id)
		}
	}
	if f.count(`SELECT count(*) FROM board_member WHERE board_id = ? AND account_id = ?`, b.ID, f.robot.AccountID) != 0 {
		t.Error("an agent became a member on create")
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ? AND actor_id = ?`, b.ID, ActionCreate, f.alice.AccountID); n != 1 {
		t.Errorf("%d create activity entries", n)
	}
	if n := f.count(`SELECT count(*) FROM board_event WHERE board_id = ? AND entity = 'board' AND entity_id = ?`, b.ID, b.ID); n != 1 {
		t.Errorf("%d board events", n)
	}
	got, err := f.svc.Get(context.Background(), f.bob.AccountID, "GJB")
	if err != nil || got.ID != b.ID {
		t.Errorf("Get = %+v, %v", got, err)
	}
}

func TestCreateKeepsTheGivenBranch(t *testing.T) {
	f := newFixture(t)
	if b := f.create("GJ", "Board", "develop"); b.DefaultBranch != "develop" {
		t.Errorf("default branch = %q", b.DefaultBranch)
	}
}

func TestStepUpForOtherParametersIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Board", "")
	id := f.approve(err)
	_, err = f.svc.Create(ctx, f.actor(f.alice, id), "GJ", "Other name", "")
	wantCode(t, err, contract.StepUpRequired)
	_, err = f.svc.Archive(ctx, f.actor(f.alice, id), "GJ")
	wantCode(t, err, contract.NotFound)
	if f.stepUpUsed(id) || f.count(`SELECT count(*) FROM board`) != 0 {
		t.Error("a mismatched step-up was used or created a board")
	}
	if _, err := f.svc.Create(ctx, f.actor(f.alice, id), "GJ", "Board", ""); err != nil {
		t.Fatalf("matching call: %v", err)
	}
	if !f.stepUpUsed(id) {
		t.Error("step-up not marked used")
	}
	_, err = f.svc.Create(ctx, f.actor(f.alice, id), "GH", "Board", "")
	wantCode(t, err, contract.StepUpRequired)
}

func TestAnotherHumansStepUpIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Board", "")
	id := f.approve(err)
	_, err = f.svc.Create(ctx, f.actor(f.bob, id), "GJ", "Board", "")
	wantCode(t, err, contract.StepUpRequired)
}

func TestAgentsAndNoAdminTokensCannotChangeBoards(t *testing.T) {
	f := newFixture(t)
	f.create("GJ", "Board", "")
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for _, p := range []auth.Principal{f.robot, noAdmin} {
		_, err := f.svc.Create(ctx, f.actor(p, ""), "AB", "Board", "")
		wantCode(t, err, contract.Forbidden)
		_, err = f.svc.Create(ctx, f.actor(p, "SOMEID"), "AB", "Board", "")
		wantCode(t, err, contract.Forbidden)
		_, err = f.svc.Update(ctx, f.actor(p, ""), "GJ", Changes{Name: ptr("x")})
		wantCode(t, err, contract.Forbidden)
		_, err = f.svc.Archive(ctx, f.actor(p, ""), "GJ")
		wantCode(t, err, contract.Forbidden)
		_, err = f.svc.Restore(ctx, f.actor(p, ""), "GJ")
		wantCode(t, err, contract.Forbidden)
	}
	_, err := f.svc.Create(ctx, f.actor(auth.Principal{}, ""), "AB", "Board", "")
	wantCode(t, err, contract.IdentityNotResolved)
	if n := f.count(`SELECT count(*) FROM step_up WHERE requested_by <> ?`, f.alice.AccountID); n != 0 {
		t.Errorf("%d step-ups recorded for refused callers", n)
	}
}

func TestKeysAreNeverReused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b := f.create("GJ", "Board", "")
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Again", "")
	wantCode(t, err, contract.InvalidInput)
	f.exec(`UPDATE board SET deleted_at = 1, deleted_by = ? WHERE id = ?`, f.alice.AccountID, b.ID)
	_, err = f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Again", "")
	wantCode(t, err, contract.InvalidInput)
	if d, _ := errs.DetailsOf(err); d.Field != "key" {
		t.Errorf("details = %+v", d)
	}
	if _, err := f.svc.Get(ctx, f.alice.AccountID, "GJ"); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("deleted board readable: %v", err)
	}
	f.create("AB", "Other", "")
	_, err = f.update("AB", Changes{Key: ptr("GJ")})
	wantCode(t, err, contract.InvalidInput)
}

func TestKeyTakenBetweenRequestAndUseIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Board", "")
	id := f.approve(err)
	f.exec(`INSERT INTO board (key, name, created_at, updated_at) VALUES ('GJ', 'Racer', 1, 1)`)
	_, err = f.svc.Create(ctx, f.actor(f.alice, id), "GJ", "Board", "")
	wantCode(t, err, contract.InvalidInput)
	if f.stepUpUsed(id) {
		t.Error("the step-up was used by a failed create")
	}
}

func TestUpdateNameBranchAndKey(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJ", "Board", "")
	f.mu.Lock()
	f.now = f.now.Add(time.Minute)
	f.mu.Unlock()
	got, err := f.update("GJ", Changes{Key: ptr("GJB"), Name: ptr("Renamed"), DefaultBranch: ptr("trunk")})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != b.ID || got.Key != "GJB" || got.Name != "Renamed" || got.DefaultBranch != "trunk" || !got.UpdatedAt.Equal(start.Add(time.Minute)) {
		t.Errorf("board = %+v", got)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ?`, b.ID, ActionUpdate); n != 3 {
		t.Errorf("%d update activity entries, want one per field", n)
	}
	if n := f.count(`SELECT count(*) FROM board_event WHERE board_id = ?`, b.ID); n != 2 {
		t.Errorf("%d board events", n)
	}
	got, err = f.update("GJB", Changes{Name: ptr("Again")})
	if err != nil || got.Name != "Again" || got.Key != "GJB" || got.DefaultBranch != "trunk" {
		t.Errorf("name-only update = %+v, %v", got, err)
	}
}

func TestUpdateRefusesBadChanges(t *testing.T) {
	f := newFixture(t)
	f.create("GJ", "Board", "")
	ctx := context.Background()
	cases := []struct {
		changes Changes
		code    contract.Code
	}{
		{Changes{}, contract.InvalidInput},
		{Changes{Name: ptr("Board"), Key: ptr("GJ"), DefaultBranch: ptr("main")}, contract.InvalidInput},
		{Changes{Key: ptr("gj")}, contract.InvalidInput},
		{Changes{Name: ptr(" ")}, contract.InvalidInput},
		{Changes{DefaultBranch: ptr("a b")}, contract.InvalidInput},
	}
	for _, c := range cases {
		_, err := f.svc.Update(ctx, f.actor(f.alice, ""), "GJ", c.changes)
		wantCode(t, err, c.code)
	}
	_, err := f.svc.Update(ctx, f.actor(f.alice, ""), "NOPE", Changes{Name: ptr("x")})
	wantCode(t, err, contract.NotFound)
	if n := f.count(`SELECT count(*) FROM step_up WHERE action = ?`, ActionUpdate); n != 0 {
		t.Errorf("%d step-ups recorded for refused updates", n)
	}
}

func TestKeyIsImmutableAfterATicket(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJ", "Board", "")
	f.exec(`UPDATE board SET next_ticket_number = 2 WHERE id = ?`, b.ID)
	_, err := f.svc.Update(context.Background(), f.actor(f.alice, ""), "GJ", Changes{Key: ptr("GJB")})
	wantCode(t, err, contract.Conflict)
	got, err := f.update("GJ", Changes{Key: ptr("GJ"), Name: ptr("Still editable")})
	if err != nil || got.Name != "Still editable" {
		t.Errorf("name change after a ticket = %+v, %v", got, err)
	}
}

func TestKeyLockedBetweenRequestAndUseIsRefused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b := f.create("GJ", "Board", "")
	_, err := f.svc.Update(ctx, f.actor(f.alice, ""), "GJ", Changes{Key: ptr("GJB")})
	id := f.approve(err)
	f.exec(`UPDATE board SET next_ticket_number = 2 WHERE id = ?`, b.ID)
	_, err = f.svc.Update(ctx, f.actor(f.alice, id), "GJ", Changes{Key: ptr("GJB")})
	wantCode(t, err, contract.Conflict)
	if f.stepUpUsed(id) {
		t.Error("the step-up was used by a failed update")
	}
}

func TestArchiveAndRestore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create("AB", "Alpha", "")
	b := f.create("GJ", "Board", "")
	_, err := f.archive("GJ", false)
	wantCode(t, err, contract.Conflict)
	got, err := f.archive("GJ", true)
	if err != nil || !got.Archived || !got.ArchivedAt.Equal(start) {
		t.Fatalf("Archive = %+v, %v", got, err)
	}
	active, _ := f.svc.List(ctx, f.bob.AccountID, false)
	if len(active) != 1 || active[0].Key != "AB" {
		t.Errorf("active boards = %+v", active)
	}
	archived, _ := f.svc.List(ctx, f.bob.AccountID, true)
	if len(archived) != 1 || archived[0].Key != "GJ" || !archived[0].Archived {
		t.Errorf("archived boards = %+v", archived)
	}
	if got, err := f.svc.Get(ctx, f.bob.AccountID, "GJ"); err != nil || !got.Archived {
		t.Errorf("Get archived = %+v, %v", got, err)
	}
	_, err = f.archive("GJ", true)
	wantCode(t, err, contract.Conflict)
	got, err = f.archive("GJ", false)
	if err != nil || got.Archived || !got.ArchivedAt.IsZero() {
		t.Fatalf("Restore = %+v, %v", got, err)
	}
	active, _ = f.svc.List(ctx, f.bob.AccountID, false)
	if len(active) != 2 {
		t.Errorf("active boards after restore = %+v", active)
	}
	for _, action := range []string{ActionArchive, ActionRestore} {
		if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ?`, b.ID, action); n != 1 {
			t.Errorf("%d %s entries", n, action)
		}
	}
}

func TestMembersOnlySeeTheirBoards(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b := f.create("GJ", "Board", "")
	f.create("AB", "Alpha", "")
	if _, err := f.svc.Get(ctx, f.robot.AccountID, "GJ"); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("non-member Get: %v", err)
	}
	if list, _ := f.svc.List(ctx, f.robot.AccountID, false); len(list) != 0 {
		t.Errorf("non-member List = %+v", list)
	}
	if err := f.svc.AddMember(ctx, b.ID, f.robot.AccountID, write.Meta{}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.AddMember(ctx, b.ID, f.robot.AccountID, write.Meta{}); err != nil {
		t.Fatalf("adding twice: %v", err)
	}
	if n := f.count(`SELECT count(*) FROM activity WHERE board_id = ? AND action = ?`, b.ID, ActionAddMember); n != 1 {
		t.Errorf("%d add-member entries, want 1", n)
	}
	list, _ := f.svc.List(ctx, f.robot.AccountID, false)
	if len(list) != 1 || list[0].Key != "GJ" {
		t.Errorf("member List = %+v", list)
	}
	if _, err := f.svc.Get(ctx, f.robot.AccountID, "GJ"); err != nil {
		t.Errorf("member Get: %v", err)
	}
	wantCode(t, f.svc.AddMember(ctx, b.ID, 999, write.Meta{}), contract.NotFound)
	wantCode(t, f.svc.AddMember(ctx, 999, f.robot.AccountID, write.Meta{}), contract.NotFound)
}

func TestAddToAllBoardsSkipsDeletedBoards(t *testing.T) {
	f := newFixture(t)
	f.create("GJ", "Board", "")
	gone := f.create("AB", "Gone", "")
	f.exec(`UPDATE board SET deleted_at = 1 WHERE id = ?`, gone.ID)
	dave := f.account("dave", "human", "active")
	_, err := write.New(f.st, f.clock).Do(context.Background(), write.Meta{}, func(w *write.W) (write.Result, error) {
		return write.Result{}, AddToAllBoards(w, dave)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM board_member WHERE account_id = ?`, dave); n != 1 {
		t.Errorf("dave is a member of %d boards, want 1", n)
	}
}

func TestKeyedRetryReplaysTheCreatedBoard(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Board", "")
	id := f.approve(err)
	a := f.actor(f.alice, id)
	a.Meta.RequestKey = "req-1"
	a.Meta.RequestHash = write.RequestHash("POST", "/api/v1/boards", []byte(`{"key":"GJ"}`))
	first, err := f.svc.Create(ctx, a, "GJ", "Board", "")
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Create(ctx, a, "GJ", "Board", "")
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if again != first {
		t.Errorf("retry = %+v, want %+v", again, first)
	}
	if n := f.count(`SELECT count(*) FROM board`); n != 1 {
		t.Errorf("%d boards after a retry", n)
	}
}

func TestSuggestKeyFrom(t *testing.T) {
	none := func(string) bool { return false }
	cases := map[string]string{
		"Giraffe.JobBoard":                  "GJB",
		"giraffe-job_board":                 "GJB",
		"JobBoard":                          "JB",
		"jobboard":                          "JO",
		"HTTPServer":                        "HS",
		"myAPI":                             "MA",
		"web2app":                           "WA",
		"x":                                 "XA",
		"one two three four five six seven": "OTTFFS",
	}
	for name, want := range cases {
		if got, ok := SuggestKeyFrom(name, none); !ok || got != want {
			t.Errorf("SuggestKeyFrom(%q) = %q, %v; want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "123", "---", "ÉÉ"} {
		if got, ok := SuggestKeyFrom(name, none); ok {
			t.Errorf("SuggestKeyFrom(%q) = %q, want none", name, got)
		}
	}
}

func TestSuggestKeySkipsTakenKeys(t *testing.T) {
	takenSet := func(keys ...string) func(string) bool {
		m := map[string]bool{}
		for _, k := range keys {
			m[k] = true
		}
		return func(k string) bool { return m[k] }
	}
	cases := []struct {
		taken []string
		want  string
	}{
		{[]string{"GJB"}, "GJ"},
		{[]string{"GJB", "GJ"}, "GIJB"},
		{[]string{"GJB", "GJ", "GIJB", "GIRJB", "GIRAJB", "GIRAFJ", "GIRAFF"}, "GJOB"},
	}
	for _, c := range cases {
		got, ok := SuggestKeyFrom("Giraffe.JobBoard", takenSet(c.taken...))
		if !ok || got != c.want {
			t.Errorf("taken %v: got %q, want %q", c.taken, got, c.want)
		}
		if !ValidKey(got) {
			t.Errorf("suggested %q is not a valid key", got)
		}
	}
	all := func(string) bool { return true }
	if got, ok := SuggestKeyFrom("Giraffe.JobBoard", all); ok {
		t.Errorf("everything taken: got %q", got)
	}
}

func TestSuggestKeyAvoidsKeysOfDeletedBoards(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJB", "Board", "")
	f.exec(`UPDATE board SET deleted_at = 1 WHERE id = ?`, b.ID)
	got, err := f.svc.SuggestKey(context.Background(), "Giraffe.JobBoard")
	if err != nil || got != "GJ" {
		t.Errorf("SuggestKey = %q, %v; want GJ", got, err)
	}
	_, err = f.svc.SuggestKey(context.Background(), "123")
	wantCode(t, err, contract.InvalidInput)
}

func TestFormerKeysOfRenamedBoardsAreNeverReused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create("GJ", "Board", "")
	if _, err := f.update("GJ", Changes{Key: ptr("GJX")}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Newcomer", "")
	wantCode(t, err, contract.InvalidInput)
	f.create("AB", "Other", "")
	_, err = f.svc.Update(ctx, f.actor(f.alice, ""), "AB", Changes{Key: ptr("GJ")})
	wantCode(t, err, contract.InvalidInput)
	if got, err := f.svc.SuggestKey(ctx, "Giraffe.J"); err != nil || got == "GJ" {
		t.Errorf("SuggestKey = %q, %v; GJ is reserved", got, err)
	}
	got, err := f.update("GJX", Changes{Key: ptr("GJ")})
	if err != nil || got.Key != "GJ" {
		t.Errorf("renaming back to its own former key = %+v, %v", got, err)
	}
}

func TestTheStoreRefusesAReservedKey(t *testing.T) {
	f := newFixture(t)
	b := f.create("GJ", "Board", "")
	f.exec(`UPDATE board SET key = 'GJX' WHERE id = ?`, b.ID)
	if _, err := f.st.Task.Writer.Exec(`INSERT INTO board (key, name, created_at, updated_at) VALUES ('GJ', 'Sneak', 1, 1)`); err == nil {
		t.Error("the store let another board take a former key")
	}
	other := f.create("AB", "Other", "")
	if _, err := f.st.Task.Writer.Exec(`UPDATE board SET key = 'GJ' WHERE id = ?`, other.ID); err == nil {
		t.Error("the store let another board rename to a former key")
	}
}

func TestKeysWithAHighWaterMarkAreNeverReused(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	err := f.st.SecurityWrite(ctx, func(sec *store.Security) error {
		_, err := sec.EnsureHighWater(ctx, "GJB", store.CounterEpic, 1)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Create(ctx, f.actor(f.alice, ""), "GJB", "Board", "")
	wantCode(t, err, contract.InvalidInput)
	f.create("AB", "Other", "")
	_, err = f.svc.Update(ctx, f.actor(f.alice, ""), "AB", Changes{Key: ptr("GJB")})
	wantCode(t, err, contract.InvalidInput)
	if got, err := f.svc.SuggestKey(ctx, "Giraffe.JobBoard"); err != nil || got != "GJ" {
		t.Errorf("SuggestKey = %q, %v; want GJ", got, err)
	}
}

func TestKeyedRetryWithoutAStepUpAsksAgain(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.svc.Create(ctx, f.actor(f.alice, ""), "GJ", "Board", "")
	id := f.approve(err)
	a := f.actor(f.alice, id)
	a.Meta.RequestKey = "req-1"
	a.Meta.RequestHash = write.RequestHash("POST", "/api/v1/boards", []byte(`{"key":"GJ"}`))
	if _, err := f.svc.Create(ctx, a, "GJ", "Board", ""); err != nil {
		t.Fatal(err)
	}
	a.StepUpID = ""
	_, err = f.svc.Create(ctx, a, "GJ", "Board", "")
	wantCode(t, err, contract.InvalidInput)
	_, err = f.svc.Update(ctx, a, "GJ", Changes{Name: ptr("Renamed")})
	wantCode(t, err, contract.StepUpRequired)
	if n := f.count(`SELECT count(*) FROM step_up`); n != 2 {
		t.Errorf("%d step-ups, want a new one for the call without a step-up", n)
	}
}
