package ticket

import (
	"context"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func str(s string) *string {
	return &s
}

func (f *fixture) edit(p auth.Principal, tk Ticket, patch Patch, revision int64) (Ticket, error) {
	f.t.Helper()
	return f.svc.Edit(context.Background(), f.actor(p), tk.Ref, patch, revision)
}

func (f *fixture) mustEdit(p auth.Principal, tk Ticket, patch Patch, revision int64) Ticket {
	f.t.Helper()
	got, err := f.edit(p, tk, patch, revision)
	if err != nil {
		f.t.Fatalf("Edit(%s) as %s: %v", tk.Ref, p.Name, err)
	}
	return got
}

func (f *fixture) claim(tk Ticket, p auth.Principal, kind string) {
	f.t.Helper()
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) VALUES (?, ?, ?, ?, 1, 5)`, tk.ID, f.board, p.AccountID, kind)
}

func (f *fixture) catalogue() {
	f.t.Helper()
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, state, updated_at) VALUES (1, 'claude', 'Claude', 'builtin', 'current', 1), (2, 'codex', 'ChatGPT/Codex', 'builtin', 'current', 1), (3, 'oldbot', 'Old Bot', 'custom', 'retired', 1)`)
	f.exec(`INSERT INTO ai_model (id, product_id, model_key, display_name, source, state, updated_at) VALUES (1, 1, 'claude-opus-5-5', 'Claude Opus 5.5', 'builtin', 'current', 1), (2, 1, 'claude-old', 'Claude Old', 'builtin', 'current', 1), (3, 2, 'gpt-9', 'GPT-9', 'builtin', 'current', 1)`)
}

func (f *fixture) lastActivity(tk Ticket, action string) (field, oldValue, newValue string) {
	f.t.Helper()
	row := f.st.Task.Reader.QueryRow(`SELECT COALESCE(field, ''), COALESCE(old_value, ''), COALESCE(new_value, '') FROM activity WHERE ticket_id = ? AND action = ? ORDER BY id DESC LIMIT 1`, tk.ID, action)
	if err := row.Scan(&field, &oldValue, &newValue); err != nil {
		f.t.Fatalf("last %s activity of %s: %v", action, tk.Ref, err)
	}
	return field, oldValue, newValue
}

func wantRevisionConflict(t *testing.T, err error, revision int64) {
	t.Helper()
	wantField(t, err, contract.Conflict, "revision")
	if d, _ := errs.DetailsOf(err); d.Revision != revision {
		t.Fatalf("conflict names revision %d, want %d", d.Revision, revision)
	}
}

