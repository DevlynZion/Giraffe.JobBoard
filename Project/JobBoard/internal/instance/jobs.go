package instance

import (
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
)

const (
	StaleClaimsJob   = "stale-claims"
	StaleClaimsEvery = 30 * time.Second

	AutoCloseJob   = "auto-close"
	AutoCloseEvery = time.Minute
)

func init() {
	RegisterJobs(claimJobs)
	RegisterJobs(ticketJobs)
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
