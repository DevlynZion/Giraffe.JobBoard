package claim

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	claudeID = 1
	codexID  = 2
)

func (f *fixture) catalogue() {
	f.t.Helper()
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (?, 'claude', 'Claude', 'custom', 1), (?, 'codex', 'Codex', 'custom', 1)`, claudeID, codexID)
}

func (f *fixture) ready(title string, priority ticket.Priority) ticket.Ticket {
	f.t.Helper()
	return f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "GJ", ticket.Fields{Title: title, Column: string(ticket.Ready), Priority: string(priority)}))
}

func (f *fixture) returned(tk ticket.Ticket, author auth.Principal) {
	f.t.Helper()
	f.exec(`UPDATE claim SET agent_session_id = NULL, last_seen_itime = 10, last_seen_at = 10, claimed_at = 9 WHERE ticket_id = ? AND account_id = ?`, tk.ID, author.AccountID)
}

func (f *fixture) claimNext(p auth.Principal, filter NextFilter, opts Options) (Claimed, error) {
	return f.svc.ClaimNext(context.Background(), f.actor(p), " gj ", filter, opts)
}

func (f *fixture) mustClaimNext(p auth.Principal, filter NextFilter, opts Options) Claimed {
	f.t.Helper()
	c, err := f.claimNext(p, filter, opts)
	if err != nil {
		f.t.Fatalf("ClaimNext by %s: %v", p.Name, err)
	}
	return c
}

func (f *fixture) wantNext(p auth.Principal, filter NextFilter, n int, want ...string) {
	f.t.Helper()
	rows, err := f.svc.Next(context.Background(), p, "gj", filter, n)
	if err != nil {
		f.t.Fatalf("Next for %s: %v", p.Name, err)
	}
	got := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row.Title)
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("next for %s = %q, want %q", p.Name, got, want)
	}
}

func (f *fixture) wantOrder(p auth.Principal, filter NextFilter, want ...string) {
	f.t.Helper()
	f.setting("max_active_claims_per_agent", "100")
	f.wantNext(p, filter, 100, want...)
	for _, title := range want {
		if got := f.mustClaimNext(p, filter, Options{}).Ticket.Title; got != title {
			f.t.Fatalf("claim-next gave %q, want %q", got, title)
		}
	}
	_, err := f.claimNext(p, filter, Options{})
	wantCode(f.t, err, contract.NoWork)
}

func TestClaimNextFollowsPriorityThenRankThenAge(t *testing.T) {
	f := newFixture(t)
	f.ready("Low", ticket.Low)
	second, first := f.ready("Dragged down", ticket.High), f.ready("Dragged up", ticket.High)
	older, newer := f.ready("Older", ticket.Medium), f.ready("Newer", ticket.Medium)
	f.ready("Urgent", ticket.Urgent)
	f.exec(`UPDATE ticket SET "rank" = 'b' WHERE id = ?`, second.ID)
	f.exec(`UPDATE ticket SET "rank" = 'a' WHERE id = ?`, first.ID)
	f.exec(`UPDATE ticket SET "rank" = 'c', created_at = 200 WHERE id = ?`, newer.ID)
	f.exec(`UPDATE ticket SET "rank" = 'c', created_at = 100 WHERE id = ?`, older.ID)
	f.wantOrder(f.robot, NextFilter{}, "Urgent", "Dragged up", "Dragged down", "Older", "Newer", "Low")
}

func TestClaimNextClaimsLikeANamedClaim(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	started := start.Add(-time.Hour)
	c := f.mustClaimNext(f.robot, NextFilter{}, Options{Branch: " feat/work ", ProcessID: 42, ProcessStartedAt: started})
	got := c.Ticket
	if got.ID != tk.ID || got.Column != ticket.InProgress || got.Branch != "feat/work" || got.BaseBranch != "main" || got.Claim == nil || got.Claim.Holder != "robot" {
		t.Errorf("ticket = %+v", got)
	}
	if c.SessionID == "" || c.HeartbeatInterval != 5*time.Minute || len(c.Warnings) != 0 {
		t.Errorf("session %q, interval %v, warnings %v", c.SessionID, c.HeartbeatInterval, c.Warnings)
	}
	if n := f.count(`SELECT COUNT(*) FROM claim c JOIN agent_session s ON s.id = c.agent_session_id
		WHERE c.ticket_id = ? AND s.public_id = ? AND s.process_id = 42 AND s.process_started_at = ? AND c.last_seen_itime = 5000`, tk.ID, c.SessionID, started.UnixMilli()); n != 1 {
		t.Error("the claim has no session with the agent process")
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'claim.acquire' AND ticket_id = ?`, tk.ID); n != 1 {
		t.Errorf("claim.acquire entries = %d, want 1", n)
	}
}

