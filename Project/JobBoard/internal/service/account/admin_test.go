package account

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newAdminFixture(t *testing.T) (*idleFixture, *Admin) {
	t.Helper()
	f := newIdleFixture(t)
	return f, NewAdmin(f.st, f.idle.pipeline, f.stepUps)
}

func (f *idleFixture) admin(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID, SourceIP: "127.0.0.1"}
}

func (f *idleFixture) described(id string) string {
	f.t.Helper()
	pending, err := f.stepUps.Get(context.Background(), f.alice.AccountID, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return pending.Description
}

func TestAdminDisablesAndEnablesWithStepUp(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	ticket := f.ticket(Account{ID: f.robot.AccountID})
	worktree := f.issue(f.robot, "")

	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "robot", " worktree is gone ")
	id := f.approve(err)
	if got := f.described(id); got != "Disable robot (agent). Its tokens stop working at once and its tickets lose the assignment; its history is kept. Reason: worktree is gone" {
		t.Errorf("description = %q", got)
	}
	f.wantDisabled(f.robot.AccountID, false)
	_, err = svc.Disable(ctx, f.admin(f.alice, id), "robot", "another reason")
	wantCode(t, err, contract.StepUpRequired, "different parameters")
	got, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", "worktree is gone")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Disabled() || got.DisabledByName != "alice" || got.DisabledReason != "worktree is gone" || f.works(worktree.Token) {
		t.Errorf("disabled = %+v", got)
	}
	if n := queryInt(t, f.st, `SELECT count(*) FROM ticket WHERE id = ? AND assignee_id IS NULL`, ticket); n != 1 {
		t.Error("the ticket kept its assignee")
	}
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "robot", "")
	wantCode(t, err, contract.Conflict, "already disabled")

	_, err = svc.Enable(ctx, f.admin(f.alice, ""), "robot")
	id = f.approve(err)
	if got := f.described(id); !strings.HasPrefix(got, "Enable robot (agent) again.") {
		t.Errorf("description = %q", got)
	}
	got, err = svc.Enable(ctx, f.admin(f.alice, id), "robot")
	if err != nil {
		t.Fatal(err)
	}
	if got.Disabled() || got.DisabledByName != "" || !f.works(worktree.Token) {
		t.Errorf("enabled = %+v", got)
	}
	_, err = svc.Enable(ctx, f.admin(f.alice, ""), "robot")
	wantCode(t, err, contract.Conflict, "already active")

	for event, state := range map[string]string{EventDisable: `"reason":"worktree is gone"`, EventEnable: `"by":"alice"`} {
		evs := f.events(event)
		if len(evs) != 1 || evs[0].AccountName != "robot" || evs[0].SourceIP != "127.0.0.1" || evs[0].Interface != "api" || !strings.Contains(string(evs[0].Details), state) {
			t.Errorf("%s = %+v", event, evs)
		}
	}
}

func TestAdminKeepsTheLastActiveHuman(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "bob", "")
	bob := f.approve(err)
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "alice", "")
	alice := f.approve(err)
	if _, err := svc.Disable(ctx, f.admin(f.alice, bob), "bob", ""); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Disable(ctx, f.admin(f.alice, alice), "alice", "")
	wantCode(t, err, contract.Forbidden, "last active human")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "alice", "")
	wantCode(t, err, contract.Forbidden, "last active human")
	f.wantDisabled(f.alice.AccountID, false)
	if n := len(f.events(EventDisable)); n != 1 {
		t.Errorf("security events = %d, want only bob's", n)
	}
}

