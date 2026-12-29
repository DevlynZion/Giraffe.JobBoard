package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
)

const (
	soloWait         = 30 * time.Second
	soloRetry        = 5 * time.Second
	soloPollInterval = 100 * time.Millisecond
)

var soloNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

type soloInstance struct {
	name  string
	login string
	dir   string
}

type soloState struct {
	state   string
	process instance.Process
}

type soloData struct {
	Name              string `json:"name"`
	State             string `json:"state"`
	Address           string `json:"address,omitempty"`
	PID               int    `json:"pid,omitempty"`
	StartAtSignIn     bool   `json:"start_at_sign_in"`
	DataDir           string `json:"data_dir"`
	JoinURL           string `json:"join_url,omitempty"`
	BootstrapCodeFile string `json:"bootstrap_code_file,omitempty"`
}

func newInstanceCommand(a *app) *cobra.Command {
	var name string
	group := &cobra.Command{
		Use:   "instance",
		Short: "Start, stop and check the Solo instance of this user, and start it at sign-in",
		Long: "Start, stop and check a Solo instance of this user, and start it at sign-in. An instance is a folder\n" +
			"in the per-user Solo instances folder; --name chooses it. None of these commands needs admin rights\n" +
			"or a JobBoard sign-in.",
		Example: "  jobboard instance enable\n" +
			"  jobboard instance status --json\n" +
			"  jobboard instance stop --name default",
		Args: cobra.NoArgs,
	}
	group.PersistentFlags().StringVar(&name, "name", instance.DefaultDirName, "name of the Solo instance: lower-case letters, digits and hyphens")
	add := func(use, short, long string, run func(context.Context, soloInstance, service.Manager) error) {
		group.AddCommand(&cobra.Command{
			Use: use, Short: short, Long: long, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				solo, err := findSolo(name)
				if err != nil {
					return err
				}
				manager, err := a.loginItems()
				if err != nil {
					return err
				}
				if err := run(cmd.Context(), solo, manager); err != nil {
					return err
				}
				return a.showSolo(cmd.Context(), solo, manager)
			},
		})
	}
	add("start", "Start the instance in the background",
		"Start the instance in the background and wait until it answers. The first start creates it. An enabled\n"+
			"instance starts as its login item; any other runs until it is stopped or the session ends. It\n"+
			"succeeds when the instance runs already.",
		a.startSolo)
	add("stop", "Stop the instance",
		"Ask the instance to finish the requests in flight and stop, and wait until it has. An enabled instance\n"+
			"starts again at the next sign-in. It succeeds when the instance is stopped already.",
		a.stopSolo)
	add("status", "Show whether the instance runs, its process, and whether it starts at sign-in",
		"Show whether the instance runs, its address and process ID, and whether it starts at sign-in. It\n"+
			"succeeds for a stopped instance too; with --json, state is running, stopped or not_answering (the\n"+
			"data folder is in use, but no instance answers for it).",
		func(_ context.Context, solo soloInstance, _ service.Manager) error { return solo.mustExist() })
	add("enable", "Start the instance at every sign-in, and now",
		"Register the instance as a login item of this user, so that it starts at every sign-in, and start it\n"+
			"now unless it runs already: a Scheduled Task on Windows, a LaunchAgent on macOS, a systemd user unit\n"+
			"on Linux. Run it again after the jobboard program has moved.",
		a.enableSolo)
	add("disable", "No longer start the instance at sign-in",
		"Remove the login item. A running instance keeps running, and its data stays.",
		a.disableSolo)
	return group
}

func findSolo(name string) (soloInstance, error) {
	if !soloNamePattern.MatchString(name) || !filepath.IsLocal(name) {
		return soloInstance{}, fmt.Errorf("%q cannot be the name of an instance: use up to 40 lower-case letters, digits and hyphens, starting with a letter or digit", name)
	}
	root, err := paths.SoloInstancesDir()
	if err != nil {
		return soloInstance{}, err
	}
	solo := soloInstance{name: name, login: name, dir: filepath.Join(root, name)}
	if os.Getenv(paths.HomeEnv) != "" {
		sum := sha256.Sum256([]byte(solo.dir))
		solo.login += "-" + hex.EncodeToString(sum[:4])
	}
	return solo, nil
}

func (s soloInstance) mustExist() error {
	_, err := os.Stat(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("there is no instance %q on this machine (no folder %s); jobboard instance start creates it", s.name, s.dir)
	}
	return err
}

func (s soloInstance) runArgs() []string {
	return []string{"server", "run", "--data-dir", s.dir}
}

func (s soloInstance) runCommand() string {
	return `jobboard server run --data-dir "` + s.dir + `"`
}

