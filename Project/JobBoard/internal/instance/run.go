package instance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/invite"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/recovery"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/web"
)

const DefaultShutdownTimeout = 10 * time.Second

var (
	ErrTeamOnHold     = errors.New("the Team profile is on hold: only the solo profile can run for now")
	ErrUnknownProfile = errors.New("unknown profile: use solo")
	ErrNoDataDir      = errors.New("no instance data folder given")
	ErrBackupFolder   = errors.New("this folder is a backup, not an instance data folder")
)

type Config struct {
	DataDir         string
	Port            *int
	Profile         string
	Name            string
	AppVersion      string
	Stdout          io.Writer
	Logger          *slog.Logger
	ShutdownTimeout time.Duration
	Ready           func(Running)

	eventStreams api.EventStreamOptions
}

type Running struct {
	DataDir string
	Profile string
	Addrs   []net.Addr
	Port    int
}

type clockSource struct {
	now   func() time.Time
	ticks <-chan time.Time
}

type Deps struct {
	Store     *store.Store
	Clock     *instancesvc.Service
	Pipeline  *write.Pipeline
	Catalogue *catalogue.Service
	Tickets   *ticket.Service
	Tokens    *token.Service
	Settings  *settings.Service
	Backups   *backup.Service
	Events    *events.Hub
	Metrics   *metrics.Registry
	GitHub    *github.Client
	Pulls     *pullrequest.Service
	Logger    *slog.Logger
}

var (
	jobsMu       sync.Mutex
	jobFactories []func(Deps) []scheduler.Job
)

func RegisterJobs(fn func(Deps) []scheduler.Job) {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	jobFactories = append(jobFactories, fn)
}

func registeredJobs() []func(Deps) []scheduler.Job {
	jobsMu.Lock()
	defer jobsMu.Unlock()
	return append([]func(Deps) []scheduler.Job(nil), jobFactories...)
}

