package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

const (
	notByBoard  = "the command changes the files of this repository, not a board"
	notCommit   = "Nothing was committed: look at the changes and commit them"
	confirmPlan = "Make these changes? Files changed by hand are asked about one by one"
)

var (
	printableKey    = regexp.MustCompile(`^[A-Z]{2,6}$`)
	worktreeFolders = []string{repositoryFolder + "/local", ".claude/worktrees"}
)

type repoChange struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

type repoChanges struct {
	Changes []repoChange `json:"changes"`
	Left    []string     `json:"left"`
	Kept    []string     `json:"kept"`
}

type repoUpgradeData struct {
	Version         string `json:"version"`
	PreviousVersion string `json:"previous_version"`
	repoChanges
}

type repoRemoveData struct {
	Board string `json:"board,omitempty"`
	repoChanges
}

func newRepoCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repo",
		Short: "Update or remove the agent integration in this repository",
	}
	cmd.AddCommand(newRepoUpgradeCommand(a))
	cmd.AddCommand(newRepoRemoveCommand(a))
	return cmd
}

func newRepoUpgradeCommand(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Bring this repository's agent integration to the version of this jobboard, with a preview",
		Long: "Show what changes in the managed files and sections of this repository, and change them once you confirm.\n" +
			"What was changed by hand is shown as a diff and asked about one by one. Without a terminal the command\n" +
			"needs --yes, which leaves everything that was changed by hand as it is. Nothing is committed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseBoard(cmd, notByBoard); err != nil {
				return err
			}
			return repoFailure(a.upgradeRepo(cmd, yes))
		},
	}
	addRepoYes(cmd, &yes)
	return cmd
}

func newRepoRemoveCommand(a *app) *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "remove",
		Short: "Remove the agent integration from this repository, with a preview",
		Long: "Show which managed files and sections would be removed from this repository, and remove them once you\n" +
			"confirm. Your own files and text stay. What was changed by hand is shown as a diff and asked about one by\n" +
			"one. Without a terminal the command needs --yes, which leaves everything that was changed by hand as it is.\n" +
			"Nothing is committed, and the board on the instance is not changed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseBoard(cmd, notByBoard); err != nil {
				return err
			}
			return repoFailure(a.removeRepo(cmd, yes))
		},
	}
	addRepoYes(cmd, &yes)
	return cmd
}

func addRepoYes(cmd *cobra.Command, yes *bool) {
	cmd.Flags().BoolVar(yes, "yes", false, "make the changes without asking, except to what was changed by hand")
}

func (a *app) upgradeRepo(cmd *cobra.Command, yes bool) error {
	root, templates, err := a.integrationHere()
	if err != nil {
		return err
	}
	found, err := repoinit.CheckIntegration(root, templates, a.info.Version)
	if err != nil {
		return err
	}
	switch found.State {
	case repoinit.IntegrationAbsent:
		return invalidInput("", `JobBoard is not set up in this repository; set it up with "jobboard init"`)
	case repoinit.IntegrationNewer:
		return &client.Error{Code: contract.Conflict, Message: fmt.Sprintf(
			"nothing changed: the integration has version %s, which is newer than this jobboard %s; upgrade jobboard on this machine", found.Version, a.info.Version)}
	}
	data := repoUpgradeData{Version: a.info.Version, PreviousVersion: found.Version}
	if found.Upgrade.Empty() {
		data.repoChanges = changesOf(found.Upgrade, nil)
		return a.out.Message("The integration files are up to date, version "+data.Version, data)
	}
	plan, left, err := a.applyRepoPlan(cmd, found.Upgrade, yes)
	if err != nil {
		return err
	}
	done := "Updated the integration files to version " + data.Version
	if slices.Contains(left, repoinit.ConfigPath) {
		data.Version = found.Version
		done = "Updated the integration files, but the configuration still names version " + data.Version
	}
	data.repoChanges = changesOf(plan, left)
	return a.out.Message(data.text(done), data)
}

