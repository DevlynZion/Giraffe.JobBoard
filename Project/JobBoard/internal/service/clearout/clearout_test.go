package clearout

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	day     = 24 * time.Hour
	graceMs = int64(7 * day / time.Millisecond)
)

var (
	alice   = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	robot   = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	envUser = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeNoAdmin}
	june    = Choice{ClosedBefore: "2026-06-01"}
	start   = time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
)

type fixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	purger  *Purger
	tickets *ticket.Service
	stepUps *stepup.Service
	now     time.Time
	itime   int64
	keys    int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.Open(context.Background(), dataDir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: start, itime: 1000}
	clock := func() time.Time { return f.now }
	itime := func() int64 { return f.itime }
	pipeline := write.New(st, clock)
	f.stepUps = stepup.New(st)
	f.stepUps.Now = clock
	backups := backup.New(st, pipeline, f.stepUps, dataDir, filepath.Join(dataDir, "backups"))
	backups.Now = clock
	backups.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	f.svc = New(st, pipeline, f.stepUps, backups, itime)
	f.svc.Now = clock
	f.purger = NewPurger(st, pipeline)
	f.tickets = ticket.New(st, pipeline, itime)
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1), (2, 'ZB', 'Zebra', 1, 1), (3, 'NO', 'Not a member', 1, 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 2, 1), (2, 1, 1)`)
	return f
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

func (f *fixture) want(what string, want int64, query string, args ...any) {
	f.t.Helper()
	if got := f.count(query, args...); got != want {
		f.t.Errorf("%s = %d, want %d", what, got, want)
	}
}

func at(date string) any {
	if date == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339, date+"T12:00:00Z")
	if err != nil {
		panic(err)
	}
	return parsed.UnixMilli()
}

func (f *fixture) epic(id int64, closed string) {
	f.t.Helper()
	state := "open"
	if closed != "" {
		state = "closed"
	}
	f.exec(`INSERT INTO epic (id, board_id, number, title, state, closed_at, created_at, updated_at) VALUES (?1, 1, ?1, 'Epic', ?2, ?3, 1, 1)`, id, state, at(closed))
}

func (f *fixture) ticket(id, board, epic int64, stage, closed string) {
	f.t.Helper()
	f.exec(`INSERT INTO ticket (id, board_id, number, title, stage, closed, closed_at, epic_id, rank, created_at, updated_at) VALUES (?1, ?2, ?1, 'T', ?3, ?4 IS NOT NULL, ?4, nullif(?5, 0), 'a', 1, 1)`,
		id, board, stage, at(closed), epic)
}

func (f *fixture) actor(stepUpID string) stepup.Actor {
	f.keys++
	return f.actorWithKey(stepUpID, fmt.Sprintf("k%d", f.keys))
}

func (f *fixture) actorWithKey(stepUpID, key string) stepup.Actor {
	return stepup.Actor{
		Principal: alice,
		Meta:      write.Meta{Interface: write.InterfaceAPI, RequestKey: key, RequestHash: write.TextHash("same")},
		StepUpID:  stepUpID,
		SourceIP:  "192.0.2.7",
	}
}

func (f *fixture) approve(err error, description string) string {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if !errors.Is(err, errs.ErrStepUpRequired) || d.StepUpID == "" {
		f.t.Fatalf("err = %v, want step_up_required", err)
	}
	asked, err := f.stepUps.Get(context.Background(), alice.AccountID, d.StepUpID)
	if err != nil {
		f.t.Fatal(err)
	}
	if asked.Description != description {
		f.t.Errorf("the step-up shows %q, want %q", asked.Description, description)
	}
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), 1, ?1, ?1 + 3600000, ?1)`, f.now.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), d.StepUpID, session); err != nil {
		f.t.Fatal(err)
	}
	return d.StepUpID
}