func TestAdminRefusals(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	noAdmin := f.alice
	noAdmin.Scope = auth.ScopeNoAdmin
	for name, p := range map[string]auth.Principal{"agent": f.robot, "token without administrative scope": noAdmin} {
		_, err := svc.List(ctx, p, false, ticket.Page{})
		wantCode(t, err, contract.Forbidden, "")
		_, err = svc.Disable(ctx, f.admin(p, ""), "bob", "")
		wantCode(t, err, contract.Forbidden, "")
		_, err = svc.Enable(ctx, f.admin(p, ""), "bob")
		if contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s enables: %v", name, err)
		}
	}
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "nobody", "")
	wantCode(t, err, contract.NotFound, "no such account")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "bob", "two\nlines")
	wantCode(t, err, contract.InvalidInput, "one line")
	_, err = svc.Disable(ctx, f.admin(f.alice, ""), "bob", strings.Repeat("x", MaxReasonRunes+1))
	wantCode(t, err, contract.TooLarge, "at most 200")
	if n := queryInt(t, f.st, `SELECT count(*) FROM step_up`); n != 0 {
		t.Errorf("refused calls asked for %d step-ups", n)
	}
}

func TestAFailedDisableLeavesNoSecurityEvent(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	_, err := svc.Disable(ctx, f.admin(f.alice, ""), "robot", "")
	id := f.approve(err)
	exec(t, f.st, `CREATE TRIGGER refuse BEFORE UPDATE OF state ON account BEGIN SELECT RAISE(ABORT, 'down'); END`)
	if _, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", ""); err == nil {
		t.Fatal("the failure was hidden")
	}
	if n := len(f.events(EventDisable)); n != 0 {
		t.Errorf("security events = %d", n)
	}
	exec(t, f.st, `DROP TRIGGER refuse`)
	if _, err := svc.Disable(ctx, f.admin(f.alice, id), "robot", ""); err != nil {
		t.Errorf("the step-up was used up by the failure: %v", err)
	}
}

func TestAdminList(t *testing.T) {
	f, svc := newAdminFixture(t)
	ctx := context.Background()
	if err := f.accounts.Disable(ctx, f.robot.AccountID, humanMeta(f.bob.AccountID), "gone"); err != nil {
		t.Fatal(err)
	}
	auto := agent(t, f.accounts, "claude@old")
	if err := f.accounts.Disable(ctx, auto.ID, write.Meta{}, "unused for 14 days"); err != nil {
		t.Fatal(err)
	}
	summary := func(includeDisabled bool) string {
		t.Helper()
		listed, err := svc.List(ctx, f.alice, includeDisabled, ticket.Page{})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range listed.Accounts {
			text := a.Label()
			if a.State == store.AccountDisabled {
				text += " disabled by " + a.DisabledByName + ": " + a.DisabledReason
			}
			out = append(out, text)
		}
		return strings.Join(out, "; ")
	}
	if got := summary(false); got != "alice (human); bob (human)" {
		t.Errorf("active = %s", got)
	}
	if got := summary(true); got != "alice (human); bob (human); claude@old (agent) disabled by : unused for 14 days; robot (agent) disabled by bob: gone" {
		t.Errorf("all = %s", got)
	}
}

func (f *idleFixture) disable(id, by int64) {
	f.t.Helper()
	if err := f.accounts.Disable(context.Background(), id, humanMeta(by), "gone"); err != nil {
		f.t.Fatal(err)
	}
}

func (f *idleFixture) pages(svc *Admin, includeDisabled bool, limit int, between func(page int)) [][]Listed {
	f.t.Helper()
	var pages [][]Listed
	page := ticket.Page{Limit: limit}
	for range 20 {
		got, err := svc.List(context.Background(), f.alice, includeDisabled, page)
		if err != nil {
			f.t.Fatal(err)
		}
		pages = append(pages, got.Accounts)
		if got.NextCursor == "" {
			return pages
		}
		page.Cursor = got.NextCursor
		between(len(pages))
	}
	f.t.Fatal("the pages do not end")
	return nil
}

func pagedNames(pages [][]Listed) string {
	var texts []string
	for _, page := range pages {
		var onPage []string
		for _, a := range page {
			onPage = append(onPage, a.Name)
		}
		texts = append(texts, strings.Join(onPage, " "))
	}
	return strings.Join(texts, " | ")
}