func TestClaimNextWarnsAboutAnotherBranch(t *testing.T) {
	f := newFixture(t)
	tk := f.create(ticket.Ready, "Work")
	f.exec(`UPDATE ticket SET branch = 'feat/old' WHERE id = ?`, tk.ID)
	c := f.mustClaimNext(f.robot, NextFilter{}, Options{Branch: "feat/new"})
	if c.Ticket.Branch != "feat/old" || !slices.Equal(c.Warnings, []string{WarningBranchMismatch}) {
		t.Errorf("branch %q, warnings %v", c.Ticket.Branch, c.Warnings)
	}
}

func TestTicketsForAnotherAgentComeLastOrNever(t *testing.T) {
	for _, c := range []struct {
		name     string
		product  any
		onlyMine bool
		want     []string
	}{
		{"claude", claudeID, false, []string{"Any", "Claude", "Codex"}},
		{"claude only", claudeID, true, []string{"Any", "Claude"}},
		{"codex", codexID, false, []string{"Codex", "Any", "Claude"}},
		{"unknown agent", nil, false, []string{"Any", "Codex", "Claude"}},
		{"unknown agent only", nil, true, []string{"Any"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.catalogue()
			f.exec(`UPDATE account SET agent_product_id = ? WHERE id = ?`, c.product, f.robot.AccountID)
			f.exec(`UPDATE ticket SET ai_product_id = ? WHERE id = ?`, codexID, f.ready("Codex", ticket.Urgent).ID)
			f.ready("Any", ticket.High)
			f.exec(`UPDATE ticket SET ai_product_id = ? WHERE id = ?`, claudeID, f.ready("Claude", ticket.Low).ID)
			f.wantOrder(f.robot, NextFilter{OnlyMine: c.onlyMine}, c.want...)
		})
	}
}

func TestTheEpicFilter(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, ?, 1, 'Epic', 1, 1)`, f.board)
	f.ready("Outside", ticket.Urgent)
	f.exec(`UPDATE ticket SET epic_id = 8 WHERE id = ?`, f.ready("Inside", ticket.Low).ID)
	f.wantOrder(f.robot, NextFilter{Epic: " gj-e1 "}, "Inside")
	for _, epic := range []string{"GJ-E2", "XY-E1", "one"} {
		_, err := f.claimNext(f.robot, NextFilter{Epic: epic}, Options{})
		if d := wantCode(t, err, contract.InvalidInput); d.Field != ticket.FieldEpic {
			t.Errorf("epic %q: field = %q", epic, d.Field)
		}
		_, err = f.svc.Next(context.Background(), f.robot, "GJ", NextFilter{Epic: epic}, 0)
		wantCode(t, err, contract.InvalidInput)
	}
}

func TestTicketsThatCannotBeClaimedAreNeverOffered(t *testing.T) {
	f := newFixture(t)
	blocker := f.create(ticket.Backlog, "Blocker")
	blocked := f.ready("Blocked", ticket.Urgent)
	f.must(f.tickets.AddDependency(context.Background(), f.actor(f.alice), blocked.Ref, blocker.Ref))
	f.mustClaim(f.other, f.ready("Claimed", ticket.Urgent), Options{})
	f.must(f.tickets.Close(context.Background(), f.actor(f.alice), f.ready("Closed", ticket.Urgent).Ref, ticket.Closing{}))
	f.create(ticket.Review, "In review")
	f.create(ticket.Done, "Done")
	f.addBoard("XY", f.alice, f.robot)
	f.must(f.tickets.Create(context.Background(), f.actor(f.alice), "XY", ticket.Fields{Title: "Elsewhere", Column: "ready"}))
	odd := f.ready("Ready with a claim", ticket.Urgent)
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, ?, ?, 'claim', 3, 5)`, odd.ID, f.board, f.bob.AccountID)
	f.wantNext(f.robot, NextFilter{}, 0)
	_, err := f.claimNext(f.robot, NextFilter{}, Options{})
	if d := wantCode(t, err, contract.NoWork); !strings.Contains(d.Reason, "GJ") {
		t.Errorf("reason = %q", d.Reason)
	}
	f.move(f.alice, blocker, ticket.Done)
	f.wantOrder(f.robot, NextFilter{}, "Blocked")
}

