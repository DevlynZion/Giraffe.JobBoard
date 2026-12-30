package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

const (
	flagCreateBoard = "create-board"
	flagProducts    = "products"
	commitMessage   = "Set up JobBoard"
)

type initOptions struct {
	createBoard string
	products    string
	yes         bool
	commit      bool
}

type initData struct {
	Instance          string   `json:"instance"`
	InstanceUID       string   `json:"instance_uid"`
	Address           string   `json:"address"`
	Board             string   `json:"board"`
	BoardCreated      bool     `json:"board_created"`
	LinkedRepository  string   `json:"linked_repository,omitempty"`
	Products          []string `json:"products"`
	CredentialCreated bool     `json:"credential_created"`
	Committed         bool     `json:"committed"`
	Uncommitted       []string `json:"uncommitted"`
	repoChanges
	doctorData
	notLinked string
}

type initializer struct {
	*app
	initOptions
	in           *bufio.Reader
	root         string
	board        string
	store        *client.InstanceStore
	instance     client.Instance
	api          *client.Client
	me           client.Identity
	creds        credstore.Store
	boardCreated bool
	linkedTo     string
	notLinkedTo  string
}

func newInitCommand(a *app) *cobra.Command {
	var options initOptions
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Link this repository to a board, step by step",
		Long: "Link this repository to a board: choose or start an instance, sign in, choose or create the board, link the\n" +
			"board to the GitHub repository if you want, choose the agent products, look at the preview, and install the\n" +
			"agent integration and the enrollment credential for the agents on this machine. No file is changed before\n" +
			"you confirm the preview, and nothing is pushed. Creating a board, linking it to GitHub and creating the\n" +
			"credential are each confirmed in the browser; no option skips that.\n\n" +
			"Without a terminal the command needs --yes and --token. In a repository that is set up already, it only\n" +
			"adds what is missing on this machine and changes no files.",
		Example: "  jobboard init\n" +
			"  jobboard init --instance Home --create-board GJ --products claude,other --yes",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return repoFailure(a.initRepository(cmd, options))
		},
	}
	cmd.Flags().StringVar(&options.createBoard, flagCreateBoard, "", "create a board with this key, 2 to 6 letters, and link the repository to it")
	cmd.Flags().StringVar(&options.products, flagProducts, "", "agent products to support: claude, other or both (default: what the repository's files suggest)")
	cmd.Flags().BoolVar(&options.yes, "yes", false, "take the suggested answers without asking; the browser still asks")
	cmd.Flags().BoolVar(&options.commit, "commit", false, "commit the new files locally; nothing is pushed")
	return cmd
}

func (a *app) initRepository(cmd *cobra.Command, options initOptions) error {
	i, request, err := a.prepareInit(cmd, options)
	if err != nil {
		return err
	}
	defer func() { a.connected = nil }()
	done, err := request.Run(cmd.Context(), i)
	if err != nil {
		return err
	}
	checks := &doctor{app: a, in: i.in}
	report, checked, problem := checks.summary(checks.examine(cmd.Context(), false), false)
	data := initData{
		Instance: i.instance.Name, InstanceUID: i.instance.UID, Address: i.instance.Address,
		Board: done.Config.Board, BoardCreated: i.boardCreated, LinkedRepository: i.linkedTo, notLinked: i.notLinkedTo, Products: append([]string{}, done.Config.Agents...),
		CredentialCreated: done.Enrolled, repoChanges: changesOf(done.Files, done.Left), doctorData: checked,
	}
	files := writtenFiles(done.Files)
	data.Uncommitted = append([]string{}, files...)
	if done.SetUp {
		data.Uncommitted = i.uncommitted(cmd.Context())
	}
	if i.commit && len(files) > 0 {
		if err := a.checkout(i.root).Commit(cmd.Context(), commitMessage, files); err != nil {
			problem = fmt.Errorf("the repository is set up, but its files were not committed: %w", err)
			if !a.out.JSON {
				a.out.Warning(problem.Error())
			}
		} else {
			data.Committed, data.Uncommitted = true, []string{}
		}
	}
	printer := a.out
	if data.BoardCreated || data.LinkedRepository != "" || data.CredentialCreated {
		printer = a.out.As(i.me.Account)
	}
	text := data.text(files) + "\n\n" + report + "\n\n" + data.nextSteps()
	if problem != nil {
		return printer.Failed(text, data, problem)
	}
	return printer.Message(text, data)
}

