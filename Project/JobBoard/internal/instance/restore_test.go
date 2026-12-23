package instance

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type restoreFixture struct {
	t        *testing.T
	dir      string
	run      runResult
	deps     Deps
	accounts *account.Service
	tickets  *ticket.Service
	claims   *claim.Service
	zion     auth.Principal
	robot    auth.Principal
	helper   auth.Principal
}

func newRestoreFixture(t *testing.T) *restoreFixture {
	t.Helper()
	f := &restoreFixture{t: t, dir: filepath.Join(t.TempDir(), "inst")}
	f.start()
	zion, err := f.accounts.CreateHuman(context.Background(), "zion", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 1, 1)`)
	f.zion = auth.Principal{AccountID: zion.ID, Kind: auth.KindHuman, Name: "zion", Scope: auth.ScopeFull}
	f.robot, f.helper = f.agent("robot"), f.agent("helper")
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) SELECT 1, id, 1 FROM account`)
	return f
}

func (f *restoreFixture) start() {
	f.t.Helper()
	captured := captureDeps(f.t)
	f.run = startRun(f.t, Config{DataDir: f.dir, Port: portPtr(0)})
	f.deps = <-captured
	f.accounts = account.New(f.deps.Store, f.deps.Pipeline, nil)
	f.tickets = ticket.New(f.deps.Store, f.deps.Pipeline, f.deps.Clock.NowITime)
	f.claims = claim.New(f.deps.Store, f.deps.Pipeline, f.tickets, f.deps.Clock.NowITime)
}