func (a *app) soloState(ctx context.Context, solo soloInstance) (soloState, error) {
	used, err := instance.InUse(solo.dir)
	if err != nil {
		return soloState{}, err
	}
	if !used {
		return soloState{state: hostStopped}, nil
	}
	process, found, err := instance.ReadProcess(solo.dir)
	if err != nil {
		return soloState{}, err
	}
	if found && a.answersHealth(ctx, process.Address()) {
		return soloState{state: hostRunning, process: process}, nil
	}
	return soloState{state: hostNotAnswering, process: process}, nil
}

func (a *app) answersHealth(parent context.Context, address string) bool {
	ctx, cancel := context.WithTimeout(parent, hostAnswerWait)
	defer cancel()
	opts := a.clientOptions(address)
	opts.SingleAttempt = true
	api, err := client.New(opts)
	if err != nil {
		return false
	}
	_, err = api.Health(ctx)
	return err == nil
}

func (a *app) startSolo(ctx context.Context, solo soloInstance, manager service.Manager) error {
	if err := instance.RefuseBackupFolder(solo.dir); err != nil {
		return err
	}
	deadline := time.Now().Add(a.soloWait)
	answers, err := a.waitUntilFree(ctx, solo, deadline)
	if err != nil || answers {
		return err
	}
	enabled, err := manager.Enabled(ctx, solo.login)
	if err != nil {
		return err
	}
	if !enabled {
		pid, err := a.spawnSolo(solo)
		if err != nil {
			return withPortAdvice(ctx, solo, err)
		}
		return a.waitUntilAnswering(ctx, solo, deadline, pid, nil)
	}
	return a.startLoginItem(ctx, solo, deadline, manager)
}

func (a *app) startLoginItem(ctx context.Context, solo soloInstance, deadline time.Time, manager service.Manager) error {
	start := func(ctx context.Context) error {
		if err := manager.Start(ctx, solo.login); err != nil {
			return withPortAdvice(ctx, solo, err)
		}
		return nil
	}
	if err := start(ctx); err != nil {
		return err
	}
	return a.waitUntilAnswering(ctx, solo, deadline, 0, start)
}

func (a *app) waitUntilFree(ctx context.Context, solo soloInstance, deadline time.Time) (answers bool, err error) {
	err = a.pollSolo(ctx, deadline, noAnswer(ctx, solo), func(ctx context.Context) (bool, error) {
		now, err := a.soloState(ctx, solo)
		answers = now.state == hostRunning
		return err == nil && now.state != hostNotAnswering, err
	})
	return answers, err
}

func (a *app) spawnSolo(solo soloInstance) (int, error) {
	program, err := a.program()
	if err != nil {
		return 0, fmt.Errorf("find the jobboard program: %w", err)
	}
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, identity.TokenEnv)
	})
	pid, err := a.spawnServer(program, solo.runArgs(), env)
	if err != nil {
		return 0, fmt.Errorf("start the instance: %w", err)
	}
	return pid, nil
}