func (i *initializer) uncommitted(ctx context.Context) []string {
	files, err := repoinit.InstalledFiles(i.root)
	if err == nil {
		files, err = i.checkout(i.root).Changed(ctx, files)
	}
	if err != nil {
		i.out.Warning("it is not known whether the integration files are committed: " + err.Error())
	}
	return append([]string{}, files...)
}

func (a *app) prepareInit(cmd *cobra.Command, options initOptions) (*initializer, repoinit.InitRequest, error) {
	refuse := func(err error) (*initializer, repoinit.InitRequest, error) { return nil, repoinit.InitRequest{}, err }
	i := &initializer{app: a, initOptions: options, in: bufio.NewReader(cmd.InOrStdin())}
	a.in = i.in
	var err error
	if i.board, err = a.givenBoard(); err != nil {
		return refuse(err)
	}
	wanted := i.board
	if cmd.Flags().Changed(flagCreateBoard) {
		if a.boardGiven() {
			return refuse(invalidInput(flagCreateBoard, "give --board for a board that exists or --create-board for a new one, not both"))
		}
		if i.createBoard, err = newBoardKey(i.createBoard); err != nil {
			return refuse(err)
		}
		wanted = i.createBoard
	}
	var products []string
	if cmd.Flags().Changed(flagProducts) {
		if products, err = repoinit.ParseProducts(i.products); err != nil {
			return refuse(err)
		}
	}
	if !i.yes && !a.interactive() {
		return refuse(invalidInput("yes", "nothing changed: run jobboard init in a terminal, or pass --yes"))
	}
	root, templates, err := a.integrationHere()
	if err != nil {
		return refuse(err)
	}
	i.root = root
	if !i.byToken() {
		human, err := a.interactiveHuman(cmd.Context())
		if err != nil {
			return refuse(err)
		}
		if !human {
			return refuse(identity.NotResolved("a human must run jobboard init, in a terminal and outside an agent's worktree, or pass --token", nil))
		}
	}
	return i, repoinit.InitRequest{Dir: root, Templates: templates, Version: a.info.Version, Board: wanted, Products: products}, nil
}

func newBoardKey(given string) (string, error) {
	key, err := boardKey(given)
	if err == nil && !board.ValidKey(key) {
		err = invalidInput(flagCreateBoard, "a board key has 2 to 6 letters, such as GJ, not "+strconv.Quote(given))
	}
	return key, err
}

func (i *initializer) byToken() bool {
	return i.tokenGiven() || i.environ()[identity.TokenEnv] != ""
}

func (i *initializer) SignIn(ctx context.Context, instance client.Instance) error {
	i.instance = instance
	public, err := i.open(i.store, instance, identity.Identity{}, nil)
	if err != nil {
		return err
	}
	found, err := public.InstanceIdentity(ctx)
	if err != nil {
		return err
	}
	if found.UID != instance.UID {
		return identity.NotResolved(fmt.Sprintf("another instance answers at %s: its ID is %s, but you confirmed %s; if that is expected, confirm it with \"jobboard connect %s\"",
			instance.Address, found.UID, instance.UID, instance.Address), nil)
	}
	if i.creds, err = i.credentials(); err != nil {
		return err
	}
	if i.byToken() {
		err = i.useStoredSignIn(ctx)
	} else {
		err = i.signInHere(ctx)
	}
	if err == nil && i.me.Kind != client.KindHuman {
		err = &client.Error{Code: contract.Forbidden, Message: "nothing changed: only a human can set up a repository, and " + i.me.Account + " is an agent"}
	}
	return err
}

func (i *initializer) signInHere(ctx context.Context) error {
	if err := i.awaitFirstAdministrator(ctx); err != nil {
		return err
	}
	_, err := i.creds.Get(credstore.Service, credstore.HumanKey(i.instance.UID))
	if err == nil {
		err = i.useStoredSignIn(ctx)
		if contract.CodeOf(err) != contract.IdentityNotResolved {
			return err
		}
	} else if !errors.Is(err, credstore.ErrNotFound) {
		return identity.NotResolved("the credential store cannot be read", err)
	}
	if _, err := i.signInHuman(ctx, i.store, i.instance); err != nil {
		return err
	}
	return i.useStoredSignIn(ctx)
}

