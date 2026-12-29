package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/service"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/userpath"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/tui"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/update"
)

type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

type globalFlags struct {
	instance string
	token    string
	board    string
}

type app struct {
	info        BuildInfo
	in          io.Reader
	out         *output.Printer
	openBrowser func(link string) error
	interrupts  func(context.Context) (context.Context, context.CancelFunc)
	signInWait  time.Duration
	flags       globalFlags
	tokenGiven  func() bool
	boardGiven  func() bool
	workDir     func() (string, error)
	environ     func() map[string]string
	interactive func() bool
	stdoutTerm  func() bool
	goos        string
	worktree    func(root string) identity.Worktree
	openCreds   func() (credstore.Store, error)
	now         func() time.Time
	checkout    func(root string) checkout
	caller      func(env map[string]string) (client.ClaimOptions, error)
	spawnHelper func(helper.Session) error
	loginItems  func() (service.Manager, error)
	program     func() (string, error)
	spawnServer func(exe string, args, env []string) (int, error)
	soloWait    time.Duration
	soloRetry   time.Duration
	startTime   func(pid int) (time.Time, error)
	helperTest  func(context.Context) error
	templates   func() ([]repoinit.Template, error)
	connected   *client.Client
	agentTree   string
	runTUI      func(context.Context, tui.Options) error
	releases    *update.Source
	leavePath   func(folder string) (bool, error)

	singleAttempt bool
}

func newApp(info BuildInfo, stdout, stderr io.Writer) *app {
	return &app{
		info:        info,
		in:          os.Stdin,
		out:         output.New(stdout, stderr),
		openBrowser: openBrowser,
		interrupts:  untilInterrupted,
		signInWait:  signInWait,
		tokenGiven:  func() bool { return false },
		boardGiven:  func() bool { return false },
		workDir:     os.Getwd,
		environ:     environment,
		interactive: identity.InteractiveTerminal,
		stdoutTerm:  identity.OutputTerminal,
		goos:        runtime.GOOS,
		worktree:    gitWorktree,
		openCreds:   credstore.Open,
		now:         time.Now,
		checkout:    gitCheckout,
		caller:      agentProcess,
		spawnHelper: helper.SpawnHelper,
		loginItems:  service.Open,
		program:     os.Executable,
		spawnServer: proc.SpawnDetached,
		soloWait:    soloWait,
		soloRetry:   soloRetry,
		startTime:   proc.StartTime,
		helperTest:  helper.SelfTest,
		templates:   repoinit.Templates,
		runTUI:      tui.Run,
		releases:    update.NewSource(),
		leavePath:   userpath.Remove,
	}
}

func Run(info BuildInfo, args []string, stdout, stderr io.Writer) int {
	a := newApp(info, stdout, stderr)
	return a.run(a.rootCommand(stdout, stderr), args)
}

func NewRootCommand(info BuildInfo, stdout, stderr io.Writer) *cobra.Command {
	return newApp(info, stdout, stderr).rootCommand(stdout, stderr)
}

func (a *app) run(root *cobra.Command, args []string) int {
	root.SetArgs(args)
	ran, err := root.ExecuteC()
	exit := 0
	if err != nil {
		a.out.JSON = a.out.JSON || asksForJSON(args)
		exit = a.out.Failure(err)
	}
	a.versionNotice(err)
	if err == nil {
		a.updateNotice(ran)
	}
	return exit
}