func (f *restoreFixture) stop() {
	f.t.Helper()
	if err := f.run.stop(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *restoreFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.deps.Store.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *restoreFixture) agent(name string) auth.Principal {
	f.t.Helper()
	a, err := f.accounts.CreateAgent(context.Background(), name, 0, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return auth.Principal{AccountID: a.ID, Kind: auth.KindAgent, Name: name, Scope: auth.ScopeFull}
}

func (f *restoreFixture) token(p auth.Principal) token.Issued {
	f.t.Helper()
	issued, err := f.deps.Tokens.Issue(context.Background(), p.AccountID, "", time.Time{}, 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return issued
}

func (f *restoreFixture) tokenError(issued token.Issued) error {
	_, err := f.deps.Tokens.Authenticate(context.Background(), token.Presented{Token: issued.Token})
	return err
}

func (f *restoreFixture) create(title string) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Create(context.Background(), actorOf(f.zion), "GJ", ticket.Fields{Title: title, Column: string(ticket.Ready)})
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func (f *restoreFixture) claim(p auth.Principal, tk ticket.Ticket) {
	f.t.Helper()
	if _, err := f.claims.Claim(context.Background(), actorOf(p), tk.Ref, claim.Options{}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *restoreFixture) show(ref string) ticket.Ticket {
	f.t.Helper()
	tk, err := f.tickets.Show(context.Background(), f.zion.AccountID, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return tk
}

func actorOf(p auth.Principal) ticket.Actor {
	return ticket.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}}
}

func TestRestoreStartsANewEpochAndKeepsWhatMustSurvive(t *testing.T) {
	ctx := context.Background()
	f := newRestoreFixture(t)
	leaked, kept := f.token(f.zion), f.token(f.robot)
	claimed, reviewed := f.create("Claimed"), f.create("Reviewed")
	f.claim(f.robot, claimed)
	f.claim(f.helper, reviewed)
	if _, err := f.tickets.Move(ctx, actorOf(f.helper), reviewed.Ref, string(ticket.Review), nil); err != nil {
		t.Fatal(err)
	}
	b, err := f.deps.Backups.Take(ctx, backup.KindManual)
	if err != nil {
		t.Fatal(err)
	}
	lost := f.create("Lost")
	if err := f.deps.Tokens.Revoke(ctx, leaked.ID, f.zion.AccountID); err != nil {
		t.Fatal(err)
	}
	if err := f.accounts.Disable(ctx, f.helper.AccountID, write.Meta{ActorID: f.zion.AccountID}, "gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, f.dir, b.Path, "test"); !errors.Is(err, ErrRunning) {
		t.Fatalf("restore while running = %v, want ErrRunning", err)
	}
	f.stop()

	before := time.Now().Add(-time.Second)
	restored, err := Restore(ctx, f.dir, filepath.Base(b.Path), "test")
	if err != nil || restored.Epoch != 2 || restored.Backup != b.Path || restored.At.Before(before) {
		t.Fatalf("Restore = %+v, %v", restored, err)
	}

	f.start()
	if out := f.run.stdout.String(); strings.Count(out, "Instance restored at ") != 1 {
		t.Errorf("first start printed %q, want the restore once", out)
	}
	if got := f.show(claimed.Ref); got.Column != ticket.Ready || got.Claim != nil || !got.Attention {
		t.Errorf("claimed ticket = column %s, claim %+v, attention %v", got.Column, got.Claim, got.Attention)
	}
	if got := f.show(reviewed.Ref); got.Column != ticket.Review || got.Claim == nil || got.Claim.Holder != "helper" {
		t.Errorf("ticket in review = column %s, claim %+v", got.Column, got.Claim)
	}
	if _, err := f.tickets.Show(ctx, f.zion.AccountID, lost.Ref); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("the ticket made after the backup = %v, want not found", err)
	}
	if got := f.create("Next"); got.Number <= store.HighWaterBlock {
		t.Errorf("the next number is %d, want one above the high-water mark %d", got.Number, store.HighWaterBlock)
	}
	if err := f.tokenError(leaked); err == nil {
		t.Error("the revoked token works again")
	}
	if err := f.tokenError(kept); err != nil {
		t.Errorf("the other token = %v", err)
	}
	if a, err := f.accounts.Get(ctx, f.helper.AccountID); err != nil || !a.Disabled() || a.DisabledReason != "gone" {
		t.Errorf("the disabled account = %+v, %v", a, err)
	}
	waitFor(t, "the first tick after the restore", func() bool {
		var saved int64
		if err := f.deps.Store.Task.Reader.QueryRow(`SELECT clock_saved_at FROM instance`).Scan(&saved); err != nil {
			t.Fatal(err)
		}
		return saved > restored.At.UnixMilli()
	})
	f.stop()
	f.start()
	if out := f.run.stdout.String(); strings.Contains(out, "restored") {
		t.Errorf("second start printed %q", out)
	}
}

func TestEveryStartCompletesHalfDoneSecurityChanges(t *testing.T) {
	ctx := context.Background()
	f := newRestoreFixture(t)
	issued := f.token(f.zion)
	err := f.deps.Store.SecurityWrite(ctx, func(sec *store.Security) error {
		at := time.Now()
		return errors.Join(sec.RecordRevoked(ctx, store.CredentialToken, token.Hash(issued.Token), at),
			sec.RecordAccountState(ctx, "robot", store.AccountDisabled, "half done", at))
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.tokenError(issued); err != nil {
		t.Fatalf("the token before the restart = %v", err)
	}
	f.stop()
	f.start()
	if err := f.tokenError(issued); err == nil {
		t.Error("the start did not revoke the token")
	}
	if a, err := f.accounts.Get(ctx, f.robot.AccountID); err != nil || !a.Disabled() {
		t.Errorf("account = %+v, %v, want disabled", a, err)
	}
}

func TestOneProcessRunsADataFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := Run(context.Background(), Config{DataDir: dir, Port: portPtr(0), Logger: quietLogger()}); !errors.Is(err, ErrRunning) {
		t.Errorf("a second Run = %v, want ErrRunning", err)
	}
	getHealthz(t, r.running.Port)
	if f, _, err := ReadFile(dir); err != nil || f.Listen.Port != r.running.Port {
		t.Errorf("the refused start left port %d (%v) in instance.json, want %d", f.Listen.Port, err, r.running.Port)
	}
}

func TestRestoreNeedsAnExistingDataFolder(t *testing.T) {
	if _, err := Restore(context.Background(), " ", "b", "test"); !errors.Is(err, ErrNoDataDir) {
		t.Errorf("no folder: %v", err)
	}
	if _, err := Restore(context.Background(), filepath.Join(t.TempDir(), "missing"), "b", "test"); err == nil {
		t.Error("a missing folder was accepted")
	}
}