func (i *initializer) useStoredSignIn(ctx context.Context) error {
	resolver, err := i.resolver(i.store, i.instance)
	if err != nil {
		return err
	}
	who, err := resolver.Current(ctx)
	if err != nil {
		return err
	}
	if i.api, err = i.open(i.store, i.instance, who, nil); err != nil {
		return err
	}
	i.me, err = i.api.WhoAmI(ctx)
	return err
}

func (i *initializer) MissingEnrollment(ctx context.Context, key string) (*client.EnrollmentLimits, error) {
	checks := &doctor{app: i.app, in: i.in, store: i.store, instance: i.instance, reached: i.api, signedIn: i.api, me: i.me}
	result := checks.checkEnrollmentOf(ctx, key)
	if result.Status != checkFailed {
		return nil, nil
	}
	if result.fix == nil {
		return nil, errors.New("the enrollment credential cannot be checked: " + result.Message)
	}
	found, err := i.api.Settings(ctx, "")
	if err != nil {
		return nil, err
	}
	var limits client.EnrollmentLimits
	for _, setting := range found {
		number, err := strconv.ParseInt(string(setting.Value), 10, 64)
		switch {
		case err != nil:
		case setting.Key == settings.EnrollmentLifetime:
			limits.LifetimeSeconds = number / time.Second.Milliseconds()
		case setting.Key == settings.EnrollmentMaxUses:
			limits.MaxUses = number
		}
	}
	if limits.LifetimeSeconds == 0 || limits.MaxUses == 0 {
		return nil, errors.New("the instance did not say how long a new enrollment credential works")
	}
	return &limits, nil
}

func (i *initializer) Confirm(ctx context.Context, preview repoinit.InitPreview) error {
	if i.commit {
		if err := i.checkCommittable(ctx, writtenFiles(preview.Files)); err != nil {
			return err
		}
	}
	text := "\n"
	if !preview.Files.Empty() {
		text += "Files of this repository:\n" + preview.Files.Preview()
	}
	if limits := preview.Enrollment; limits != nil {
		text += fmt.Sprintf("Enrollment credential for board %s: up to %d agents can enroll with it for %s; it is kept in your own credential storage on this machine\n",
			preview.Board, limits.MaxUses, output.Span(time.Duration(limits.LifetimeSeconds)*time.Second))
	}
	i.out.Prompt(text)
	question := confirmPlan
	if preview.Files.Empty() {
		question = "Create this enrollment credential?"
	}
	if i.yes || i.ask(i.in, question) {
		return nil
	}
	stays := ""
	if i.linkedTo != "" {
		stays = "; board " + preview.Board + " stays linked to " + i.linkedTo
	}
	if i.boardCreated {
		return fmt.Errorf("not set up: the preview was not confirmed; board %s was created and stays, so link the repository to it later with --board %s%s", preview.Board, preview.Board, stays)
	}
	return errors.New("not set up: the preview was not confirmed, and no file was changed" + stays)
}

func (i *initializer) checkCommittable(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return nil
	}
	tree := i.checkout(i.root)
	ignored, err := tree.Ignored(ctx, files)
	if err != nil {
		return err
	}
	if len(ignored) > 0 {
		return &client.Error{Code: contract.Conflict, Message: "no file was changed: --commit cannot commit " + strings.Join(ignored, ", ") +
			", because git ignores it; change your ignore rules, or leave out --commit"}
	}
	changed, err := tree.Changed(ctx, files)
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		return nil
	}
	return &client.Error{Code: contract.Conflict, Message: "no file was changed: --commit would also commit your own changes to " + strings.Join(changed, ", ") +
		"; commit them first, or leave out --commit"}
}

func (i *initializer) Write(plan repoinit.Plan) (repoinit.Plan, []string, error) {
	return applyConfirmed(plan, func(question string) bool { return !i.yes && i.ask(i.in, question) })
}

func (i *initializer) CreateEnrollment(ctx context.Context, key string, limits client.EnrollmentLimits) error {
	got, err := withStepUpOr(ctx, i.app, i.api, "not confirmed", func(opts ...client.WriteOption) (client.Acted[client.NewEnrollmentCredential], error) {
		return i.api.CreateEnrollmentCredential(ctx, key, limits, opts...)
	})
	if err == nil && got.Data.Credential == "" {
		err = fmt.Errorf("the answer with the credential was lost; revoke credential %d", got.Data.ID)
	}
	if err != nil {
		return fmt.Errorf("agents cannot enroll yet, because no enrollment credential is stored; run \"jobboard init\" again to create one: %w", err)
	}
	return i.keepEnrollment(i.creds, i.instance, got.Data)
}