func Run(ctx context.Context, cfg Config) (err error) {
	logger := cfg.Logger
	if logger == nil {
		logger = api.NewLogger(os.Stderr, false)
	}
	stdout := cfg.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}

	dataDir, err := prepareDataDir(cfg, logger)
	if err != nil {
		return err
	}
	unlock, err := lockDataDir(ctx, dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	file, err := prepareFile(cfg, dataDir)
	if err != nil {
		return err
	}

	upgrade := backup.NewPreUpgrade(dataDir, file.Paths.Backups)
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: cfg.AppVersion, BeforeUpgrade: upgrade.Take})
	if err != nil {
		return err
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("instance: close stores: %w", cerr))
		}
	}()

	source, err := newClockSource(logger)
	if err != nil {
		return err
	}
	clk := instancesvc.New(st)
	clk.Now = source.now
	started, err := clk.Init(ctx, instancesvc.ProfileSolo, instanceName(cfg.Name, dataDir))
	if err != nil {
		return err
	}
	if started.Created {
		_, printErr := fmt.Fprintf(stdout, "Bootstrap code (shown once, on first start only): %s\n", started.BootstrapCode)
		writeErr := WriteBootstrapCode(dataDir, started.BootstrapCode)
		switch {
		case printErr != nil && writeErr != nil:
			return errors.Join(fmt.Errorf("instance: print bootstrap code: %w", printErr), writeErr)
		case printErr != nil:
			return fmt.Errorf("instance: print bootstrap code (it is saved in %s): %w", BootstrapCodePath(dataDir), printErr)
		case writeErr != nil:
			return fmt.Errorf("%w; the bootstrap code was printed above, keep it to make the first administrator", writeErr)
		}
	}
	if !started.RestoredAt.IsZero() {
		_, err := fmt.Fprintf(stdout, "Instance restored at %s from a backup. Changes made after that backup are lost.\n", started.RestoredAt.Local().Format(time.RFC3339))
		if err != nil {
			return fmt.Errorf("instance: print the restore: %w", err)
		}
	}
	bootstrapPending := clk.BootstrapPendingAtInit()
	if !bootstrapPending {
		if err := RemoveBootstrapCode(dataDir); err != nil {
			return err
		}
	}

	pipeline := write.New(st, time.Now)
	reapplied, err := epochs(st, pipeline).Reapply(ctx)
	if err != nil {
		return err
	}
	if reapplied != (instancesvc.Reapplied{}) {
		logger.Warn("completed security changes that had not reached the task store", "credentials", reapplied.Credentials, "accounts", reapplied.Accounts)
	}
	hub := events.NewHub(events.HubOptions{Logger: logger})
	hub.Attach(pipeline)
	waiters := events.NewWaiters(st, logger)
	waiters.Attach(pipeline)
	cat := catalogue.New(st, pipeline)
	merged, err := cat.MergeBuiltin(ctx)
	if err != nil {
		return fmt.Errorf("instance: merge built-in AI catalogue: %w", err)
	}
	if merged != (catalogue.MergeResult{}) {
		logger.Info("built-in AI catalogue merged", "result", merged)
	}

	values := settings.New(st, pipeline)
	limiter, err := rateLimiter(ctx, values, file.Profile)
	if err != nil {
		return err
	}
	registry := metrics.NewRegistry(time.Now)
	failures := registry.CountFailures(limiter)
	tokens := token.NewService(st, clk.NowITime)
	tokens.Failures = failures
	tickets := ticket.New(st, pipeline, clk.NowITime)
	claims := claim.New(st, pipeline, tickets, clk.NowITime)
	claims.WaitWith(waiters)
	claims.Metrics = registry
	stepUps := stepup.New(st)
	values.ConfirmWith(stepUps)
	cat.ConfirmWith(stepUps)
	backups := backup.New(st, pipeline, stepUps, dataDir, file.Paths.Backups)
	backups.Logger = logger
	if err := errors.Join(backups.RecordPreUpgrades(ctx, upgrade.Taken()), backups.Recover(ctx)); err != nil {
		return err
	}
	gitHub := github.New(st, values, gitHubCredential(dataDir))
	gitHub.Logger = logger
	pulls := pullrequest.New(st, pipeline)
	pulls.GitHub, pulls.Budget = gitHub, gitHub.Budget
	pulls.Limiter = limiter
	pulls.Logger = logger
	pulls.WaitWith(waiters)
	deps := Deps{Store: st, Clock: clk, Pipeline: pipeline, Catalogue: cat, Tickets: tickets, Tokens: tokens, Settings: values, Backups: backups, Events: hub, Metrics: registry, GitHub: gitHub, Pulls: pulls, Logger: logger}

	sched := scheduler.New(clk)
	sched.Now = source.now
	sched.Ticks = source.ticks
	sched.Logger = logger
	for _, factory := range registeredJobs() {
		for _, job := range factory(deps) {
			if err := sched.Register(job); err != nil {
				return err
			}
		}
	}
	if err := sched.Start(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	defer func() {
		if serr := sched.Stop(context.Background()); serr != nil {
			err = errors.Join(err, fmt.Errorf("instance: stop scheduler: %w", serr))
		}
	}()

	sessions := session.NewService(st, clk.NowITime)
	sessions.Failures = failures
	sessions.Logger = logger
	passkeys := passkey.New(st, sessions)
	passkeys.Failures = failures
	passkeys.Logger = logger
	passkeys.Lockout = limiter
	passkeys.Pipeline = pipeline
	passkeys.BootstrapUsed = func() {
		if err := RemoveBootstrapCode(dataDir); err != nil {
			logger.Warn("could not remove the used bootstrap code file", "path", BootstrapCodePath(dataDir), "error", err)
		}
	}
	boards := board.New(st, pipeline, stepUps)
	boards.Repositories = gitHub
	httpDeps := apiDeps(events.NewFeed(st, hub), stepUps, boards, tickets, file.Listen.Port)
	httpDeps.Epics = epic.New(st, pipeline, tickets, stepUps)
	issueImports := issueimport.New(st, pipeline, stepUps, tickets)
	issueImports.GitHub, issueImports.Budget = gitHub, gitHub.Budget
	httpDeps.IssueImports = issueImports
	httpDeps.Passkeys = passkeys
	httpDeps.WebSessions = sessions
	httpDeps.Tokens = tokens
	httpDeps.EventStreams = cfg.eventStreams
	httpDeps.Redactions = redact.New(st, pipeline, stepUps)
	httpDeps.Claims = claims
	httpDeps.Reviews = review.New(claims)
	httpDeps.AgentSessions = claim.NewSessions(st, pipeline, clk.NowITime)
	invitations := invite.New(st, pipeline, stepUps)
	httpDeps.Invitations = invitations
	cliSignIns := clisignin.New(st, tokens)
	cliSignIns.Limiter = limiter
	cliSignIns.Lockout = limiter
	cliSignIns.Failures = failures
	httpDeps.CLISignIns = cliSignIns
	recoveries := recovery.New(st, pipeline, stepUps)
	httpDeps.Recoveries = recoveries
	enrollments := enroll.New(st, pipeline, stepUps, tokens)
	enrollments.Limiter = limiter
	enrollments.Lockout = limiter
	enrollments.Failures = failures
	enrollments.Metrics = registry
	httpDeps.Enrollments = enrollments
	httpDeps.Accounts = account.NewAdmin(st, pipeline, stepUps)
	httpDeps.AccountTokens = account.NewTokens(st, pipeline, tokens, stepUps)
	httpDeps.IdleAgents = account.NewIdle(st, pipeline, stepUps, clk.NowITime)
	httpDeps.SecurityLog = securitylog.New(st)
	httpDeps.Activity = activity.New(st)
	httpDeps.Backups = backups
	httpDeps.Settings = values
	httpDeps.Catalogue = cat
	httpDeps.Maintenance = instancesvc.NewMaintenance(st, pipeline, stepUps)
	httpDeps.Maintenance.GitHubConfigured = func() bool { return gitHubConfigured(dataDir) }
	httpDeps.Clearouts = clearout.New(st, pipeline, stepUps, backups, clk.NowITime)
	measures := metrics.NewService(st, registry)
	measures.Logger = logger
	measures.Waiting = waiters
	httpDeps.Metrics = measures
	httpDeps.PullRequests = pulls
	pages, err := web.New()
	if err != nil {
		return err
	}
	srv, err := api.New(api.Options{
		Host:          file.Listen.Host,
		Port:          file.Listen.Port,
		Logger:        logger,
		Authenticator: api.NewAuthenticator(tokens, sessions),
		RateLimiter:   limiter,
		Deps:          httpDeps,
		Routes:        []func(*api.Router){pages.Routes},
	})
	if err != nil {
		return err
	}
	if port := srv.Port(); port != file.Listen.Port {
		file.Listen.Port = port
		if err := WriteFile(dataDir, file); err != nil {
			return errors.Join(err, srv.Close())
		}
	}
	stepUps.BaseURL = passkey.LocalOrigin(srv.Port())
	passkeys.Origins = []string{passkey.LocalOrigin(srv.Port())}
	invitations.BaseURL = passkey.LocalOrigin(srv.Port())
	cliSignIns.BaseURL = passkey.LocalOrigin(srv.Port())
	recoveries.BaseURL = passkey.LocalOrigin(srv.Port())
	if bootstrapPending {
		if _, err := fmt.Fprintf(stdout, "First administrator: open %s\n", JoinURL(srv.Port())); err != nil {
			return errors.Join(fmt.Errorf("instance: print join link: %w", err), srv.Close())
		}
	}

	if err := writeProcess(dataDir, srv.Port()); err != nil {
		return errors.Join(err, srv.Close())
	}
	defer func() { err = errors.Join(err, clearProcess(dataDir)) }()
	watchCtx, stopWatching := context.WithCancel(ctx)
	defer stopWatching()
	stopRequested := watchStopRequest(watchCtx, dataDir)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve() }()
	logger.Info("instance started", "data_dir", dataDir, "profile", file.Profile, "port", srv.Port())
	if cfg.Ready != nil {
		cfg.Ready(Running{DataDir: dataDir, Profile: file.Profile, Addrs: srv.Addrs(), Port: srv.Port()})
	}

	select {
	case err := <-serveErr:
		if err == nil {
			err = errors.New("stopped unexpectedly")
		}
		return fmt.Errorf("instance: http server: %w", err)
	case <-ctx.Done():
	case <-stopRequested:
		logger.Info("stop requested")
	}
	logger.Info("instance stopping")
	timeout := cfg.ShutdownTimeout
	if timeout <= 0 {
		timeout = DefaultShutdownTimeout
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if serr := srv.Shutdown(shutdownCtx); serr != nil {
		logger.Warn("in-flight requests did not finish in time; closing connections, and the stores close once running queries end", "timeout", timeout, "error", serr)
		_ = srv.Close()
	}
	if serr := <-serveErr; serr != nil {
		return fmt.Errorf("instance: http server: %w", serr)
	}
	logger.Info("instance stopped")
	return nil
}

