package authz

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	me     = int64(10)
	other  = int64(20)
	author = int64(30)
)

var (
	agent   = auth.Principal{AccountID: me, Kind: auth.KindAgent, Name: "claude@feat-login", Scope: auth.ScopeFull}
	human   = auth.Principal{AccountID: me, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	envUser = auth.Principal{AccountID: me, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeNoAdmin}
)

type cell int

const (
	yes cell = iota + 1
	no
	policy
	perModel
	withStepUp
)

type matrixRow struct {
	design      string
	actions     []Action
	agent       cell
	agentTriage cell
	human       cell
}

var designMatrix = []matrixRow{
	{"view, comment, create in Backlog", []Action{ViewBoard, Comment, CreateInBacklog}, yes, yes, yes},
	{"edit and close tickets nobody else holds", []Action{EditTicket, CloseTicket, MoveTicket, ChangeDependencies}, yes, yes, yes},
	{"claim, release, move own claimed ticket", []Action{Claim, Release}, yes, yes, yes},
	{"get a ticket to review", []Action{ReviewNext}, perModel, perModel, no},
	{"finish a review", []Action{ApproveReview, RequestChanges}, perModel, perModel, yes},
	{"approve into Ready, create in Ready, raise priority", []Action{ApproveIntoReady, CreateInReady, RaisePriority}, policy, yes, yes},
	{"create and edit epics, membership, close all-closed epic", []Action{CreateEpic, EditEpic, ChangeEpicMembership, CloseEpic}, yes, yes, yes},
	{"close epic with open tickets, epic branch", []Action{CloseEpicWithOpenTickets, SetEpicBranch}, no, no, yes},
	{"take over a live claim", []Action{TakeOverLiveClaim}, no, no, yes},
	{"sync PR status", []Action{SyncPR}, yes, yes, yes},
	{"create boards, board settings", []Action{CreateBoard, ChangeBoardSettings}, no, no, withStepUp},
	{"manage accounts", []Action{ManageAccounts}, no, no, withStepUp},
	{"redact", []Action{Redact}, no, no, withStepUp},
	{"archive, restore, clear-out, merge override, instance settings, take a backup", []Action{ArchiveBoard, RestoreBoard, ClearOut, MergeTicketOverride, ChangeInstanceSettings, TakeBackup}, no, no, withStepUp},
	{"read the security log and the backups", []Action{ViewSecurityLog, ViewBackups}, no, no, yes},
	{"see the status page", []Action{ViewStatus}, no, no, yes},
}

func reviewTarget(t Target) Target {
	t.Hold = Hold{Kind: HoldReview, HolderID: author, HolderName: "codex@fix-auth", ReviewerID: me}
	return t
}

func check(t *testing.T, name string, err error, want contract.Code) {
	t.Helper()
	if got := contract.CodeOf(err); got != want {
		t.Errorf("%s: got %s (%v), want %s", name, got, err, want)
	}
}

func TestMatrixCoversEveryActionOnce(t *testing.T) {
	seen := map[Action]int{}
	for _, r := range matrix {
		for _, a := range r.actions {
			seen[a]++
		}
	}
	for _, a := range Actions() {
		if seen[a] != 1 {
			t.Errorf("%s appears in %d matrix rows, want 1", a, seen[a])
		}
		if strings.HasPrefix(a.String(), "action(") {
			t.Errorf("%d has no name", int(a))
		}
	}
	if len(seen) != len(Actions()) {
		t.Errorf("matrix names %d actions, Actions() has %d", len(seen), len(Actions()))
	}
	covered := map[Action]bool{}
	for _, r := range designMatrix {
		for _, a := range r.actions {
			covered[a] = true
		}
	}
	for _, a := range Actions() {
		if !covered[a] {
			t.Errorf("%s has no row in the test's copy of Design §6.5", a)
		}
	}
}

func TestMatrixCells(t *testing.T) {
	ctx := context.Background()
	for _, r := range designMatrix {
		for _, a := range r.actions {
			for _, kind := range []struct {
				name   string
				p      auth.Principal
				triage bool
				want   cell
			}{
				{"agent", agent, false, r.agent},
				{"agent+triage", agent, true, r.agentTriage},
				{"human", human, false, r.human},
			} {
				base := Target{Member: true, Triage: kind.triage, ReviewModel: ReviewAgent}
				if isReview(a) {
					base = reviewTarget(base)
				}
				name := a.String() + "/" + kind.name
				switch kind.want {
				case yes:
					check(t, name, Can(ctx, kind.p, a, base), contract.OK)
				case no:
					confirmed := base
					confirmed.StepUpConfirmed = true
					check(t, name, Can(ctx, kind.p, a, confirmed), contract.Forbidden)
				case policy:
					check(t, name+"/policy off", Can(ctx, kind.p, a, base), contract.Forbidden)
					on := base
					on.Policies = Policies{AgentsApproveReady: true, AgentsRaisePriority: true}
					check(t, name+"/policy on", Can(ctx, kind.p, a, on), contract.OK)
				case perModel:
					for _, m := range []ReviewModel{ReviewAgent, ReviewMixed} {
						tm := base
						tm.ReviewModel = m
						check(t, name+"/"+string(m), Can(ctx, kind.p, a, tm), contract.OK)
					}
					for _, m := range []ReviewModel{ReviewHuman, ""} {
						tm := base
						tm.ReviewModel = m
						check(t, name+"/human model", Can(ctx, kind.p, a, tm), contract.ReviewNotEnabled)
					}
				case withStepUp:
					check(t, name+"/no step-up", Can(ctx, kind.p, a, base), contract.StepUpRequired)
					confirmed := base
					confirmed.StepUpConfirmed = true
					check(t, name+"/step-up", Can(ctx, kind.p, a, confirmed), contract.OK)
				}
			}
		}
	}
}

func TestPoliciesAreIndependent(t *testing.T) {
	ctx := context.Background()
	approve := Target{Member: true, Policies: Policies{AgentsApproveReady: true}}
	check(t, "approve on: approve", Can(ctx, agent, ApproveIntoReady, approve), contract.OK)
	check(t, "approve on: create in Ready", Can(ctx, agent, CreateInReady, approve), contract.OK)
	check(t, "approve on: raise priority", Can(ctx, agent, RaisePriority, approve), contract.Forbidden)
	raise := Target{Member: true, Policies: Policies{AgentsRaisePriority: true}}
	check(t, "raise on: raise priority", Can(ctx, agent, RaisePriority, raise), contract.OK)
	check(t, "raise on: approve", Can(ctx, agent, ApproveIntoReady, raise), contract.Forbidden)
	check(t, "raise on: create in Ready", Can(ctx, agent, CreateInReady, raise), contract.Forbidden)
	err := Can(ctx, agent, ApproveIntoReady, Target{Member: true})
	if d, _ := errs.DetailsOf(err); !strings.Contains(d.Reason, "policy_agents_approve_ready") {
		t.Errorf("reason %q does not name the policy", d.Reason)
	}
}

func TestClaimHolderProtection(t *testing.T) {
	ctx := context.Background()
	claimedByOther := Hold{Kind: HoldClaim, HolderID: other, HolderName: "codex@fix-auth"}
	claimedByMe := Hold{Kind: HoldClaim, HolderID: me, HolderName: agent.Name}
	reviewHoldOther := Hold{Kind: HoldReview, HolderID: other, HolderName: "codex@fix-auth"}
	reviewedByMe := Hold{Kind: HoldReview, HolderID: other, HolderName: "codex@fix-auth", ReviewerID: me}
	reviewedByThird := Hold{Kind: HoldReview, HolderID: other, HolderName: "codex@fix-auth", ReviewerID: author}
	protected := []Action{EditTicket, CloseTicket, MoveTicket, ChangeDependencies, Release}
	for _, a := range protected {
		for _, triage := range []bool{false, true} {
			name := a.String()
			if triage {
				name += "/triage"
			}
			check(t, name+"/unheld", Can(ctx, agent, a, Target{Member: true, Triage: triage}), contract.OK)
			check(t, name+"/own claim", Can(ctx, agent, a, Target{Member: true, Triage: triage, Hold: claimedByMe}), contract.OK)
			check(t, name+"/other's claim", Can(ctx, agent, a, Target{Member: true, Triage: triage, Hold: claimedByOther}), contract.Forbidden)
			check(t, name+"/other's review hold", Can(ctx, agent, a, Target{Member: true, Triage: triage, Hold: reviewHoldOther}), contract.Forbidden)
			check(t, name+"/another agent reviews", Can(ctx, agent, a, Target{Member: true, Triage: triage, Hold: reviewedByThird}), contract.Forbidden)
		}
		check(t, a.String()+"/human, other's claim", Can(ctx, human, a, Target{Member: true, Hold: claimedByOther}), contract.OK)
		check(t, a.String()+"/human, review hold", Can(ctx, human, a, Target{Member: true, Hold: reviewHoldOther}), contract.OK)
		check(t, a.String()+"/env-token human, other's claim", Can(ctx, envUser, a, Target{Member: true, Hold: claimedByOther}), contract.OK)
	}
	check(t, "reviewer moves out of Review", Can(ctx, agent, MoveTicket, Target{Member: true, Hold: reviewedByMe}), contract.OK)
	for _, a := range []Action{EditTicket, CloseTicket, ChangeDependencies, Release} {
		check(t, a.String()+"/reviewer", Can(ctx, agent, a, Target{Member: true, Hold: reviewedByMe}), contract.Forbidden)
	}
	check(t, "review claim id on a claim does not count", Can(ctx, agent, MoveTicket, Target{Member: true, Hold: Hold{Kind: HoldClaim, HolderID: other, ReviewerID: me}}), contract.Forbidden)
	for _, h := range []Hold{claimedByOther, reviewHoldOther, reviewedByThird} {
		check(t, "comment on a held ticket", Can(ctx, agent, Comment, Target{Member: true, Hold: h}), contract.OK)
	}
	err := Can(ctx, agent, EditTicket, Target{Member: true, Hold: claimedByOther})
	d, _ := errs.DetailsOf(err)
	if d.Holder != "codex@fix-auth" || !strings.Contains(d.Reason, "only the holder or a human may edit it") {
		t.Errorf("details = %+v", d)
	}
	err = Can(ctx, agent, EditTicket, Target{Member: true, Hold: Hold{Kind: HoldClaim, HolderID: other}})
	d, _ = errs.DetailsOf(err)
	if want := fmt.Sprintf("account %d", other); d.Holder != want || !strings.Contains(d.Reason, "claimed by "+want) {
		t.Errorf("unnamed holder details = %+v", d)
	}
}

func TestReviewRules(t *testing.T) {
	ctx := context.Background()
	for _, a := range []Action{ApproveReview, RequestChanges} {
		noClaim := Target{Member: true, ReviewModel: ReviewAgent, Hold: Hold{Kind: HoldReview, HolderID: author}}
		check(t, a.String()+"/agent without review claim", Can(ctx, agent, a, noClaim), contract.Forbidden)
		otherClaim := Target{Member: true, ReviewModel: ReviewAgent, Hold: Hold{Kind: HoldReview, HolderID: author, ReviewerID: other}}
		check(t, a.String()+"/agent, another's review claim", Can(ctx, agent, a, otherClaim), contract.Forbidden)
		check(t, a.String()+"/human without review claim", Can(ctx, human, a, noClaim), contract.OK)
		check(t, a.String()+"/human under human model", Can(ctx, human, a, Target{Member: true, ReviewModel: ReviewHuman, Hold: Hold{Kind: HoldReview, HolderID: author}}), contract.OK)
		ownAgent := Target{Member: true, ReviewModel: ReviewAgent, Hold: Hold{Kind: HoldReview, HolderID: me, ReviewerID: me}}
		check(t, a.String()+"/agent author", Can(ctx, agent, a, ownAgent), contract.Forbidden)
		ownHuman := Target{Member: true, ReviewModel: ReviewHuman, Hold: Hold{Kind: HoldReview, HolderID: me}}
		check(t, a.String()+"/human author", Can(ctx, human, a, ownHuman), contract.Forbidden)
	}
	for _, p := range []auth.Principal{agent, human} {
		check(t, "recorded author without a hold", Can(ctx, p, ApproveReview, Target{Member: true, ReviewModel: ReviewAgent, AuthorID: me, Hold: Hold{ReviewerID: me}}), contract.Forbidden)
	}
	check(t, "review-next needs no ticket", Can(ctx, agent, ReviewNext, Target{Member: true, ReviewModel: ReviewMixed}), contract.OK)
	check(t, "review-next by a human under mixed", Can(ctx, human, ReviewNext, Target{Member: true, ReviewModel: ReviewMixed}), contract.Forbidden)
	check(t, "review-next by a human under the human model", Can(ctx, human, ReviewNext, Target{Member: true, ReviewModel: ReviewHuman}), contract.ReviewNotEnabled)
	check(t, "unknown review model", Can(ctx, agent, ReviewNext, Target{Member: true, ReviewModel: "robots"}), contract.Forbidden)
}

func TestStepUpAndAdminScope(t *testing.T) {
	ctx := context.Background()
	for _, a := range []Action{CreateBoard, ChangeBoardSettings, ManageAccounts, ArchiveBoard, RestoreBoard, ClearOut, MergeTicketOverride, ChangeInstanceSettings, TakeBackup} {
		confirmed := Target{Member: true, StepUpConfirmed: true}
		check(t, a.String()+"/env token, confirmed", Can(ctx, envUser, a, confirmed), contract.Forbidden)
		check(t, a.String()+"/env token, unconfirmed", Can(ctx, envUser, a, Target{Member: true}), contract.Forbidden)
		check(t, a.String()+"/agent, confirmed", Can(ctx, agent, a, confirmed), contract.Forbidden)
		check(t, a.String()+"/triage agent, confirmed", Can(ctx, agent, a, Target{Member: true, Triage: true, StepUpConfirmed: true}), contract.Forbidden)
		check(t, a.String()+"/human", Can(ctx, human, a, Target{Member: true}), contract.StepUpRequired)
	}
	err := Can(ctx, envUser, ManageAccounts, Target{})
	if d, _ := errs.DetailsOf(err); !strings.Contains(d.Reason, "administrative scope") {
		t.Errorf("reason %q does not explain the scope", d.Reason)
	}
	check(t, "security log/env token", Can(ctx, envUser, ViewSecurityLog, Target{}), contract.Forbidden)
	check(t, "backups/env token", Can(ctx, envUser, ViewBackups, Target{}), contract.Forbidden)
	check(t, "status/env token", Can(ctx, envUser, ViewStatus, Target{}), contract.OK)
	check(t, "security log/human without step-up", Can(ctx, human, ViewSecurityLog, Target{}), contract.OK)
	for _, a := range []Action{TakeOverLiveClaim, CloseEpicWithOpenTickets, SetEpicBranch, ApproveIntoReady, RaisePriority} {
		check(t, a.String()+"/env token human", Can(ctx, envUser, a, Target{Member: true}), contract.OK)
	}
}

func TestMembership(t *testing.T) {
	ctx := context.Background()
	for _, a := range Actions() {
		r, _ := rowFor(a)
		target := Target{Member: false, Triage: true, ReviewModel: ReviewAgent, StepUpConfirmed: true}
		if isReview(a) {
			target = reviewTarget(target)
		}
		want := contract.Forbidden
		if r.scope == instanceScope {
			want = contract.OK
		}
		check(t, a.String()+"/non-member human", Can(ctx, human, a, target), want)
		if want == contract.Forbidden {
			check(t, a.String()+"/non-member agent", Can(ctx, agent, a, target), contract.Forbidden)
		}
	}
	for _, a := range []Action{CreateBoard, ManageAccounts, ChangeInstanceSettings, ViewSecurityLog, TakeBackup, ViewBackups, ViewStatus} {
		r, _ := rowFor(a)
		if r.scope != instanceScope {
			t.Errorf("%s should not need board membership", a)
		}
	}
}

func TestFailsClosed(t *testing.T) {
	ctx := context.Background()
	check(t, "no principal", Can(ctx, auth.Principal{}, ViewBoard, Target{Member: true}), contract.IdentityNotResolved)
	check(t, "unknown kind", Can(ctx, auth.Principal{AccountID: me, Kind: "robot"}, ViewBoard, Target{Member: true}), contract.Forbidden)
	check(t, "unknown action", Can(ctx, human, Action(0), Target{Member: true}), contract.Forbidden)
	check(t, "action past the end", Can(ctx, human, ViewStatus+1, Target{Member: true}), contract.Forbidden)
	if got := Action(999).String(); got != "action(999)" {
		t.Errorf("String() = %q", got)
	}
}
