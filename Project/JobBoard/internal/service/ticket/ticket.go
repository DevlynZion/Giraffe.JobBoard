package ticket

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const ActionCreate = "ticket.create"

type Column string

const (
	Backlog    Column = "backlog"
	Ready      Column = "ready"
	InProgress Column = "in_progress"
	Review     Column = "review"
	Done       Column = "done"
)

type Priority string

const (
	Urgent Priority = "urgent"
	High   Priority = "high"
	Medium Priority = "medium"
	Low    Priority = "low"
)

var priorities = []Priority{Urgent, High, Medium, Low}

func ParsePriority(s string) (Priority, bool) {
	p := Priority(strings.ToLower(strings.TrimSpace(s)))
	for _, known := range priorities {
		if p == known {
			return p, true
		}
	}
	return "", false
}

func (p Priority) level() int64 {
	for i, known := range priorities {
		if p == known {
			return int64(i)
		}
	}
	return -1
}

func priorityAt(level int64) Priority {
	if level < 0 || level >= int64(len(priorities)) {
		return ""
	}
	return priorities[level]
}

func (p Priority) raised() bool {
	return p == Urgent || p == High
}

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
}

type Fields struct {
	Title                 string
	Description           string
	Priority              string
	Column                string
	Epic                  string
	ConfirmPossibleSecret bool
}

type Hold struct {
	Kind       string
	Holder     string
	HolderID   int64
	HolderKind string
	ClaimedAt  time.Time
}

type Epic struct {
	ID     int64
	Ref    string
	Number int64
	Title  string
}

type CatalogueEntry struct {
	Key  string
	Name string
}

type Subtasks struct {
	Total int64
	Done  int64
	Items []Subtask
}

type Related struct {
	Ref      string
	Number   int64
	Title    string
	Column   Column
	Closed   bool
	Finished bool
}

type Ticket struct {
	ID                 int64
	Ref                string
	BoardID            int64
	BoardKey           string
	Number             int64
	Title              string
	Description        string
	Column             Column
	Closed             bool
	CloseReason        string
	Priority           Priority
	Rank               string
	Assignee           string
	Author             string
	Claim              *Hold
	Reviewer           *Hold
	Epic               *Epic
	MergeTicket        bool
	Branch             string
	BaseBranch         string
	BaseBranchSource   string
	AIAgent            *CatalogueEntry
	AIModel            *CatalogueEntry
	Labels             []string
	Links              []Link
	Subtasks           Subtasks
	Comments           int64
	CommentPage        *CommentPage
	BlockedBy          []Related
	Blocks             []Related
	UnfinishedBlockers int64
	Attention          bool
	AttentionReason    string
	ApprovedBy         string
	ApprovedAt         time.Time
	AgentApprovedBy    string
	AgentApprovedAt    time.Time
	Revision           int64
	CreatedAt          time.Time
	CreatedBy          string
	UpdatedAt          time.Time
	UpdatedBy          string
	DoneAt             time.Time
	ClosedAt           time.Time
	ClosedBy           string
}

func (t Ticket) Blocked() bool {
	return t.UnfinishedBlockers > 0
}

type Service struct {
	store      *store.Store
	pipeline   *write.Pipeline
	itime      func() int64
	leaveHooks []LeaveHook
	claims     ClaimToucher
}

func New(st *store.Store, p *write.Pipeline, itime func() int64) *Service {
	return &Service{store: st, pipeline: p, itime: itime}
}

func Ref(boardKey string, number int64) string {
	return boardKey + "-" + strconv.FormatInt(number, 10)
}

func ParseRef(id string) (string, int64, error) {
	bad := errs.With(errs.ErrInvalidInput, errs.Details{Field: "ticket", Reason: fmt.Sprintf("%q is not a ticket ID; expected <KEY>-<number>, e.g. GJ-42", id)})
	key, digits, ok := strings.Cut(strings.TrimSpace(id), "-")
	if !ok || len(key) < 2 || len(key) > 6 || digits == "" || digits[0] < '1' || digits[0] > '9' {
		return "", 0, bad
	}
	for _, c := range key {
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
			return "", 0, bad
		}
	}
	for _, c := range digits {
		if c < '0' || c > '9' {
			return "", 0, bad
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return "", 0, bad
	}
	return strings.ToUpper(key), n, nil
}

func millis(v int64) time.Time {
	return time.UnixMilli(v).UTC()
}