func (a *app) waitUntilAnswering(ctx context.Context, solo soloInstance, deadline time.Time, pid int, startAgain func(context.Context) error) error {
	retryAt := time.Now().Add(a.soloRetry)
	return a.pollSolo(ctx, deadline, noAnswer(ctx, solo), func(ctx context.Context) (bool, error) {
		process, found, err := instance.ReadProcess(solo.dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		if found && a.answersHealth(ctx, process.Address()) {
			return true, nil
		}
		if startAgain != nil && !time.Now().Before(retryAt) {
			start := startAgain
			startAgain = nil
			used, err := instance.InUse(solo.dir)
			if err != nil || used {
				return false, err
			}
			return false, start(ctx)
		}
		if pid == 0 {
			return false, nil
		}
		if _, err := proc.StartTime(pid); !errors.Is(err, proc.ErrNotRunning) {
			return false, nil
		}
		used, err := instance.InUse(solo.dir)
		if err == nil && !used {
			err = errors.New("the instance stopped while it was starting; " + startAdvice(ctx, solo))
		}
		return false, err
	})
}

func noAnswer(ctx context.Context, solo soloInstance) func() string {
	return func() string { return "the instance did not answer in time; " + startAdvice(ctx, solo) }
}

func startAdvice(ctx context.Context, solo soloInstance) string {
	if advice, taken := portAdvice(ctx, solo); taken {
		return advice
	}
	return "to see why, run: " + solo.runCommand()
}

func withPortAdvice(ctx context.Context, solo soloInstance, err error) error {
	if advice, taken := portAdvice(ctx, solo); taken {
		return fmt.Errorf("%w; %s", err, advice)
	}
	return err
}

func portAdvice(ctx context.Context, solo soloInstance) (string, bool) {
	port, taken := instance.PortTakenByOther(ctx, solo.dir)
	if !taken {
		return "", false
	}
	return fmt.Sprintf("another program listens on port %d, which this instance is set to use: run %s --port 0 once, which picks a free port and keeps it for later starts, "+
		"stop it with Ctrl+C, then start the instance again", port, solo.runCommand()), true
}

func (a *app) stopSolo(ctx context.Context, solo soloInstance, _ service.Manager) error {
	if err := solo.mustExist(); err != nil {
		return err
	}
	used, err := instance.InUse(solo.dir)
	if err != nil || !used {
		return err
	}
	process, found, err := instance.ReadProcess(solo.dir)
	if err != nil {
		return err
	}
	if !found {
		return &client.Error{Code: contract.ConnectionError, Message: "the data folder is in use, but no instance serves it yet or any more; " +
			"it may be starting or stopping, or a backup or restore may be running; try again in a moment"}
	}
	started := process.StartedAt
	var startErr error
	if started.IsZero() {
		started, startErr = a.startTime(process.PID)
	}
	if err := instance.RequestStop(solo.dir); err != nil {
		return err
	}
	late := func() string { return fmt.Sprintf("the instance (process %d) did not stop in time", process.PID) }
	return a.pollSolo(ctx, time.Now().Add(a.soloWait), late, func(context.Context) (bool, error) {
		used, err := instance.InUse(solo.dir)
		if err != nil || used {
			return false, err
		}
		return startErr != nil || !proc.Alive(process.PID, started), nil
	})
}

func (a *app) enableSolo(ctx context.Context, solo soloInstance, manager service.Manager) error {
	if err := instance.RefuseBackupFolder(solo.dir); err != nil {
		return err
	}
	deadline := time.Now().Add(a.soloWait)
	now, err := a.soloState(ctx, solo)
	if err != nil {
		return err
	}
	program, err := a.program()
	if err != nil {
		return fmt.Errorf("find the jobboard program: %w", err)
	}
	item := service.Item{Name: solo.login, Program: program, Args: solo.runArgs()}
	if err := manager.Enable(ctx, item, now.state == hostStopped); err != nil {
		err = withPortAdvice(ctx, solo, err)
		if enabled, lookErr := manager.Enabled(ctx, solo.login); lookErr == nil && enabled {
			return fmt.Errorf("%w; the instance is still set to start at sign-in", err)
		}
		return err
	}
	switch now.state {
	case hostRunning:
		return nil
	case hostStopped:
		err = a.waitUntilAnswering(ctx, solo, deadline, 0, nil)
	default:
		var answers bool
		answers, err = a.waitUntilFree(ctx, solo, deadline)
		if err == nil && !answers {
			err = a.startLoginItem(ctx, solo, deadline, manager)
		}
	}
	if err != nil {
		return fmt.Errorf("the instance is set to start at sign-in, but %w", err)
	}
	return nil
}

func (a *app) disableSolo(ctx context.Context, solo soloInstance, manager service.Manager) error {
	enabled, err := manager.Enabled(ctx, solo.login)
	if err != nil || !enabled {
		return err
	}
	used, err := instance.InUse(solo.dir)
	if err != nil {
		return err
	}
	return manager.Disable(ctx, solo.login, used)
}

func (a *app) pollSolo(parent context.Context, deadline time.Time, late func() string, done func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	ticker := time.NewTicker(soloPollInterval)
	defer ticker.Stop()
	for {
		if ok, err := done(ctx); ok || (err != nil && ctx.Err() == nil) {
			return err
		}
		select {
		case <-ctx.Done():
			if parent.Err() != nil {
				return parent.Err()
			}
			return &client.Error{Code: contract.ConnectionError, Message: late()}
		case <-ticker.C:
		}
	}
}

func (a *app) showSolo(ctx context.Context, solo soloInstance, manager service.Manager) error {
	now, err := a.soloState(ctx, solo)
	if err != nil {
		return err
	}
	enabled, err := manager.Enabled(ctx, solo.login)
	if err != nil {
		return err
	}
	data := soloData{Name: solo.name, State: now.state, PID: now.process.PID, StartAtSignIn: enabled, DataDir: solo.dir}
	if now.process.Port > 0 {
		data.Address = now.process.Address()
	}
	if now.state == hostRunning {
		_, pending, err := instance.ReadBootstrapCode(solo.dir)
		if err != nil {
			return err
		}
		if pending {
			data.JoinURL, data.BootstrapCodeFile = instance.JoinURL(now.process.Port), instance.BootstrapCodePath(solo.dir)
		}
	}
	return a.out.Message(describeSolo(data), data)
}

func describeSolo(d soloData) string {
	state := "not running"
	switch d.State {
	case hostRunning:
		state = fmt.Sprintf("running at %s (process %d)", d.Address, d.PID)
	case hostNotAnswering:
		state = "the data folder is in use, but no instance answers; it may be starting or stopping, or a backup or restore may be running"
	}
	atSignIn := "no"
	if d.StartAtSignIn {
		atSignIn = "yes"
	}
	text := fmt.Sprintf("%s: %s\nstarts at sign-in: %s\ndata folder: %s", d.Name, state, atSignIn, d.DataDir)
	if d.JoinURL != "" {
		text += fmt.Sprintf("\nfirst administrator: open %s with the code in %s", d.JoinURL, d.BootstrapCodeFile)
	}
	return text
}
