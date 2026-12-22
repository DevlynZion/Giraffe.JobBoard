package instance

import (
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
)

const (
	StaleClaimsJob   = "stale-claims"
	StaleClaimsEvery = 30 * time.Second
)

func init() {
	RegisterJobs(claimJobs)
}

func claimJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:         StaleClaimsJob,
		Every:        StaleClaimsEvery,
		RespectGrace: true,
		Run:          claim.NewStaleReleaser(d.Store, d.Pipeline).Run,
	}}
}
