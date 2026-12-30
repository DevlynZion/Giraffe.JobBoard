package api

import (
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/enroll"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/issueimport"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/pullrequest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/redact"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/review"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

type Deps struct {
	Events        *events.Feed
	Origins       []string
	EventStreams  EventStreamOptions
	StepUps       *stepup.Service
	StepUpWait    time.Duration
	Boards        *board.Service
	Passkeys      *passkey.Service
	WebSessions   *session.Service
	Tokens        *token.Service
	Tickets       *ticket.Service
	Redactions    *redact.Service
	Claims        *claim.Service
	AgentSessions *claim.Sessions
	Epics         *epic.Service
	Reviews       *review.Service
	Invitations   *invite.Service
	CLISignIns    *clisignin.Service
	Recoveries    *recovery.Service
	Enrollments   *enroll.Service
	Accounts      *account.Admin
	AccountTokens *account.Tokens
	IdleAgents    *account.Idle
	SecurityLog   *securitylog.Service
	Activity      *activity.Service
	Backups       *backup.Service
	Settings      *settings.Service
	Catalogue     *catalogue.Service
	Maintenance   *instancesvc.Maintenance
	Clearouts     *clearout.Service
	Metrics       *metrics.Service
	IssueImports  *issueimport.Service
	PullRequests  *pullrequest.Service
}

type EventStreamOptions struct {
	CoalesceWindow time.Duration
	KeepAlive      time.Duration
	WriteTimeout   time.Duration
	RetryShortest  time.Duration
	RetryLongest   time.Duration
}

func LoopbackOrigins(port int) []string {
	p := strconv.Itoa(port)
	return []string{
		"http://" + net.JoinHostPort("127.0.0.1", p),
		"http://" + net.JoinHostPort("::1", p),
		"http://" + net.JoinHostPort("localhost", p),
	}
}

func (d Deps) sameOrigin(origin string) bool {
	origin = normalizeOrigin(origin)
	if origin == "" {
		return false
	}
	for _, allowed := range d.Origins {
		if normalizeOrigin(allowed) == origin {
			return true
		}
	}
	return false
}

func normalizeOrigin(origin string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(origin), "/"))
}