func TestAdminListPages(t *testing.T) {
	f, svc := newAdminFixture(t)
	for _, name := range []string{"dora", "carl", "erin"} {
		human(t, f.accounts, name)
	}
	f.disable(f.robot.AccountID, f.alice.AccountID)
	f.disable(f.bob.AccountID, f.alice.AccountID)
	for _, c := range []struct {
		includeDisabled bool
		limit           int
		want            string
	}{
		{true, 2, "alice bob | carl dora | erin robot"},
		{true, 4, "alice bob carl dora | erin robot"},
		{true, 6, "alice bob carl dora erin robot"},
		{false, 1, "alice | carl | dora | erin"},
		{false, 3, "alice carl dora | erin"},
	} {
		if got := pagedNames(f.pages(svc, c.includeDisabled, c.limit, func(int) {})); got != c.want {
			t.Errorf("disabled %t, limit %d: %s, want %s", c.includeDisabled, c.limit, got, c.want)
		}
	}
}

func TestAdminListKeepsItsPlaceWhileAccountsChange(t *testing.T) {
	for includeDisabled, want := range map[bool]string{false: "alice bob | carl dora | robot", true: "alice bob | carl dora | erin robot"} {
		f, svc := newAdminFixture(t)
		human(t, f.accounts, "dora")
		erin := human(t, f.accounts, "erin")
		got := pagedNames(f.pages(svc, includeDisabled, 2, func(page int) {
			if page == 1 {
				f.disable(f.bob.AccountID, f.alice.AccountID)
				f.disable(erin.ID, f.alice.AccountID)
				human(t, f.accounts, "adam")
				human(t, f.accounts, "carl")
			}
		}))
		if got != want {
			t.Errorf("disabled %t: %s, want %s", includeDisabled, got, want)
		}
	}
}

func TestAdminListNamesWhoDisabledAcrossPages(t *testing.T) {
	f, svc := newAdminFixture(t)
	zoe := human(t, f.accounts, "zoe")
	f.disable(f.bob.AccountID, zoe.ID)
	f.disable(f.robot.AccountID, zoe.ID)
	f.disable(zoe.ID, f.alice.AccountID)
	var got []string
	for _, page := range f.pages(svc, true, 1, func(int) {}) {
		got = append(got, page[0].Name+":"+page[0].DisabledByName)
	}
	if want := []string{"alice:", "bob:zoe", "robot:zoe", "zoe:alice"}; !slices.Equal(got, want) {
		t.Errorf("disabled by = %v, want %v", got, want)
	}
}

func TestAdminListLimits(t *testing.T) {
	f, svc := newAdminFixture(t)
	for i := range ticket.MaxPageLimit {
		exec(t, f.st, `INSERT INTO account (name, name_skeleton, kind, created_at) VALUES (?1, ?1, 'agent', 1)`, fmt.Sprintf("bot-%03d", i))
	}
	for limit, want := range map[int]int{0: ticket.DefaultPageLimit, ticket.MaxPageLimit: ticket.MaxPageLimit} {
		got, err := svc.List(context.Background(), f.alice, false, ticket.Page{Limit: limit})
		if err != nil || len(got.Accounts) != want || got.NextCursor == "" {
			t.Errorf("limit %d: %d accounts, next %q, %v, want %d and a cursor", limit, len(got.Accounts), got.NextCursor, err, want)
		}
	}
}

func TestAdminListRefusesABadPage(t *testing.T) {
	f, svc := newAdminFixture(t)
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	for _, c := range []struct {
		field string
		page  ticket.Page
	}{
		{ticket.FieldLimit, ticket.Page{Limit: -1}},
		{ticket.FieldLimit, ticket.Page{Limit: ticket.MaxPageLimit + 1}},
		{ticket.FieldCursor, ticket.Page{Cursor: "!"}},
		{ticket.FieldCursor, ticket.Page{Cursor: encode("two words")}},
		{ticket.FieldCursor, ticket.Page{Cursor: encode("bob") + "\n"}},
	} {
		_, err := svc.List(context.Background(), f.alice, true, c.page)
		if d, _ := errs.DetailsOf(err); contract.CodeOf(err) != contract.InvalidInput || d.Field != c.field {
			t.Errorf("%+v: %v, want invalid_input for %s", c.page, err, c.field)
		}
	}
}