func prepareDataDir(cfg Config, logger *slog.Logger) (string, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return "", ErrNoDataDir
	}
	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return "", fmt.Errorf("instance: data folder %q: %w", cfg.DataDir, err)
	}
	if err := checkProfile(cfg.Profile); err != nil {
		return "", err
	}
	if err := RefuseBackupFolder(dataDir); err != nil {
		return "", err
	}
	if err := makeOwnerOnlyDir(dataDir, logger); err != nil {
		return "", fmt.Errorf("instance: create data folder: %w", err)
	}
	if err := makeOwnerOnlyDir(filepath.Join(dataDir, SecretsDirName), logger); err != nil {
		return "", fmt.Errorf("instance: create secrets folder: %w", err)
	}
	return dataDir, nil
}

func prepareFile(cfg Config, dataDir string) (File, error) {
	file, found, err := ReadFile(dataDir)
	if err != nil {
		return File{}, err
	}
	if found {
		if err := checkProfile(file.Profile); err != nil {
			return File{}, fmt.Errorf("instance: %s: %w", FileName, err)
		}
	} else {
		file.Listen = Listen{Host: DefaultHost, Port: DefaultPort}
	}
	paths, err := instancePaths(dataDir, file)
	if err != nil {
		return File{}, err
	}
	file.Paths = paths
	file.Profile = instancesvc.ProfileSolo
	if file.Listen.Host == "" {
		file.Listen.Host = DefaultHost
	}
	if cfg.Port != nil {
		file.Listen.Port = *cfg.Port
	}
	if file.Listen.Port < 0 || file.Listen.Port > 65535 {
		return File{}, fmt.Errorf("instance: port %d is out of range", file.Listen.Port)
	}
	if _, err := api.LoopbackHosts(file.Listen.Host); err != nil {
		return File{}, err
	}
	if err := WriteFile(dataDir, file); err != nil {
		return File{}, err
	}
	return file, nil
}