func (f *fixture) preview(choice Choice) Preview {
	f.t.Helper()
	p, err := f.svc.Preview(context.Background(), alice, "GJ", choice)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) run(choice Choice) Clearout {
	f.t.Helper()
	p := f.preview(choice)
	_, err := f.svc.Run(context.Background(), f.actor(""), "GJ", p.Cutoff, p.Counts)
	id := f.approve(err, p.Description)
	c, err := f.svc.Run(context.Background(), f.actor(id), "GJ", p.Cutoff, p.Counts)
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func TestTheInstanceClockIsReadBeforeTheTransaction(t *testing.T) {
	f := newFixture(t)
	f.sample()
	f.svc.itime = func() int64 {
		if f.st.Task.Writer.Stats().InUse > 0 {
			t.Error("the instance clock was read while the writer was held")
		}
		return f.itime
	}
	c := f.run(june)
	if _, err := f.undo(c.ID, c.Counts.String()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) purge() int {
	f.t.Helper()
	for runs := 1; ; runs++ {
		more, err := f.purger.Run(context.Background(), f.itime)
		if err != nil {
			f.t.Fatal(err)
		}
		if !more {
			return runs
		}
	}
}

func (f *fixture) securityEvents(name string) []store.SecurityEvent {
	f.t.Helper()
	var found []store.SecurityEvent
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, e := range events {
			if e.Event == name {
				found = append(found, e)
			}
		}
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return found
}

func wantCode(t *testing.T, err error, want contract.Code, reason string) {
	t.Helper()
	if contract.CodeOf(err) != want || !strings.Contains(fmt.Sprint(err), reason) {
		t.Errorf("err = %v, want %s with %q", err, want, reason)
	}
}

func (f *fixture) sample() {
	f.t.Helper()
	f.epic(1, "2026-05-20")
	f.epic(2, "2026-05-20")
	f.epic(3, "2026-07-01")
	f.epic(4, "2026-04-01")
	f.epic(5, "")
	f.ticket(1, 1, 1, "done", "2026-05-01")
	f.ticket(2, 1, 1, "backlog", "2026-05-31")
	f.ticket(3, 1, 2, "done", "2026-05-01")
	f.ticket(4, 1, 2, "done", "2026-06-02")
	f.ticket(5, 1, 3, "done", "2026-05-02")
	f.ticket(6, 1, 5, "done", "2026-05-03")
	f.ticket(7, 1, 0, "backlog", "")
	f.ticket(8, 1, 0, "done", "")
	f.ticket(9, 2, 0, "done", "2026-05-01")
	f.exec(`UPDATE ticket SET closed_at = ? WHERE id = 7`, at("2020-01-01"))
	f.exec(`UPDATE ticket SET closed_at = ? WHERE id = 6`, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()-1)
	f.exec(`INSERT INTO ticket (id, board_id, number, title, stage, closed, closed_at, rank, created_at, updated_at) VALUES (10, 1, 10, 'At the cutoff', 'done', 1, ?, 'a', 1, 1)`,
		time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
}

func TestPreviewCountsOnlyWhatWasClosedBeforeTheCutoff(t *testing.T) {
	f := newFixture(t)
	f.sample()
	p := f.preview(june)
	if p.Counts != (Counts{Tickets: 5, Epics: 2}) {
		t.Errorf("counts = %+v, want 5 tickets and epics 1 and 4", p.Counts)
	}
	if want := "Clear out 5 closed tickets and 2 closed epics on board GJ, closed before 1 June 2026"; p.Description != want {
		t.Errorf("description = %q, want %q", p.Description, want)
	}
	if p.Oldest.UnixMilli() != at("2026-04-01") || p.Newest.Format(time.RFC3339Nano) != "2026-05-31T23:59:59.999Z" {
		t.Errorf("oldest %s, newest %s", p.Oldest, p.Newest)
	}
	if p := f.preview(Choice{All: true}); p.Counts != (Counts{Tickets: 7, Epics: 4}) || p.Description != "Clear out 7 closed tickets and 4 closed epics on board GJ, whenever they were closed" {
		t.Errorf("all = %+v", p)
	}
	if p := f.preview(Choice{OlderThan: "9mo"}); p.Counts != (Counts{}) || !p.Oldest.IsZero() || !p.Newest.IsZero() {
		t.Errorf("nothing that old, but got %+v", p)
	}
	if p := f.preview(Choice{ClosedBefore: "2026-04-02"}); p.Counts != (Counts{Epics: 1}) || !strings.HasPrefix(p.Description, "Clear out 1 closed epic on board GJ,") {
		t.Errorf("only an epic = %+v", p)
	}
	f.want("hidden tickets", 0, `SELECT COUNT(*) FROM ticket WHERE clearout_id IS NOT NULL`)
}

func TestTheStepUpShowsTheTextOfTheDesign(t *testing.T) {
	f := newFixture(t)
	for i := range int64(412) {
		f.ticket(i+1, 1, 0, "done", "2026-05-01")
	}
	if got, want := f.preview(june).Description, "Clear out 412 closed tickets on board GJ, closed before 1 June 2026"; got != want {
		t.Errorf("description = %q, want %q", got, want)
	}
}

func TestRunHidesExactlyWhatThePreviewCounted(t *testing.T) {
	f := newFixture(t)
	f.sample()
	c := f.run(june)
	if c.Counts != (Counts{Tickets: 5, Epics: 2}) || c.Board != "GJ" || c.Grace != 7*day || !c.ClosedBefore.Equal(time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)) || !c.CreatedAt.Equal(f.now) {
		t.Errorf("clear-out = %+v", c)
	}
	f.want("hidden tickets", 5, `SELECT COUNT(*) FROM ticket WHERE clearout_id = ? AND id IN (1, 2, 3, 5, 6)`, c.ID)
	f.want("all hidden tickets", 5, `SELECT COUNT(*) FROM ticket WHERE clearout_id IS NOT NULL`)
	f.want("hidden epics", 2, `SELECT COUNT(*) FROM epic WHERE clearout_id = ? AND id IN (1, 4)`, c.ID)
	f.want("all hidden epics", 2, `SELECT COUNT(*) FROM epic WHERE clearout_id IS NOT NULL`)
	f.want("clear-out rows", 1, `SELECT COUNT(*) FROM clearout WHERE board_id = 1 AND ticket_count = 5 AND epic_count = 2 AND created_by = 1 AND purge_after_itime = ?
		AND closed_before_at = ? AND step_up_id = (SELECT id FROM step_up WHERE status = 'used') AND backup_id = (SELECT id FROM backup)`, 1000+graceMs, c.ClosedBefore.UnixMilli())
	f.want("summary entries", 1, `SELECT COUNT(*) FROM activity WHERE action LIKE 'clearout%'`)
	f.want("summary entry", 1, `SELECT COUNT(*) FROM activity WHERE action = 'clearout.run' AND board_id = 1 AND ticket_id IS NULL AND actor_id = 1
		AND message = 'Cleared out 5 closed tickets and 2 closed epics, closed before 1 June 2026'
		AND new_value = '{"clearout":1,"closed_before":"2026-06-01T00:00:00Z","tickets":5,"epics":2}'`)
	f.want("board events", 1, `SELECT COUNT(*) FROM board_event WHERE board_id = 1 AND entity = 'board' AND json_extract(change, '$."clearout.run".tickets') = 5`)
	events := f.securityEvents("clearout")
	if len(events) != 1 || events[0].AccountName != "alice" || events[0].BoardKey != "GJ" || events[0].SourceIP != "192.0.2.7" || string(events[0].Details) != `{"clearout":1,"closed_before":"2026-06-01T00:00:00Z","tickets":5,"epics":2}` {
		t.Errorf("security events = %+v", events)
	}
	if _, err := f.tickets.Show(context.Background(), alice.AccountID, "GJ-1"); !errors.Is(err, errs.ErrNotFound) {
		t.Errorf("Show of a cleared ticket = %v, want not_found", err)
	}
	if p := f.preview(june); p.Counts != (Counts{}) {
		t.Errorf("a second preview counts %+v", p.Counts)
	}
}

func TestRunRefusals(t *testing.T) {
	f := newFixture(t)
	f.sample()
	ctx := context.Background()
	p := f.preview(june)
	for name, who := range map[string]auth.Principal{"agent": robot, "no administrative scope": envUser} {
		a := f.actor("")
		a.Principal = who
		_, err := f.svc.Run(ctx, a, "GJ", p.Cutoff, p.Counts)
		wantCode(t, err, contract.Forbidden, "")
		_, err = f.svc.Undo(ctx, a, 1)
		wantCode(t, err, contract.Forbidden, "")
		if _, err := f.svc.Preview(ctx, who, "GJ", june); !errors.Is(err, errs.ErrForbidden) {
			t.Errorf("%s previews: %v", name, err)
		}
	}
	for _, key := range []string{"NO", "XX"} {
		_, err := f.svc.Run(ctx, f.actor(""), key, p.Cutoff, p.Counts)
		wantCode(t, err, contract.NotFound, "no such board")
	}
	_, err := f.svc.Run(ctx, f.actor(""), "GJ", p.Cutoff, Counts{Tickets: 4, Epics: 2})
	wantCode(t, err, contract.Conflict, "5 closed tickets and 2 closed epics, not 4 closed tickets and 2 closed epics")
	_, err = f.svc.Run(ctx, f.actor(""), "ZB", Cutoff{at: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)}, Counts{})
	wantCode(t, err, contract.Conflict, "nothing to clear out")
	_, err = f.svc.Run(ctx, f.actor("unknown"), "GJ", p.Cutoff, p.Counts)
	wantCode(t, err, contract.StepUpRequired, "")
	f.want("backups", 0, `SELECT COUNT(*) FROM backup`)
	f.want("clear-outs", 0, `SELECT COUNT(*) FROM clearout`)
}

func TestAChangeAfterTheApprovalStopsTheRun(t *testing.T) {
	f := newFixture(t)
	f.sample()
	p := f.preview(june)
	_, err := f.svc.Run(context.Background(), f.actor(""), "GJ", p.Cutoff, p.Counts)
	id := f.approve(err, p.Description)
	f.exec(`UPDATE ticket SET closed = 0, stage = 'backlog' WHERE id = 1`)
	_, err = f.svc.Run(context.Background(), f.actor(id), "GJ", p.Cutoff, p.Counts)
	wantCode(t, err, contract.Conflict, "preview it again")
	f.want("hidden tickets", 0, `SELECT COUNT(*) FROM ticket WHERE clearout_id IS NOT NULL`)
	f.want("unused step-ups", 1, `SELECT COUNT(*) FROM step_up WHERE status = 'approved'`)
	f.want("backups", 0, `SELECT COUNT(*) FROM backup`)
	other, err := june.Resolve(f.now)
	if err != nil {
		t.Fatal(err)
	}
	other.at = other.at.Add(-time.Hour)
	_, err = f.svc.Run(context.Background(), f.actor(id), "GJ", other, Counts{Tickets: 3, Epics: 1})
	wantCode(t, err, contract.StepUpRequired, "different parameters")
}

func TestARepeatedRequestReplaysTheClearout(t *testing.T) {
	f := newFixture(t)
	f.sample()
	p := f.preview(june)
	_, err := f.svc.Run(context.Background(), f.actor(""), "GJ", p.Cutoff, p.Counts)
	a := f.actorWithKey(f.approve(err, p.Description), "same-key")
	first, err := f.svc.Run(context.Background(), a, "GJ", p.Cutoff, p.Counts)
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(2 * day)
	again, err := f.svc.Run(context.Background(), a, "GJ", p.Cutoff, p.Counts)
	if err != nil || again != first {
		t.Errorf("repeated = %+v, %v, want %+v", again, err, first)
	}
	f.want("clear-outs", 1, `SELECT COUNT(*) FROM clearout`)
	f.want("backups", 1, `SELECT COUNT(*) FROM backup`)
}

func TestABackupIsTakenOnlyWhenNoneIsRecent(t *testing.T) {
	f := newFixture(t)
	f.sample()
	f.run(Choice{ClosedBefore: "2026-04-02"})
	f.want("pre-clear-out backups", 1, `SELECT COUNT(*) FROM backup WHERE kind = 'pre_clearout' AND finished_at IS NOT NULL AND error IS NULL`)
	f.now = f.now.Add(day)
	f.run(Choice{ClosedBefore: "2026-05-02"})
	f.want("backups while one is 24 hours old", 1, `SELECT COUNT(*) FROM backup`)
	f.now = f.now.Add(time.Second)
	f.run(june)
	f.want("backups once it is older", 2, `SELECT COUNT(*) FROM backup`)
	f.want("clear-outs that name the first backup", 2, `SELECT COUNT(*) FROM clearout WHERE backup_id = (SELECT MIN(id) FROM backup)`)
}

func TestAnEpicStaysWhileAnotherClearoutHidesItsTickets(t *testing.T) {
	f := newFixture(t)
	f.epic(1, "2026-05-20")
	f.ticket(1, 1, 1, "done", "2026-04-01")
	f.ticket(2, 1, 1, "done", "2026-05-01")
	first := f.run(Choice{ClosedBefore: "2026-04-15"})
	if second := f.run(june); second.Counts != (Counts{Tickets: 1}) {
		t.Errorf("second clear-out = %+v, want the epic to stay", second.Counts)
	}
	f.want("hidden epics", 0, `SELECT COUNT(*) FROM epic WHERE clearout_id IS NOT NULL`)
	f.itime += graceMs
	f.purge()
	f.want("tickets", 0, `SELECT COUNT(*) FROM ticket WHERE board_id = 1`)
	if p := f.preview(june); p.Counts != (Counts{Epics: 1}) {
		t.Errorf("after the purge of %d the epic alone should be left: %+v", first.ID, p.Counts)
	}
}

func (f *fixture) undo(id int64, counts string) (Clearout, error) {
	f.t.Helper()
	_, err := f.svc.Undo(context.Background(), f.actor(""), id)
	if !errors.Is(err, errs.ErrStepUpRequired) {
		return Clearout{}, err
	}
	return f.svc.Undo(context.Background(), f.actor(f.approve(err, fmt.Sprintf("Undo clear-out %d on board GJ: bring back %s", id, counts))), id)
}

func TestUndoBringsEverythingBack(t *testing.T) {
	f := newFixture(t)
	f.sample()
	f.exec(`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (7, 1, 1, 1), (7, 8, 1, 1), (1, 7, 1, 1)`)
	f.exec(`UPDATE ticket SET unfinished_blockers = 9 WHERE id = 7`)
	f.exec(`UPDATE epic SET merge_ticket_id = 6 WHERE id = 5`)
	f.exec(`UPDATE ticket SET is_merge_ticket = 1 WHERE id IN (5, 6)`)
	c := f.run(june)
	f.want("unfinished blockers while hidden", 0, `SELECT unfinished_blockers FROM ticket WHERE id = 7`)
	f.exec(`UPDATE ticket SET unfinished_blockers = 9 WHERE id = 7`)
	f.itime += graceMs - 1
	f.now = f.now.Add(time.Hour)
	if more, err := f.purger.Run(context.Background(), f.itime); more || err != nil {
		t.Fatalf("Run within the grace period = %v, %v", more, err)
	}
	undone, err := f.undo(c.ID, "5 closed tickets and 2 closed epics")
	if err != nil {
		t.Fatal(err)
	}
	if undone.Counts != c.Counts || !undone.UndoneAt.Equal(f.now) || !undone.ClosedBefore.Equal(c.ClosedBefore) || !undone.CreatedAt.Equal(c.CreatedAt) {
		t.Errorf("undone = %+v", undone)
	}
	f.want("hidden rows", 0, `SELECT (SELECT COUNT(*) FROM ticket WHERE clearout_id IS NOT NULL) + (SELECT COUNT(*) FROM epic WHERE clearout_id IS NOT NULL)`)
	f.want("unfinished blockers", 0, `SELECT unfinished_blockers FROM ticket WHERE id = 7`)
	f.want("merge ticket of the epic", 1, `SELECT is_merge_ticket FROM ticket WHERE id = 6`)
	f.want("former merge ticket", 0, `SELECT is_merge_ticket FROM ticket WHERE id = 5`)
	if tk, err := f.tickets.Show(context.Background(), alice.AccountID, "GJ-1"); err != nil || !tk.Closed {
		t.Errorf("Show after undo = %+v, %v", tk, err)
	}
	f.want("undo entries", 1, `SELECT COUNT(*) FROM activity WHERE action = 'clearout.undo' AND message = 'Undid clear-out 1: brought back 5 closed tickets and 2 closed epics'`)
	if events := f.securityEvents("clearout.undo"); len(events) != 1 || events[0].BoardKey != "GJ" {
		t.Errorf("security events = %+v", events)
	}
	_, err = f.undo(c.ID, "")
	wantCode(t, err, contract.Conflict, "already undone")
	f.itime += graceMs
	f.purge()
	f.want("tickets after an undone clear-out is due", 10, `SELECT COUNT(*) FROM ticket`)
	if p := f.preview(june); p.Counts != c.Counts {
		t.Errorf("preview after undo = %+v, want %+v", p.Counts, c.Counts)
	}
}

func TestUndoOnBoardIsForTheClearoutsOfThatBoard(t *testing.T) {
	f := newFixture(t)
	f.sample()
	c := f.run(june)
	stepUps := f.count(`SELECT COUNT(*) FROM step_up`)
	for _, key := range []string{"ZB", "XX", "NO", "", " GJ", "gj"} {
		_, err := f.svc.UndoOnBoard(context.Background(), f.actor(""), key, c.ID)
		wantCode(t, err, contract.NotFound, "no such clear-out")
	}
	f.want("step-ups", stepUps, `SELECT COUNT(*) FROM step_up`)
	f.want("undone clear-outs", 0, `SELECT COUNT(*) FROM clearout WHERE undone_at IS NOT NULL`)
	_, err := f.svc.UndoOnBoard(context.Background(), f.actor(""), "GJ", c.ID)
	id := f.approve(err, "Undo clear-out 1 on board GJ: bring back 5 closed tickets and 2 closed epics")
	if undone, err := f.svc.UndoOnBoard(context.Background(), f.actor(id), "GJ", c.ID); err != nil || undone.Counts != c.Counts {
		t.Errorf("undone = %+v, %v", undone, err)
	}
}

func TestUndoIsRefusedOnceTheGracePeriodIsOver(t *testing.T) {
	f := newFixture(t)
	f.sample()
	c := f.run(june)
	_, err := f.svc.Undo(context.Background(), f.actor(""), c.ID)
	id := f.approve(err, "Undo clear-out 1 on board GJ: bring back 5 closed tickets and 2 closed epics")
	f.itime += graceMs
	_, err = f.svc.Undo(context.Background(), f.actor(id), c.ID)
	wantCode(t, err, contract.Conflict, "grace period is over")
	f.purge()
	_, err = f.undo(c.ID, "")
	wantCode(t, err, contract.Conflict, "grace period is over")
	_, err = f.undo(99, "")
	wantCode(t, err, contract.NotFound, "no such clear-out")
	f.exec(`INSERT INTO clearout (id, board_id, ticket_count, epic_count, created_at, purge_after_itime) VALUES (50, 3, 1, 0, 1, ?)`, f.itime+1)
	_, err = f.undo(50, "")
	wantCode(t, err, contract.NotFound, "no such clear-out")
}

func TestUndoIsRefusedWhenThePurgeStartsBeforeItsTransaction(t *testing.T) {
	for name, hidden := range map[string]Counts{
		"tickets left":                {Tickets: PurgeBatch + 1},
		"epics left, tickets deleted": {Tickets: 1, Epics: PurgeBatch + 1},
		"epics only":                  {Epics: PurgeBatch + 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			for i := range hidden.Tickets {
				f.ticket(i+1, 1, 0, "done", "2026-05-01")
			}
			for i := range hidden.Epics {
				f.epic(i+1, "2026-05-01")
			}
			c := f.run(june)
			_, err := f.svc.Undo(context.Background(), f.actor(""), c.ID)
			id := f.approve(err, "Undo clear-out 1 on board GJ: bring back "+hidden.String())
			f.svc.itime = func() int64 {
				read := f.itime
				f.itime += graceMs
				if more, err := f.purger.Run(context.Background(), f.itime); err != nil || !more {
					t.Fatalf("first purge batch = %v, %v, want more", more, err)
				}
				return read
			}
			_, err = f.svc.Undo(context.Background(), f.actor(id), c.ID)
			wantCode(t, err, contract.Conflict, "grace period is over")
			f.want("rows still hidden", 1, `SELECT (SELECT COUNT(*) FROM ticket WHERE clearout_id = ?1) + (SELECT COUNT(*) FROM epic WHERE clearout_id = ?1)`, c.ID)
			f.want("rows left", 1, `SELECT (SELECT COUNT(*) FROM ticket) + (SELECT COUNT(*) FROM epic)`)
			f.want("undone clear-outs", 0, `SELECT COUNT(*) FROM clearout WHERE undone_at IS NOT NULL`)
			f.want("undo entries", 0, `SELECT COUNT(*) FROM activity WHERE action = 'clearout.undo'`)
			if events := f.securityEvents("clearout.undo"); len(events) != 0 {
				t.Errorf("security events = %+v", events)
			}
		})
	}
}