func TestFlaggedTicketsNeedTheTakeoverSetting(t *testing.T) {
	f := newFixture(t)
	f.exec(`UPDATE ticket SET attention = 1, attention_reason = 'went stale' WHERE id = ?`, f.create(ticket.Ready, "Stale").ID)
	f.wantNext(f.robot, NextFilter{}, 0, "Stale")
	f.setting("allow_agent_stale_takeover", "false")
	f.wantNext(f.robot, NextFilter{}, 0)
	_, err := f.claimNext(f.robot, NextFilter{}, Options{})
	wantCode(t, err, contract.NoWork)
	f.wantNext(f.alice, NextFilter{}, 0, "Stale")
	if c := f.mustClaimNext(f.alice, NextFilter{}, Options{}); c.Ticket.Attention || c.SessionID != "" {
		t.Errorf("claimed = %+v", c)
	}
}

func TestReturnedWorkComesFirstAndAboveTheLimit(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, ?, 1, 'Epic', 1, 1)`, f.board)
	back := f.create(ticket.Ready, "Sent back")
	f.mustClaim(f.robot, back, Options{})
	f.returned(back, f.robot)
	before := f.show(back)
	f.ready("Urgent", ticket.Urgent)
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, ?, ?, 'claim', 3, 5)`, f.create(ticket.Backlog, "Another claim").ID, f.board, f.robot.AccountID)

	f.wantNext(f.robot, NextFilter{}, 0, "Sent back", "Urgent")
	f.wantNext(f.robot, NextFilter{}, 1, "Sent back")
	f.wantNext(f.other, NextFilter{}, 0, "Urgent")
	c := f.mustClaimNext(f.robot, NextFilter{Epic: "GJ-E1"}, Options{Branch: "feat/back", ProcessID: 7, ProcessStartedAt: start})
	if c.Ticket.ID != back.ID || c.Ticket.Column != ticket.InProgress || c.Ticket.Rank != before.Rank || c.Ticket.Branch != "feat/back" || c.SessionID == "" || c.HeartbeatInterval == 0 {
		t.Errorf("claimed = %+v", c)
	}
	if n := f.count(`SELECT COUNT(*) FROM claim c JOIN agent_session s ON s.id = c.agent_session_id
		WHERE c.ticket_id = ? AND s.public_id = ? AND s.ended_at IS NULL AND s.process_id = 7 AND c.last_seen_itime = 5000 AND c.last_seen_at = ? AND c.claimed_at = 9`, back.ID, c.SessionID, start.UnixMilli()); n != 1 {
		t.Error("the returned claim did not get the new session")
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'claim.resume' AND ticket_id = ? AND actor_id = ?`, back.ID, f.robot.AccountID); n != 1 {
		t.Errorf("claim.resume entries = %d, want 1", n)
	}
	if event := f.lastEvent("claim", back); event["claim"].(map[string]any)["holder"] != "robot" {
		t.Errorf("claim event = %v", event)
	}
	_, err := f.claimNext(f.robot, NextFilter{}, Options{})
	wantCode(t, err, contract.ClaimLimit)
	if got := f.mustClaimNext(f.other, NextFilter{}, Options{}).Ticket.Title; got != "Urgent" {
		t.Errorf("the other agent got %q", got)
	}
}

func TestReturnedWorkKeepsItsBranchAndWarns(t *testing.T) {
	f := newFixture(t)
	back := f.create(ticket.Ready, "Sent back")
	claimed := f.mustClaim(f.robot, back, Options{Branch: "feat/old"})
	f.returned(back, f.robot)
	c := f.mustClaimNext(f.robot, NextFilter{}, Options{Branch: "feat/new"})
	if c.Ticket.Branch != "feat/old" || c.Ticket.Revision != claimed.Ticket.Revision || !slices.Equal(c.Warnings, []string{WarningBranchMismatch}) {
		t.Errorf("claimed = %+v", c)
	}
}

func TestAHumansOwnClaimIsNotReturnedWork(t *testing.T) {
	f := newFixture(t)
	f.mustClaim(f.alice, f.create(ticket.Ready, "Mine"), Options{})
	_, err := f.claimNext(f.alice, NextFilter{}, Options{})
	wantCode(t, err, contract.NoWork)
	f.create(ticket.Ready, "New")
	f.wantOrder(f.alice, NextFilter{}, "New")
}

func TestARetriedClaimNextReturnsTheSameTicket(t *testing.T) {
	f := newFixture(t)
	f.setting("max_active_claims_per_agent", "5")
	f.create(ticket.Ready, "One")
	f.create(ticket.Ready, "Two")
	a := f.actor(f.robot)
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.RequestHash("POST", "/claim-next", nil)
	first, err := f.svc.ClaimNext(context.Background(), a, "GJ", NextFilter{}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.ClaimNext(context.Background(), a, "GJ", NextFilter{}, Options{})
	if err != nil || again.SessionID != first.SessionID || again.Ticket.Ref != first.Ticket.Ref {
		t.Errorf("retry = %s %q, %v, want %s %q", again.Ticket.Ref, again.SessionID, err, first.Ticket.Ref, first.SessionID)
	}
}

func TestNextReservesNothingAndIsBounded(t *testing.T) {
	f := newFixture(t)
	titles := []string{"1", "2", "3", "4", "5", "6", "7"}
	for _, title := range titles {
		f.create(ticket.Ready, title)
	}
	writes := f.count(`SELECT COUNT(*) FROM activity`)
	f.wantNext(f.robot, NextFilter{}, 0, titles[:5]...)
	f.wantNext(f.robot, NextFilter{}, 0, titles[:5]...)
	f.wantNext(f.robot, NextFilter{}, 6, titles[:6]...)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('next_preview_size', '2', 1)`)
	f.wantNext(f.robot, NextFilter{}, 0, titles[:2]...)
	if f.count(`SELECT COUNT(*) FROM claim`) != 0 || f.count(`SELECT COUNT(*) FROM activity`) != writes {
		t.Error("the preview wrote something")
	}
	for _, n := range []int{-1, ticket.MaxPageLimit + 1} {
		_, err := f.svc.Next(context.Background(), f.robot, "GJ", NextFilter{}, n)
		wantCode(t, err, contract.InvalidInput)
	}
}

