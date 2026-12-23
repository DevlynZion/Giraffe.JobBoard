package authz

import (
	"context"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

type Action int

const (
	ViewBoard Action = iota + 1
	Comment
	CreateInBacklog
	EditTicket
	CloseTicket
	MoveTicket
	ChangeDependencies
	Claim
	Release
	ReviewNext
	ApproveReview
	RequestChanges
	ApproveIntoReady
	CreateInReady
	RaisePriority
	CreateEpic
	EditEpic
	ChangeEpicMembership
	CloseEpic
	CloseEpicWithOpenTickets
	SetEpicBranch
	TakeOverLiveClaim
	SyncPR
	CreateBoard
	ChangeBoardSettings
	ManageAccounts
	ArchiveBoard
	RestoreBoard
	ClearOut
	MergeTicketOverride
	Redact
	ChangeInstanceSettings
	ViewSecurityLog
	TakeBackup
	ViewBackups
	ViewStatus
)

var actionNames = map[Action]string{
	ViewBoard:                "board.view",
	Comment:                  "ticket.comment",
	CreateInBacklog:          "ticket.create",
	EditTicket:               "ticket.edit",
	CloseTicket:              "ticket.close",
	MoveTicket:               "ticket.move",
	ChangeDependencies:       "ticket.dependencies",
	Claim:                    "ticket.claim",
	Release:                  "ticket.release",
	ReviewNext:               "review.next",
	ApproveReview:            "review.approve",
	RequestChanges:           "review.request_changes",
	ApproveIntoReady:         "ticket.approve_ready",
	CreateInReady:            "ticket.create_ready",
	RaisePriority:            "ticket.raise_priority",
	CreateEpic:               "epic.create",
	EditEpic:                 "epic.edit",
	ChangeEpicMembership:     "epic.membership",
	CloseEpic:                "epic.close",
	CloseEpicWithOpenTickets: "epic.close_open",
	SetEpicBranch:            "epic.branch",
	TakeOverLiveClaim:        "ticket.takeover",
	SyncPR:                   "pr.sync",
	CreateBoard:              "board.create",
	ChangeBoardSettings:      "board.update",
	ManageAccounts:           "account.manage",
	ArchiveBoard:             "board.archive",
	RestoreBoard:             "board.restore",
	ClearOut:                 "board.clearout",
	MergeTicketOverride:      "ticket.merge_override",
	Redact:                   "redact",
	ChangeInstanceSettings:   "instance.settings",
	ViewSecurityLog:          "security_log.view",
	TakeBackup:               "backup.create",
	ViewBackups:              "backup.view",
	ViewStatus:               "instance.status",
}

func (a Action) String() string {
	if name, ok := actionNames[a]; ok {
		return name
	}
	return fmt.Sprintf("action(%d)", int(a))
}

func Actions() []Action {
	out := make([]Action, 0, len(actionNames))
	for a := ViewBoard; a <= ViewStatus; a++ {
		out = append(out, a)
	}
	return out
}

type ReviewModel string

const (
	ReviewHuman ReviewModel = "human"
	ReviewAgent ReviewModel = "agent"
	ReviewMixed ReviewModel = "mixed"
)

type HoldKind int

const (
	HoldNone HoldKind = iota
	HoldClaim
	HoldReview
)

type Hold struct {
	Kind       HoldKind
	HolderID   int64
	HolderName string
	ReviewerID int64
}

type Policies struct {
	AgentsApproveReady  bool
	AgentsRaisePriority bool
}

type Target struct {
	Member          bool
	Triage          bool
	Policies        Policies
	ReviewModel     ReviewModel
	Hold            Hold
	AuthorID        int64
	StepUpConfirmed bool
}

type rule int

const (
	allow rule = iota + 1
	deny
	policyApproveReady
	policyRaisePriority
	perReviewModel
	agentsOnly
	stepUp
	adminScope
)

type scope int

const (
	boardScope scope = iota + 1
	instanceScope
)

type row struct {
	design      string
	actions     []Action
	agent       rule
	agentTriage rule
	human       rule
	scope       scope
}

var matrix = []row{
	{"View boards it is a member of, comment, create tickets in Backlog", []Action{ViewBoard, Comment, CreateInBacklog}, allow, allow, allow, boardScope},
	{"Edit and close tickets nobody else holds (§4.2 r9)", []Action{EditTicket, CloseTicket, MoveTicket, ChangeDependencies}, allow, allow, allow, boardScope},
	{"Claim (claim-next or a named Ready ticket), release, move own claimed ticket", []Action{Claim, Release}, allow, allow, allow, boardScope},
	{"Get a ticket to review with review-next (§5.7)", []Action{ReviewNext}, perReviewModel, perReviewModel, agentsOnly, boardScope},
	{"Finish a review: approve, request changes (§5.7)", []Action{ApproveReview, RequestChanges}, perReviewModel, perReviewModel, allow, boardScope},
	{"Approve into Ready, create in Ready", []Action{ApproveIntoReady, CreateInReady}, policyApproveReady, allow, allow, boardScope},
	{"Raise priority to Urgent or High", []Action{RaisePriority}, policyRaisePriority, allow, allow, boardScope},
	{"Create and edit epics, add and remove their tickets; close an epic whose tickets are all closed", []Action{CreateEpic, EditEpic, ChangeEpicMembership, CloseEpic}, allow, allow, allow, boardScope},
	{"Close an epic that still has tickets not closed; set or change an epic's branch", []Action{CloseEpicWithOpenTickets, SetEpicBranch}, deny, deny, allow, boardScope},
	{"Take over a live claim (§5.4)", []Action{TakeOverLiveClaim}, deny, deny, allow, boardScope},
	{"Sync PR status on demand (§10.2)", []Action{SyncPR}, allow, allow, allow, boardScope},
	{"Create boards", []Action{CreateBoard}, deny, deny, stepUp, instanceScope},
	{"Change board settings, policies and linked repository", []Action{ChangeBoardSettings}, deny, deny, stepUp, boardScope},
	{"Manage accounts, invitations, enrollment credentials, tokens of others, triage permission", []Action{ManageAccounts}, deny, deny, stepUp, instanceScope},
	{"Archive or restore boards; clear-out; merge-ticket override", []Action{ArchiveBoard, RestoreBoard, ClearOut, MergeTicketOverride}, deny, deny, stepUp, boardScope},
	{"Redact comments, descriptions and history entries (§7.1)", []Action{Redact}, deny, deny, stepUp, boardScope},
	{"Instance settings; take a backup (§15.2)", []Action{ChangeInstanceSettings, TakeBackup}, deny, deny, stepUp, instanceScope},
	{"Read the security log (§7.2) and the list of backups (§15.2)", []Action{ViewSecurityLog, ViewBackups}, deny, deny, adminScope, instanceScope},
	{"See the status page and its measures (§15.1)", []Action{ViewStatus}, deny, deny, allow, instanceScope},
}

var holdProtected = map[Action]bool{
	EditTicket:         true,
	CloseTicket:        true,
	MoveTicket:         true,
	ChangeDependencies: true,
	Release:            true,
}

func rowFor(a Action) (row, bool) {
	for _, r := range matrix {
		for _, ra := range r.actions {
			if ra == a {
				return r, true
			}
		}
	}
	return row{}, false
}

func forbidden(reason string) error {
	return errs.With(errs.ErrForbidden, errs.Details{Reason: reason})
}

func Can(_ context.Context, p auth.Principal, a Action, t Target) error {
	if p.AccountID == 0 {
		return errs.ErrIdentityNotResolved
	}
	r, ok := rowFor(a)
	if !ok {
		return forbidden(fmt.Sprintf("unknown action %s", a))
	}
	var rl rule
	switch {
	case p.Kind == auth.KindHuman:
		rl = r.human
	case p.Kind == auth.KindAgent && t.Triage:
		rl = r.agentTriage
	case p.Kind == auth.KindAgent:
		rl = r.agent
	default:
		return forbidden(fmt.Sprintf("unknown account kind %q", p.Kind))
	}
	if r.scope == boardScope && !t.Member {
		return forbidden("the account is not a member of this board")
	}
	if err := apply(rl, p, a, t); err != nil {
		return err
	}
	if holdProtected[a] {
		if err := checkHold(p, a, t.Hold); err != nil {
			return err
		}
	}
	if isReview(a) {
		return checkReview(p, a, t)
	}
	return nil
}

func apply(rl rule, p auth.Principal, a Action, t Target) error {
	switch rl {
	case allow:
		return nil
	case deny:
		return forbidden(fmt.Sprintf("%s is for human accounts only", a))
	case policyApproveReady:
		if t.Policies.AgentsApproveReady {
			return nil
		}
		return forbidden(fmt.Sprintf("%s needs a human or the triage permission on this board (policy policy_agents_approve_ready is off)", a))
	case policyRaisePriority:
		if t.Policies.AgentsRaisePriority {
			return nil
		}
		return forbidden(fmt.Sprintf("%s needs a human or the triage permission on this board (policy policy_agents_raise_priority is off)", a))
	case perReviewModel:
		switch t.ReviewModel {
		case ReviewAgent, ReviewMixed:
			return nil
		case ReviewHuman, "":
			return errs.With(errs.ErrReviewNotEnabled, errs.Details{Reason: "this board's review model is human: only humans review, with approve and request changes"})
		}
		return forbidden(fmt.Sprintf("unknown review model %q", t.ReviewModel))
	case agentsOnly:
		if err := apply(perReviewModel, p, a, t); err != nil {
			return err
		}
		return forbidden(fmt.Sprintf("%s is for agents only: humans approve or request changes without a review claim", a))
	case adminScope:
		return checkAdminScope(p, a)
	case stepUp:
		if err := checkAdminScope(p, a); err != nil {
			return err
		}
		if !t.StepUpConfirmed {
			return errs.With(errs.ErrStepUpRequired, errs.Details{Reason: fmt.Sprintf("%s needs step-up confirmation", a)})
		}
		return nil
	}
	return forbidden(fmt.Sprintf("no rule for %s", a))
}

func checkAdminScope(p auth.Principal, a Action) error {
	if p.CanAdminister() {
		return nil
	}
	return forbidden(fmt.Sprintf("%s needs a token with administrative scope; a token from an environment variable never has it, use one from the credential store", a))
}

func checkHold(p auth.Principal, a Action, h Hold) error {
	if h.Kind == HoldNone || p.Kind == auth.KindHuman || h.HolderID == p.AccountID {
		return nil
	}
	if a == MoveTicket && h.Kind == HoldReview && h.ReviewerID != 0 && h.ReviewerID == p.AccountID {
		return nil
	}
	holder := h.HolderName
	if holder == "" {
		holder = fmt.Sprintf("account %d", h.HolderID)
	}
	kind := "claimed"
	if h.Kind == HoldReview {
		kind = "held for review"
	}
	return errs.With(errs.ErrForbidden, errs.Details{
		Holder: holder,
		Reason: fmt.Sprintf("the ticket is %s by %s: only the holder or a human may %s", kind, holder, verb(a)),
	})
}

func verb(a Action) string {
	switch a {
	case EditTicket:
		return "edit it"
	case CloseTicket:
		return "close it"
	case MoveTicket:
		return "move it"
	case ChangeDependencies:
		return "change its dependencies"
	case Release:
		return "release it"
	}
	return a.String()
}

func isReview(a Action) bool {
	return a == ReviewNext || a == ApproveReview || a == RequestChanges
}

func checkReview(p auth.Principal, a Action, t Target) error {
	if a == ReviewNext {
		return nil
	}
	h := t.Hold
	if t.AuthorID == p.AccountID || h.Kind == HoldReview && h.HolderID == p.AccountID {
		return forbidden("an author never reviews their own ticket")
	}
	if p.Kind == auth.KindAgent && (h.ReviewerID == 0 || h.ReviewerID != p.AccountID) {
		return forbidden(fmt.Sprintf("%s needs the review claim on this ticket; get one with review-next", a))
	}
	return nil
}