func TestUndoBringsBackAClearoutWithOnlyEpics(t *testing.T) {
	f := newFixture(t)
	f.epic(1, "2026-05-20")
	f.epic(2, "2026-05-21")
	c := f.run(june)
	f.itime += graceMs - 1
	undone, err := f.undo(c.ID, "2 closed epics")
	if err != nil {
		t.Fatal(err)
	}
	if undone.Counts != (Counts{Epics: 2}) {
		t.Errorf("undone = %+v", undone)
	}
	f.want("epics back", 2, `SELECT COUNT(*) FROM epic WHERE clearout_id IS NULL`)
}

func (f *fixture) create(title, description string) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), ticket.Actor{Principal: alice}, "GJ", ticket.Fields{Title: title, Description: description})
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *fixture) redescribe(tk ticket.Ticket, description string) {
	f.t.Helper()
	if _, err := f.tickets.Edit(context.Background(), ticket.Actor{Principal: alice}, tk.Ref, ticket.Patch{Description: &description}, tk.Revision); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) texts() string {
	f.t.Helper()
	var all string
	if err := f.st.Task.Reader.QueryRow(`SELECT COALESCE(group_concat(content, ', '), '') FROM (SELECT content FROM text_blob ORDER BY content)`).Scan(&all); err != nil {
		f.t.Fatal(err)
	}
	return all
}