func TestClaimNextRefusesOutsidersAndBadOptions(t *testing.T) {
	f := newFixture(t)
	f.create(ticket.Ready, "Work")
	outsider := f.principal("outsider", auth.KindAgent)
	for _, c := range []struct {
		p    auth.Principal
		opts Options
		code contract.Code
	}{
		{outsider, Options{}, contract.NotFound},
		{auth.Principal{}, Options{}, contract.IdentityNotResolved},
		{f.robot, Options{Branch: "bad..branch"}, contract.InvalidInput},
		{f.robot, Options{ProcessID: 7}, contract.InvalidInput},
	} {
		_, err := f.claimNext(c.p, NextFilter{}, c.opts)
		wantCode(t, err, c.code)
	}
	for _, p := range []auth.Principal{outsider, {}} {
		if _, err := f.svc.Next(context.Background(), p, "GJ", NextFilter{}, 0); err == nil {
			t.Errorf("a preview for %q succeeded", p.Name)
		}
	}
}

func (f *fixture) agents(n int) []auth.Principal {
	f.t.Helper()
	out := make([]auth.Principal, n)
	for i := range out {
		out[i] = f.principal(fmt.Sprintf("agent%d", i), auth.KindAgent)
		f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?, ?, 1)`, f.board, out[i].AccountID)
	}
	return out
}

func (f *fixture) claimAll(agents []auth.Principal, after func(i int) time.Duration) ([]Claimed, []error, []time.Duration) {
	claims, failures, took := make([]Claimed, len(agents)), make([]error, len(agents)), make([]time.Duration, len(agents))
	gate := make(chan struct{})
	var done sync.WaitGroup
	for i, p := range agents {
		done.Add(1)
		go func() {
			defer done.Done()
			<-gate
			time.Sleep(after(i))
			began := time.Now()
			claims[i], failures[i] = f.claimNext(p, NextFilter{}, Options{})
			took[i] = time.Since(began)
		}()
	}
	close(gate)
	done.Wait()
	return claims, failures, took
}

func atOnce(int) time.Duration {
	return 0
}

func TestConcurrentCallersGetDistinctTickets(t *testing.T) {
	f := newFixture(t)
	for i := range 10 {
		f.create(ticket.Ready, fmt.Sprintf("Ticket %d", i))
	}
	claims, failures, _ := f.claimAll(f.agents(50), atOnce)
	won := map[string]bool{}
	none := 0
	for i, err := range failures {
		if err != nil {
			wantCode(t, err, contract.NoWork)
			none++
			continue
		}
		if won[claims[i].Ticket.Ref] {
			t.Errorf("%s was given out twice", claims[i].Ticket.Ref)
		}
		won[claims[i].Ticket.Ref] = true
	}
	if len(won) != 10 || none != 40 {
		t.Errorf("%d distinct winners and %d no_work, want 10 and 40", len(won), none)
	}
}

func BenchmarkClaimNextWith500Agents(b *testing.B) {
	const board, total = 2000, 500
	arrivals := make([]time.Duration, total)
	state := uint64(1)
	for i := range arrivals {
		state = state*6364136223846793005 + 1442695040888963407
		arrivals[i] = time.Duration(state>>30) % (20 * time.Second)
	}
	for _, c := range []struct {
		name  string
		after func(int) time.Duration
	}{
		{"spread over 20s", func(i int) time.Duration { return arrivals[i] }},
		{"all at once", atOnce},
	} {
		b.Run(c.name, func(b *testing.B) {
			f := newFixture(b)
			for i := range board {
				f.exec(`INSERT INTO ticket (board_id, number, title, stage, priority, "rank", created_at, updated_at) VALUES (?, ?, 'Work', 'ready', ?, ?, 1, 1)`,
					f.board, i+1, i%4, fmt.Sprintf("m%06d", i+1))
			}
			agents := f.agents(total)
			var took []time.Duration
			b.ResetTimer()
			for range b.N {
				b.StopTimer()
				f.exec(`DELETE FROM claim`)
				f.exec(`UPDATE ticket SET stage = 'ready'`)
				b.StartTimer()
				_, failures, each := f.claimAll(agents, c.after)
				for _, err := range failures {
					if err != nil {
						b.Fatal(err)
					}
				}
				took = append(took, each...)
			}
			slices.Sort(took)
			b.ReportMetric(float64(took[len(took)/2].Microseconds())/1000, "p50-ms")
			b.ReportMetric(float64(took[len(took)*99/100].Microseconds())/1000, "p99-ms")
		})
	}
}