func writtenFiles(plan repoinit.Plan) []string {
	var files []string
	for _, op := range plan.Operations {
		if op.Action != repoinit.ActionRemove {
			files = append(files, op.Path)
		}
	}
	return files
}

func (d initData) text(files []string) string {
	linked := fmt.Sprintf("board %s of %s at %s", d.Board, d.Instance, d.Address)
	if len(d.Changes) == 0 && !d.CredentialCreated {
		return "This repository is already linked to " + linked + "; nothing changed"
	}
	lines := []string{"This repository is linked to " + linked}
	if d.BoardCreated {
		lines = append(lines, "Created board "+d.Board)
	}
	if d.LinkedRepository != "" {
		lines = append(lines, "Linked board "+d.Board+" to the GitHub repository "+d.LinkedRepository)
	}
	if len(files) > 0 {
		lines = append(lines, fmt.Sprintf("Installed the agent integration for %s, %d files", repoinit.ProductList(d.Products), len(files)))
	}
	if len(d.Left) > 0 {
		lines = append(lines, "Left as they are: "+strings.Join(d.Left, ", "))
	}
	if d.CredentialCreated {
		lines = append(lines, "Saved an enrollment credential for the agents on this machine")
	}
	return strings.Join(lines, "\n")
}

func (d initData) nextSteps() string {
	var steps []string
	switch {
	case d.Committed:
		steps = append(steps, "Look at the new commit with \"git show\", and push it when you like it.")
	case len(d.Uncommitted) > 0:
		steps = append(steps, "Look at the changes in the integration files and commit them; nothing was committed:\n     git add "+strings.Join(d.Uncommitted, " ")+"\n     git commit -m \""+commitMessage+"\"")
	}
	if d.notLinked != "" {
		steps = append(steps, "Board "+d.Board+" is not linked to a GitHub repository; to link it later:\n     jobboard github link "+d.notLinked)
	}
	steps = append(steps,
		"Create a ticket for an agent:\n     jobboard ticket create --title \"My first ticket\" --ready",
		"Start your agent in this repository and ask it to work on the next JobBoard ticket.")
	text := "Next steps:"
	for n, step := range steps {
		text += fmt.Sprintf("\n  %d. %s", n+1, step)
	}
	return text
}

func (i *initializer) question(text, suggested string, check func(string) error) error {
	if i.yes {
		return check(suggested)
	}
	for {
		prompt := sanitize.Line(text)
		if suggested != "" {
			prompt += " [" + sanitize.Line(suggested) + "]"
		}
		i.out.Prompt(prompt + ": ")
		answer, err := i.in.ReadString('\n')
		if answer = strings.TrimSpace(answer); err != nil && answer == "" {
			return errors.New("not set up: there is no answer to the question")
		}
		if answer == "" {
			answer = suggested
		}
		if err := check(answer); err != nil {
			i.out.Warning(err.Error())
			continue
		}
		return nil
	}
}

func (i *initializer) choose(title string, options []string, suggested int) (int, error) {
	text := "\n" + title + "\n"
	for n, option := range options {
		text += fmt.Sprintf("  %d  %s\n", n+1, sanitize.Line(option))
	}
	i.out.Prompt(text)
	chosen := 0
	err := i.question("Number", strconv.Itoa(suggested+1), func(answer string) error {
		number, err := strconv.Atoi(answer)
		if err != nil || number < 1 || number > len(options) {
			return fmt.Errorf("type a number from 1 to %d", len(options))
		}
		chosen = number - 1
		return nil
	})
	return chosen, err
}

func (i *initializer) repositoryName(ctx context.Context) string {
	name := filepath.Base(i.root)
	if remote := i.mainRemote(ctx); remote != "" {
		full := repositoryOf(remote)
		if last := full[strings.LastIndex(full, "/")+1:]; last != "" {
			name = last
		}
	}
	return sanitize.Line(name)
}

func (i *initializer) mainRemote(ctx context.Context) string {
	remotes, err := i.checkout(i.root).RemoteURLs(ctx)
	if err != nil || len(remotes) == 0 {
		return ""
	}
	return remotes[0]
}