func checkProfile(profile string) error {
	switch strings.ToLower(strings.TrimSpace(profile)) {
	case "", instancesvc.ProfileSolo:
		return nil
	case instancesvc.ProfileTeam:
		return ErrTeamOnHold
	default:
		return fmt.Errorf("%w: %q", ErrUnknownProfile, profile)
	}
}

func instanceName(name, dataDir string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	return filepath.Base(dataDir)
}

func rateLimiter(ctx context.Context, s *settings.Service, profile string) (*api.RateLimiter, error) {
	perAccount, err := s.Int(ctx, 0, settings.RateLimitPerAccount)
	if err != nil {
		return nil, fmt.Errorf("instance: read %s: %w", settings.RateLimitPerAccount, err)
	}
	global, err := s.Int(ctx, 0, settings.RateLimitGlobal)
	if err != nil {
		return nil, fmt.Errorf("instance: read %s: %w", settings.RateLimitGlobal, err)
	}
	return api.NewRateLimiter(api.ProfileRateLimits(profile).WithPerMinute(perAccount, global)), nil
}

func apiDeps(feed *events.Feed, stepUps *stepup.Service, boards *board.Service, tickets *ticket.Service, port int) api.Deps {
	deps := api.Deps{Events: feed, StepUps: stepUps, Boards: boards, Tickets: tickets}
	if port > 0 {
		deps.Origins = api.LoopbackOrigins(port)
	}
	return deps
}
