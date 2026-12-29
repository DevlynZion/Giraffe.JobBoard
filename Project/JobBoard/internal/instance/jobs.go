package instance

import (
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/retention"
)

const (
	StaleClaimsJob   = "stale-claims"
	StaleClaimsEvery = 30 * time.Second

	AutoCloseJob   = "auto-close"
	AutoCloseEvery = time.Minute

	IdleAgentsJob   = "idle-agents"
	IdleAgentsEvery = time.Hour

	RetentionJob   = "retention"
	RetentionEvery = 10 * time.Minute

	BackupJob   = "backup"
	BackupEvery = time.Minute

	PurgeJob   = "clearout-purge"
	PurgeEvery = 10 * time.Minute

	PullRequestSyncJob   = "pr-sync"
	PullRequestSyncEvery = time.Minute

	GitHubGatewayJob   = "github-gateway"
	GitHubGatewayEvery = 5 * time.Second
)

func init() {
	RegisterJobs(claimJobs)
	RegisterJobs(ticketJobs)
	RegisterJobs(accountJobs)
	RegisterJobs(retentionJobs)
	RegisterJobs(backupJobs)
	RegisterJobs(clearoutJobs)
	RegisterJobs(pullRequestJobs)
}

func claimJobs(d Deps) []scheduler.Job {
	releaser := claim.NewStaleReleaser(d.Store, d.Pipeline)
	releaser.Metrics = d.Metrics
	return []scheduler.Job{{
		Name:         StaleClaimsJob,
		Every:        StaleClaimsEvery,
		RespectGrace: true,
		Run:          releaser.Run,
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

func retentionJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:  RetentionJob,
		Every: RetentionEvery,
		Run:   retention.New(d.Store, d.Pipeline, d.Settings).Run,
	}}
}

func backupJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:  BackupJob,
		Every: BackupEvery,
		Run:   d.Backups.Run,
	}}
}

func clearoutJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:         PurgeJob,
		Every:        PurgeEvery,
		RespectGrace: true,
		Run:          clearout.NewPurger(d.Store, d.Pipeline).Run,
	}}
}

func pullRequestJobs(d Deps) []scheduler.Job {
	return []scheduler.Job{{
		Name:       PullRequestSyncJob,
		Every:      PullRequestSyncEvery,
		Background: true,
		Run:        d.Pulls.RunScheduled,
	}, {
		Name:       GitHubGatewayJob,
		Every:      GitHubGatewayEvery,
		Background: true,
		Run:        d.Pulls.RunGateway,
	}}
}