func TestPurgeDeletesTheHiddenTicketsAndTheTextsOnlyTheyUsed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	gone := f.create("Old zebra", "a gone first version")
	f.redescribe(gone, "b gone second version")
	shared := f.create("Shares a text", "c kept by another ticket")
	kept := f.create("Stays", "c kept by another ticket")
	f.redescribe(kept, "d kept current version")
	f.redescribe(shared, "e gone too")
	comment, err := f.tickets.AddComment(ctx, ticket.Actor{Principal: alice}, gone.Ref, ticket.CommentText{Body: "f gone comment"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tickets.AddSubtask(ctx, ticket.Actor{Principal: alice}, gone.Ref, ticket.SubtaskText{Text: "item"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tickets.AddDependency(ctx, ticket.Actor{Principal: alice}, kept.Ref, gone.Ref); err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (1, 1, 'l', 1)`)
	f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (?, 1, 1)`, gone.ID)
	f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (?, 'branch', 'feat/x', 1)`, gone.ID)
	f.exec(`INSERT INTO agent_session (public_id, account_id, ticket_id, kind, started_at, ended_at, end_reason) VALUES ('s', 2, ?, 'claim', 1, 2, 'done')`, gone.ID)
	f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (?, 'g gone epic text', 1)`, write.TextHash("g gone epic text"))
	f.epic(1, "2026-05-20")
	f.exec(`UPDATE epic SET description_blob = ? WHERE id = 1`, write.TextHash("g gone epic text"))
	f.exec(`INSERT INTO activity (board_id, epic_id, at, interface, action, message) VALUES (1, 1, 1, 'api', 'epic.close', 'Closed epic GJ-E1')`)
	f.exec(`UPDATE ticket SET closed = 1, epic_id = 1, closed_at = ? WHERE id IN (?, ?)`, at("2026-05-01"), gone.ID, shared.ID)
	mentions := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ?`, kept.ID)
	c := f.run(june)
	before := len(f.securityEvents("clearout"))

	f.itime += graceMs - 1
	f.purge()
	f.want("tickets one tick before the end", 3, `SELECT COUNT(*) FROM ticket`)
	f.itime++
	f.now = f.now.Add(7 * day)
	f.purge()

	f.want("tickets", 1, `SELECT COUNT(*) FROM ticket`)
	f.want("epics", 0, `SELECT COUNT(*) FROM epic`)
	for _, table := range []string{"comment", "subtask", "ticket_label", "ticket_link", "dependency", "agent_session"} {
		f.want(table+" rows", 0, `SELECT COUNT(*) FROM `+table)
	}
	f.want("history of the kept ticket", mentions, `SELECT COUNT(*) FROM activity WHERE ticket_id = ?`, kept.ID)
	f.want("plain references", 1, `SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND new_value = ?`, kept.ID, `"`+gone.Ref+`"`)
	f.want("history of deleted tickets", 0, `SELECT COUNT(*) FROM activity WHERE ticket_id IN (?, ?)`, gone.ID, shared.ID)
	f.want("history of the epic", 1, `SELECT COUNT(*) FROM activity WHERE message = 'Closed epic GJ-E1' AND epic_id IS NULL`)
	f.want("search hits", 0, `SELECT COUNT(*) FROM ticket_fts WHERE ticket_fts MATCH 'zebra OR gone'`)
	if got, want := f.texts(), "c kept by another ticket, d kept current version"; got != want {
		t.Errorf("texts = %q, want %q (comment %d)", got, want, comment.ID)
	}
	f.want("purged clear-out", 1, `SELECT COUNT(*) FROM clearout WHERE id = ? AND purged_at = ?`, c.ID, f.now.UnixMilli())
	f.want("purge entries", 1, `SELECT COUNT(*) FROM activity WHERE action = 'clearout.purge' AND actor_id IS NULL AND interface = 'system' AND message = 'Permanently deleted the 2 closed tickets and 1 closed epic of clear-out 1'`)
	if after := len(f.securityEvents("clearout")); before != 1 || after != before {
		t.Errorf("clear-out security events: %d before the purge, %d after", before, after)
	}
	f.purge()
	f.want("purge entries after another run", 1, `SELECT COUNT(*) FROM activity WHERE action = 'clearout.purge'`)
	next := f.create("New", "")
	if next.Number <= kept.Number {
		t.Errorf("the next number is %d, want one never used", next.Number)
	}
}

func TestPurgeWorksInBatches(t *testing.T) {
	f := newFixture(t)
	for i := range int64(PurgeBatch + 1) {
		f.ticket(i+1, 1, 0, "done", "2026-05-01")
	}
	f.run(june)
	f.itime += graceMs
	more, err := f.purger.Run(context.Background(), f.itime)
	if err != nil || !more {
		t.Fatalf("first run = %v, %v, want more", more, err)
	}
	f.want("tickets after one batch", 1, `SELECT COUNT(*) FROM ticket`)
	f.want("purged clear-outs", 0, `SELECT COUNT(*) FROM clearout WHERE purged_at IS NOT NULL`)
	if runs := f.purge(); runs != 1 {
		t.Errorf("%d more runs, want 1", runs)
	}
	f.want("tickets", 0, `SELECT COUNT(*) FROM ticket`)
	f.want("purged clear-outs", 1, `SELECT COUNT(*) FROM clearout WHERE purged_at IS NOT NULL`)
}

func TestATextUsedAgainDuringThePurgeIsKept(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, text := range []string{"in history again", "unused"} {
		f.exec(`INSERT INTO text_blob (hash, content, created_at) VALUES (?, ?, 1)`, write.TextHash(text), text)
	}
	unused, last, err := f.purger.unusedTexts(ctx)
	if err != nil || len(unused) != 2 || last != 0 {
		t.Fatalf("unusedTexts = %d texts, %d, %v", len(unused), last, err)
	}
	_, err = f.purger.write(ctx, func(w *write.W) (int64, error) {
		return 0, w.Activity(write.ActivityEntry{BoardID: 1, Action: "x", OldValue: write.Blob(write.TextHash("in history again"))})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.purger.deleteTexts(ctx, unused, last); err != nil {
		t.Fatal(err)
	}
	if got := f.texts(); got != "in history again" {
		t.Errorf("texts = %q", got)
	}
}