func TestEditTitleAndDescriptionNeedTheCurrentRevision(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Old title"})
	got := f.mustEdit(f.alice, tk, Patch{Title: str("  New title  ")}, 1)
	if got.Title != "New title" || got.Revision != 2 {
		t.Fatalf("after edit: title %q, revision %d", got.Title, got.Revision)
	}
	_, err := f.edit(f.robot, tk, Patch{Title: str("Stale")}, 1)
	wantRevisionConflict(t, err, 2)
	_, err = f.edit(f.robot, tk, Patch{Description: str("Stale")}, 0)
	wantRevisionConflict(t, err, 2)
	got = f.mustEdit(f.robot, tk, Patch{Description: str("Body")}, 2)
	if got.Description != "Body" || got.Title != "New title" || got.Revision != 3 {
		t.Fatalf("after description edit: %q / %q, revision %d", got.Title, got.Description, got.Revision)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	want := `{"blob":"` + hex.EncodeToString(write.TextHash("Body")) + `"}`
	if field != FieldDescription || oldValue != "" || newValue != want {
		t.Errorf("description activity = %s %s -> %s, want blob %s", field, oldValue, newValue, want)
	}
	if got.UpdatedBy != "robot" {
		t.Errorf("updated by %q, want robot", got.UpdatedBy)
	}
}

func TestEditRecordsOldAndNewTitle(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Before"})
	f.mustEdit(f.alice, tk, Patch{Title: str("After")}, 1)
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if field != FieldTitle || oldValue != `"Before"` || newValue != `"After"` {
		t.Errorf("title activity = %s %s -> %s", field, oldValue, newValue)
	}
	if n := f.count(`SELECT COUNT(*) FROM board_event WHERE board_id = ? AND entity = 'ticket'`, f.board); n != 2 {
		t.Errorf("ticket board events = %d, want 2", n)
	}
}

func TestEditPriorityIsLastWriteWins(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.mustEdit(f.alice, tk, Patch{Priority: str("low")}, 0)
	got := f.mustEdit(f.robot, tk, Patch{Priority: str("medium")}, 0)
	if got.Priority != Medium || got.Revision != 3 {
		t.Fatalf("priority %q, revision %d", got.Priority, got.Revision)
	}
	got = f.mustEdit(f.alice, tk, Patch{Priority: str("low")}, 1)
	if got.Priority != Low || got.Revision != 4 {
		t.Fatalf("stale-revision priority edit: priority %q, revision %d", got.Priority, got.Revision)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = ? AND field = 'priority'`, tk.ID, ActionEdit); n != 3 {
		t.Errorf("priority history entries = %d, want 3", n)
	}
	_, err := f.edit(f.alice, tk, Patch{Priority: str("whenever")}, 0)
	wantField(t, err, contract.InvalidInput, "priority")
}

func TestEditRaisingPriorityFollowsThePolicy(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work", Priority: "low"})
	_, err := f.edit(f.robot, tk, Patch{Priority: str("high")}, 0)
	wantCode(t, err, contract.Forbidden)
	f.mustEdit(f.robot, tk, Patch{Priority: str("medium")}, 0)
	f.mustEdit(f.triage, tk, Patch{Priority: str("high")}, 0)
	f.mustEdit(f.alice, tk, Patch{Priority: str("urgent")}, 0)
	f.mustEdit(f.robot, tk, Patch{Priority: str("high")}, 0)
	_, err = f.edit(f.robot, tk, Patch{Priority: str("urgent")}, 0)
	wantCode(t, err, contract.Forbidden)
	f.setting("policy_agents_raise_priority", "true")
	if got := f.mustEdit(f.robot, tk, Patch{Priority: str("urgent")}, 0); got.Priority != Urgent {
		t.Errorf("priority %q, want urgent", got.Priority)
	}
}

func TestEditAssignee(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	got := f.mustEdit(f.robot, tk, Patch{Assignee: str("robot")}, 0)
	if got.Assignee != "robot" {
		t.Fatalf("assignee %q, want robot", got.Assignee)
	}
	_, err := f.edit(f.alice, tk, Patch{Assignee: str("nobody")}, 0)
	wantField(t, err, contract.InvalidInput, "assignee")
	_, err = f.edit(f.alice, tk, Patch{Assignee: str("stranger")}, 0)
	wantField(t, err, contract.InvalidInput, "assignee")
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = ?`, f.triage.AccountID)
	_, err = f.edit(f.alice, tk, Patch{Assignee: str("sorter")}, 0)
	wantField(t, err, contract.InvalidInput, "assignee")
	got = f.mustEdit(f.alice, tk, Patch{Assignee: str("")}, 0)
	if got.Assignee != "" {
		t.Fatalf("assignee %q after clearing", got.Assignee)
	}
	if _, oldValue, newValue := f.lastActivity(tk, ActionEdit); oldValue != `"robot"` || newValue != "" {
		t.Errorf("unassign activity %s -> %s", oldValue, newValue)
	}
}

func TestEditAIAgentAndModelMustBeCatalogueEntries(t *testing.T) {
	f := newFixture(t)
	f.catalogue()
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	_, err := f.edit(f.alice, tk, Patch{AIAgent: str("hal")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_agent")
	_, err = f.edit(f.alice, tk, Patch{AIModel: str("claude-opus-5-5")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_model")
	_, err = f.edit(f.alice, tk, Patch{AIAgent: str("claude"), AIModel: str("gpt-9")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_model")
	_, err = f.edit(f.alice, tk, Patch{AIAgent: str("oldbot")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_agent")
	got := f.mustEdit(f.alice, tk, Patch{AIAgent: str("claude"), AIModel: str("claude-old")}, 0)
	if got.AIAgent == nil || got.AIAgent.Key != "claude" || got.AIModel == nil || got.AIModel.Key != "claude-old" {
		t.Fatalf("agent %+v, model %+v", got.AIAgent, got.AIModel)
	}
	_, err = f.edit(f.alice, tk, Patch{AIAgent: str("codex")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_model")

	f.exec(`UPDATE ai_model SET state = 'retired' WHERE id = 2`)
	f.exec(`UPDATE ai_product SET state = 'retired' WHERE id = 1`)
	got = f.mustEdit(f.alice, tk, Patch{AIAgent: str("claude"), AIModel: str("claude-old"), Priority: str("low")}, 0)
	if got.AIModel == nil || got.AIModel.Key != "claude-old" || got.Revision != 3 {
		t.Fatalf("retired entries kept unchanged: model %+v, revision %d", got.AIModel, got.Revision)
	}
	f.exec(`UPDATE ai_product SET state = 'current' WHERE id = 1`)
	f.exec(`UPDATE ai_model SET state = 'retired' WHERE id = 1`)
	_, err = f.edit(f.alice, tk, Patch{AIModel: str("claude-opus-5-5")}, 0)
	wantField(t, err, contract.InvalidInput, "ai_model")

	got = f.mustEdit(f.alice, tk, Patch{AIAgent: str("codex"), AIModel: str("gpt-9")}, 0)
	if got.AIAgent.Key != "codex" || got.AIModel.Key != "gpt-9" {
		t.Fatalf("agent %+v, model %+v", got.AIAgent, got.AIModel)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if field != FieldAIModel || oldValue != `"claude-old"` || newValue != `"gpt-9"` {
		t.Errorf("model activity = %s %s -> %s", field, oldValue, newValue)
	}
	got = f.mustEdit(f.alice, tk, Patch{AIAgent: str("")}, 0)
	if got.AIAgent != nil || got.AIModel != nil {
		t.Fatalf("clearing the agent left agent %+v, model %+v", got.AIAgent, got.AIModel)
	}
}

func TestEditBranches(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	_, err := f.edit(f.alice, tk, Patch{Branch: str("feat/a..b")}, 0)
	wantField(t, err, contract.InvalidInput, "branch")
	_, err = f.edit(f.alice, tk, Patch{BaseBranch: str("")}, 0)
	wantField(t, err, contract.InvalidInput, "base_branch")
	_, err = f.edit(f.robot, tk, Patch{Branch: str("feat/gj-1-work")}, 0)
	wantField(t, err, contract.Forbidden, "branch")
	_, err = f.edit(f.robot, tk, Patch{BaseBranch: str("develop")}, 0)
	wantField(t, err, contract.Forbidden, "base_branch")

	got := f.mustEdit(f.alice, tk, Patch{BaseBranch: str("develop")}, 0)
	if got.BaseBranch != "develop" || got.BaseBranchSource != "manual" {
		t.Fatalf("base branch %q from %q", got.BaseBranch, got.BaseBranchSource)
	}
	_, oldValue, newValue := f.lastActivity(tk, ActionEdit)
	if oldValue != `{"branch":"trunk","source":"board"}` || newValue != `{"branch":"develop","source":"manual"}` {
		t.Errorf("base branch activity %s -> %s", oldValue, newValue)
	}

	f.claim(tk, f.robot, "claim")
	got = f.mustEdit(f.robot, tk, Patch{Branch: str("feat/gj-1-work"), BaseBranch: str("main")}, 0)
	if got.Branch != "feat/gj-1-work" || got.BaseBranch != "main" {
		t.Fatalf("claim holder's edit: branch %q, base %q", got.Branch, got.BaseBranch)
	}
	got = f.mustEdit(f.alice, tk, Patch{Branch: str("")}, 0)
	if got.Branch != "" {
		t.Fatalf("branch %q after clearing", got.Branch)
	}
}

func TestReviewHoldIsNotTheClaimForBranches(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.claim(tk, f.robot, "review_hold")
	_, err := f.edit(f.robot, tk, Patch{Branch: str("feat/x")}, 0)
	wantField(t, err, contract.Forbidden, "branch")
	f.mustEdit(f.robot, tk, Patch{Priority: str("low")}, 0)
}

func TestHeldTicketEditedByAnotherAgentIsForbidden(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	f.claim(tk, f.robot, "claim")
	_, err := f.edit(f.triage, tk, Patch{Priority: str("low")}, 0)
	wantCode(t, err, contract.Forbidden)
	if d, _ := errs.DetailsOf(err); d.Holder != "robot" {
		t.Errorf("holder %q, want robot", d.Holder)
	}
	f.mustEdit(f.robot, tk, Patch{Title: str("Mine")}, 1)
	if got := f.mustEdit(f.alice, tk, Patch{Title: str("Human")}, 2); got.Title != "Human" {
		t.Errorf("title %q", got.Title)
	}
}

func TestAgentEditOfAReadyTicketReturnsItToBacklog(t *testing.T) {
	f := newFixture(t)
	f.catalogue()
	before := f.mustCreate(f.alice, Fields{Title: "Already waiting", Column: "backlog"})
	tk := f.mustCreate(f.alice, Fields{Title: "Approved", Column: "ready"})
	got := f.mustEdit(f.robot, tk, Patch{Priority: str("low"), Assignee: str("robot")}, 0)
	if got.Column != Ready {
		t.Fatalf("priority and assignee edits moved the ticket to %q", got.Column)
	}
	got = f.mustEdit(f.alice, tk, Patch{Title: str("Approved again")}, got.Revision)
	if got.Column != Ready {
		t.Fatalf("a human's edit moved the ticket to %q", got.Column)
	}
	got = f.mustEdit(f.triage, tk, Patch{AIAgent: str("claude")}, 0)
	if got.Column != Ready {
		t.Fatalf("a triage agent's edit moved the ticket to %q", got.Column)
	}
	got = f.mustEdit(f.robot, tk, Patch{AIModel: str("claude-opus-5-5")}, 0)
	if got.Column != Backlog {
		t.Fatalf("an agent's model edit left the ticket in %q", got.Column)
	}
	if got.Rank <= before.Rank {
		t.Errorf("returned ticket rank %q is not after %q", got.Rank, before.Rank)
	}
	if got.ApprovedBy != "alice" {
		t.Errorf("approved by %q, want the last approval kept", got.ApprovedBy)
	}
	field, oldValue, newValue := f.lastActivity(tk, ActionMove)
	if field != FieldColumn || oldValue != `"ready"` || newValue != `"backlog"` {
		t.Errorf("move activity = %s %s -> %s", field, oldValue, newValue)
	}
	var message string
	if err := f.st.Task.Reader.QueryRow(`SELECT message FROM activity WHERE ticket_id = ? AND action = ?`, tk.ID, ActionMove).Scan(&message); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(message, "approved again") || !strings.Contains(message, "ai model") {
		t.Errorf("move message %q does not explain why", message)
	}
}

func TestAgentEditOfAReadyTicketStaysWhenAgentsMayApprove(t *testing.T) {
	f := newFixture(t)
	f.setting("policy_agents_approve_ready", "true")
	tk := f.mustCreate(f.alice, Fields{Title: "Approved", Column: "ready"})
	if got := f.mustEdit(f.robot, tk, Patch{Description: str("More")}, 1); got.Column != Ready {
		t.Fatalf("column %q, want ready", got.Column)
	}
}

func TestEditRefusals(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Work"})
	_, err := f.edit(f.alice, tk, Patch{}, 1)
	wantCode(t, err, contract.InvalidInput)
	_, err = f.edit(f.other, tk, Patch{Priority: str("low")}, 0)
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.svc.Edit(context.Background(), f.actor(f.alice), "GJ-99", Patch{Priority: str("low")}, 0)
	wantField(t, err, contract.NotFound, "ticket")
	_, err = f.edit(f.alice, tk, Patch{Title: str("two\nlines")}, 1)
	wantField(t, err, contract.InvalidInput, "title")
	_, err = f.edit(f.alice, tk, Patch{Title: str("")}, 1)
	wantField(t, err, contract.InvalidInput, "title")
	_, err = f.edit(f.alice, tk, Patch{Description: str(strings.Repeat("x", 65537))}, 1)
	wantCode(t, err, contract.TooLarge)
	_, err = f.edit(f.alice, tk, Patch{Description: str(privateKey)}, 1)
	wantField(t, err, contract.PossibleSecret, "description")
	got := f.mustEdit(f.alice, tk, Patch{Description: str(privateKey), ConfirmPossibleSecret: true}, 1)
	if got.Revision != 2 {
		t.Errorf("revision %d, want 2", got.Revision)
	}
	_, err = f.svc.Edit(context.Background(), Actor{}, tk.Ref, Patch{Priority: str("low")}, 0)
	wantCode(t, err, contract.IdentityNotResolved)
}

func TestEditWithoutChangeKeepsTheRevision(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Same", Priority: "low"})
	got := f.mustEdit(f.alice, tk, Patch{Title: str("Same"), Priority: str("low")}, 1)
	if got.Revision != 1 {
		t.Errorf("revision %d, want 1", got.Revision)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE ticket_id = ? AND action = ?`, tk.ID, ActionEdit); n != 0 {
		t.Errorf("activity entries %d, want 0", n)
	}
}

func TestKeyedEditRetryReplaysTheResult(t *testing.T) {
	f := newFixture(t)
	tk := f.mustCreate(f.alice, Fields{Title: "Once"})
	a := f.actor(f.alice)
	a.Meta.RequestKey = "edit-1"
	a.Meta.RequestHash = write.RequestHash("PATCH", "/api/v1/tickets/GJ-1", []byte(`{"title":"Twice","revision":1}`))
	first, err := f.svc.Edit(context.Background(), a, tk.Ref, Patch{Title: str("Twice")}, 1)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Edit(context.Background(), a, tk.Ref, Patch{Title: str("Twice")}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if again.Revision != first.Revision || first.Revision != 2 {
		t.Errorf("retry revision %d, first %d", again.Revision, first.Revision)
	}
}
