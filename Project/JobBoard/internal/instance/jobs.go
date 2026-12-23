package instance

import (
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
)

const (
	StaleClaimsJob   = "stale-claims"
	StaleClaimsEvery = 30 * time.Second

	AutoCloseJob   = "auto-close"
	AutoCloseEvery = time.Minute

	IdleAgentsJob   = "idle-agents"
	IdleAgentsEvery = time.Hour
)

func init() {
	RegisterJobs(claimJobs)
	RegisterJobs(ticketJobs)
	RegisterJobs(accountJobs)
}

func claimJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:         StaleClaimsJob,
		Every:        StaleClaimsEvery,
		RespectGrace: true,
		Run:          claim.NewStaleReleaser(d.Store, d.Pipeline).Run,
	}}
}

func ticketJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:         AutoCloseJob,
		Every:        AutoCloseEvery,
		RespectGrace: true,
		Run:          d.Tickets.AutoClose,
	}}
}

func accountJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:         IdleAgentsJob,
		Every:        IdleAgentsEvery,
		RespectGrace: true,
		Run:          account.NewIdle(d.Store, d.Pipeline, nil, nil).Run,
	}}
}