func (a *app) rootCommand(stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "jobboard",
		Short:         "Giraffe.JobBoard: a task board for people and AI agents",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			a.in = cmd.InOrStdin()
			a.out.ASCII = a.stdoutTerm() && !showsUnicode(a.goos, a.environ())
			return a.checkAtRisk(cmd)
		},
	}
	root.SetOut(stdout)
	root.SetErr(stderr)
	flags := root.PersistentFlags()
	flags.BoolVar(&a.out.JSON, "json", false, "print one JSON object instead of text")
	flags.BoolVar(&a.out.Quiet, "quiet", false, "leave out notices; results and errors are still printed")
	flags.StringVar(&a.flags.instance, "instance", "", "name of the connected instance to use (default: the repository's, else the only one)")
	flags.StringVar(&a.flags.token, "token", "", "account token to use (default: "+identity.TokenEnv+", else the worktree's agent or, in a terminal, the signed-in human)")
	flags.StringVar(&a.flags.board, flagBoard, "", "key of the board to use (default: the repository's)")
	a.tokenGiven = func() bool { return flags.Changed("token") }
	a.boardGiven = func() bool { return flags.Changed(flagBoard) }
	root.AddCommand(newVersionCommand(a))
	root.AddCommand(newContractCommand(a))
	root.AddCommand(newConnectCommand(a))
	root.AddCommand(newDisconnectCommand(a))
	root.AddCommand(newLoginCommand(a))
	root.AddCommand(newLogoutCommand(a))
	root.AddCommand(newPingCommand(a))
	root.AddCommand(newWhoAmICommand(a))
	root.AddCommand(newEnrollCommand(a))
	root.AddCommand(newTicketCommand(a))
	root.AddCommand(newTicketShowCommand(a))
	root.AddCommand(newTicketListCommand(a))
	root.AddCommand(newEpicCommand(a))
	root.AddCommand(newClaimNextCommand(a))
	root.AddCommand(newNextCommand(a))
	root.AddCommand(newClaimCommand(a))
	root.AddCommand(newReleaseCommand(a))
	root.AddCommand(newHeartbeatCommand(a))
	root.AddCommand(newTakeoverCommand(a))
	root.AddCommand(newReviewCommand(a))
	root.AddCommand(newReviewNextCommand(a))
	root.AddCommand(newApproveCommand(a))
	root.AddCommand(newRequestChangesCommand(a))
	root.AddCommand(newCommentCommand(a))
	root.AddCommand(newSubtaskCommand(a))
	root.AddCommand(newLabelCommand(a))
	root.AddCommand(newLinkCommand(a))
	root.AddCommand(newPRCommand(a))
	root.AddCommand(newGitHubCommand(a))
	root.AddCommand(newDepCommand(a))
	root.AddCommand(newAccountCommand(a))
	root.AddCommand(newInviteCommand(a))
	root.AddCommand(newEnrollmentCommand(a))
	root.AddCommand(newTokenCommand(a))
	root.AddCommand(newTriageCommand(a))
	root.AddCommand(newSettingsCommand(a))
	root.AddCommand(newCatalogueCommand(a))
	root.AddCommand(newBoardCommand(a))
	root.AddCommand(newClearoutCommand(a))
	root.AddCommand(newHistoryCommand(a))
	root.AddCommand(newRedactCommand(a))
	root.AddCommand(newSecurityLogCommand(a))
	root.AddCommand(withoutUpdateCheck(newServerCommand(a)))
	root.AddCommand(newInstanceCommand(a))
	root.AddCommand(newInitCommand(a))
	root.AddCommand(newDoctorCommand(a))
	root.AddCommand(newRepoCommand(a))
	root.AddCommand(newTUICommand(a))
	root.AddCommand(newUpgradeCommand(a))
	root.AddCommand(newUninstallCommand(a))
	root.AddCommand(newHeartbeatHelperCommand(a))
	root.InitDefaultCompletionCmd()
	if completion, _, err := root.Find([]string{"completion"}); err == nil {
		withoutUpdateCheck(completion)
	}
	a.requireSubcommands(root)
	return root
}

func (a *app) requireSubcommands(cmd *cobra.Command) {
	if !cmd.HasSubCommands() {
		return
	}
	for _, sub := range cmd.Commands() {
		a.requireSubcommands(sub)
	}
	if cmd.Runnable() {
		return
	}
	if cmd.HasParent() {
		cmd.Args = cobra.NoArgs
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if a.out.JSON {
			return fmt.Errorf("subcommand required: run %q for the list", cmd.CommandPath()+" --help")
		}
		return cmd.Help()
	}
}

func asksForJSON(args []string) bool {
	if i := slices.Index(args, "--"); i >= 0 {
		args = args[:i]
	}
	return slices.ContainsFunc(args, func(arg string) bool {
		value, ok := strings.CutPrefix(arg, "--json=")
		if !ok {
			return arg == "--json"
		}
		on, err := strconv.ParseBool(value)
		return err == nil && on
	})
}