func (a *app) removeRepo(cmd *cobra.Command, yes bool) error {
	root, templates, err := a.integrationHere()
	if err != nil {
		return err
	}
	config, _, err := repoinit.ReadConfig(root)
	if err != nil {
		return err
	}
	plan, err := repoinit.PlanRemove(root, templates)
	if err != nil {
		return err
	}
	data := repoRemoveData{Board: config.Board}
	if plan.Empty() {
		data.repoChanges = changesOf(plan, nil)
		return a.out.Message("Nothing to remove: JobBoard is not set up in this repository", data)
	}
	plan, left, err := a.applyRepoPlan(cmd, plan, yes)
	if err != nil {
		return err
	}
	data.repoChanges = changesOf(plan, left)
	for _, folder := range worktreeFolders {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(folder))); err == nil && data.changed(".gitignore") {
			a.out.Warning(folder + " is still there, with the worktrees that agents use on this machine, and git no longer ignores it")
		}
	}
	done := "Removed the integration from this repository"
	if len(left) > 0 {
		done = "Removed the rest of the integration from this repository"
	}
	return a.out.Message(data.text(done)+"\n"+archiveHint(config), data)
}

func (a *app) integrationHere() (string, []repoinit.Template, error) {
	dir, err := a.workDir()
	if err != nil {
		return "", nil, err
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return "", nil, invalidInput("", "this folder is not in a git repository")
	}
	templates, err := a.templates()
	return root, templates, err
}

func (a *app) applyRepoPlan(cmd *cobra.Command, plan repoinit.Plan, yes bool) (repoinit.Plan, []string, error) {
	a.out.Prompt(plan.Preview())
	if !yes && !a.interactive() {
		return repoinit.Plan{}, nil, invalidInput("yes", "nothing changed: confirm the changes in a terminal, or pass --yes")
	}
	ask := func(string) bool { return false }
	if !yes {
		in := bufio.NewReader(cmd.InOrStdin())
		ask = func(question string) bool { return a.ask(in, question) }
		if !ask(confirmPlan) {
			return repoinit.Plan{}, nil, errors.New("nothing changed: the changes were not confirmed")
		}
	}
	return applyConfirmed(plan, ask)
}

func applyConfirmed(plan repoinit.Plan, ask func(string) bool) (repoinit.Plan, []string, error) {
	var confirmed, left []string
	for _, op := range plan.NeedsConfirmation() {
		if ask(conflictQuestion(op)) {
			confirmed = append(confirmed, op.Path)
		} else {
			left = append(left, op.Path)
		}
	}
	plan, err := plan.Without(left...)
	if err != nil {
		return repoinit.Plan{}, nil, err
	}
	return plan, left, plan.Apply(confirmed...)
}

func conflictQuestion(op repoinit.Operation) string {
	switch op.Action {
	case repoinit.ActionRemove:
		return fmt.Sprintf("Remove your version of %s?", op.Path)
	case repoinit.ActionRemoveSection:
		return fmt.Sprintf("Remove your version of the JobBoard section in %s?", op.Path)
	}
	return fmt.Sprintf("Replace your version of %s?", op.Path)
}

func changesOf(plan repoinit.Plan, left []string) repoChanges {
	data := repoChanges{Changes: []repoChange{}, Left: append([]string{}, left...), Kept: append([]string{}, plan.Kept...)}
	for _, op := range plan.Operations {
		data.Changes = append(data.Changes, repoChange{Path: op.Path, Action: strings.ReplaceAll(string(op.Action), " ", "_")})
	}
	return data
}

func (c repoChanges) changed(path string) bool {
	return slices.ContainsFunc(c.Changes, func(change repoChange) bool { return change.Path == path })
}

func (c repoChanges) text(done string) string {
	lines := []string{done}
	if len(c.Changes) == 0 {
		lines[0] = "Nothing changed"
	}
	if len(c.Left) > 0 {
		lines = append(lines, "Left as they are: "+strings.Join(c.Left, ", "))
	}
	if len(c.Changes) > 0 {
		lines = append(lines, notCommit)
	}
	return strings.Join(lines, "\n")
}

func archiveHint(config repoinit.Config) string {
	board, key := "The board", "<KEY>"
	if printableKey.MatchString(config.Board) {
		board, key = "Board "+config.Board, config.Board
	}
	return board + ` on the instance is not changed; a signed-in human can archive it with "jobboard board archive ` + key +
		`" (with --instance <name> when this machine knows several)`
}

func repoFailure(err error) error {
	for code, causes := range map[contract.Code][]error{
		contract.Conflict:     {repoinit.ErrChanged},
		contract.InvalidInput: {repoinit.ErrConfig, repoinit.ErrMarkers, repoinit.ErrNotText, repoinit.ErrUnsafePath},
	} {
		if slices.ContainsFunc(causes, func(cause error) bool { return errors.Is(err, cause) }) {
			return &client.Error{Code: code, Message: err.Error()}
		}
	}
	return err
}
