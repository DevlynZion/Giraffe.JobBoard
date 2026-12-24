package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

const (
	renewEnrollmentBefore = 7 * 24 * time.Hour
	listedPaths           = 3

	noInstance = "the instance is not available"
)

func (d *doctor) checkInstance(ctx context.Context) checkResult {
	d.reached = nil
	var err error
	if d.store, d.instance, err = d.chooseInstance(); err != nil {
		result := failing(err.Error(), `connect with "jobboard connect <address>"`)
		repo, unreadable := d.repository()
		if unreadable == nil && d.flags.instance == "" && repo.InstanceUID != "" && repo.Address != "" {
			result = result.fixedBy(
				fmt.Sprintf("Connect to %q (ID %s) at %s, the address this repository suggests?", repo.Instance, repo.InstanceUID, repo.Address),
				func(ctx context.Context) error { return d.connectTo(ctx, repo) })
		}
		return result
	}
	api, err := d.open(d.store, d.instance, identity.Identity{}, nil)
	if err != nil {
		return failing(err.Error(), "")
	}
	found, err := api.InstanceIdentity(ctx)
	if err != nil {
		return failing(d.instance.Name+" does not answer: "+err.Error(), `check the address; a local instance starts with "jobboard instance start"`)
	}
	if found.UID != d.instance.UID {
		return failing(fmt.Sprintf("another instance answers at %s: its ID is %s, but you confirmed %s", d.instance.Address, found.UID, d.instance.UID),
			`if that is expected, confirm it with "jobboard connect `+d.instance.Address+`"`)
	}
	d.reached = api
	return passed(fmt.Sprintf("%s at %s (ID %s)", d.instance.Name, d.instance.Address, d.instance.UID))
}

func (d *doctor) connectTo(ctx context.Context, repo repository) error {
	found, err := d.fetchInstance(ctx, repo.Address)
	if err != nil {
		return err
	}
	if found.UID != repo.InstanceUID {
		return fmt.Errorf("another instance answers at %s: its ID is %s", found.Address, found.UID)
	}
	store, err := client.OpenInstanceStore()
	if err != nil {
		return err
	}
	if err := d.warnWhenKnownOtherwise(store, found); err != nil {
		return err
	}
	return store.SaveConfirmed(found)
}

func (d *doctor) checkVersion(context.Context) checkResult {
	if d.reached == nil {
		return unchecked(noInstance)
	}
	versions := d.reached.Compatibility()
	switch {
	case versions.TooOld():
		return failing(versions.Notice(), "")
	case versions.UpgradeRecommended():
		return attention(versions.Notice(), "")
	}
	return passed("jobboard " + d.info.Version)
}

func (d *doctor) checkWorktree(ctx context.Context) checkResult {
	d.record = identity.Record{}
	dir, err := d.workDir()
	if err != nil {
		return failing(err.Error(), "")
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return passed("none, this folder is not in a git worktree")
	}
	if d.record, err = d.worktree(root).Read(ctx); err != nil {
		return failing("the worktree's git settings cannot be read: "+err.Error(), "")
	}
	switch {
	case d.record.WorktreeID == "":
		return passed("none yet, an agent gets one with its first command")
	case d.reached == nil:
		return unchecked(noInstance)
	case d.record.InstanceUID != "" && d.record.InstanceUID != d.instance.UID:
		return failing("this worktree's agent is enrolled on another instance", `forget it with "git config --worktree --unset jobboard.worktreeId"`)
	}
	enrollAgain := func(message string) checkResult {
		return failing(message, "a new agent account can replace it").
			fixedBy("Enroll a new agent account for this worktree?", d.enrollAgain)
	}
	creds, err := d.credentials()
	if err != nil {
		return failing(err.Error(), "")
	}
	token, err := creds.Get(credstore.Service, credstore.WorktreeKey(d.record.WorktreeID))
	if errors.Is(err, credstore.ErrNotFound) {
		return enrollAgain("the token of this worktree's agent is missing on this machine")
	}
	if err != nil {
		return failing("the credential store cannot be read: "+err.Error(), "")
	}
	api, err := d.open(d.store, d.instance, identity.Identity{Token: token, Source: client.TokenFromStore}, nil)
	if err != nil {
		return enrollAgain("the token of this worktree's agent is not usable: " + err.Error())
	}
	me, err := api.WhoAmI(ctx)
	switch output.CodeOf(err) {
	case contract.AccountDisabled:
		return enrollAgain("the account of this worktree's agent is disabled")
	case contract.IdentityNotResolved:
		return enrollAgain("the instance does not accept the token of this worktree's agent")
	}
	if err != nil {
		return unchecked(err.Error())
	}
	if me.WorktreeUID != d.record.WorktreeID {
		return enrollAgain("the stored token belongs to " + me.Account + ", not to this worktree's agent")
	}
	return passed(me.Account)
}

func (d *doctor) enrollAgain(ctx context.Context) error {
	resolver, err := d.resolver(d.store, d.instance)
	if err != nil {
		return err
	}
	who, err := resolver.Renew(ctx, d.record.WorktreeID)
	if err != nil {
		return err
	}
	if who.Token == "" {
		return errors.New("this machine has no enrollment credential for the board")
	}
	api, err := d.open(d.store, d.instance, who, nil)
	if err != nil {
		return err
	}
	me, err := api.WhoAmI(ctx)
	d.actedAs = me.Account
	return err
}

func (d *doctor) checkSignIn(ctx context.Context) checkResult {
	d.signedIn, d.me = nil, client.Identity{}
	if d.reached == nil {
		return unchecked(noInstance)
	}
	resolver, err := d.resolver(d.store, d.instance)
	if err != nil {
		return failing(err.Error(), "")
	}
	who, err := resolver.Current(ctx)
	if output.CodeOf(err) == contract.NotEnrolled {
		return failing(err.Error(), `enroll it with "jobboard enroll"`)
	}
	if errors.Is(err, identity.ErrNoTerminal) {
		return attention("not checked: a person's sign-in is only used in an interactive terminal", "run \"jobboard doctor\" in a terminal, or pass --token")
	}
	if err != nil {
		return d.offerSignIn(err.Error())
	}
	api, err := d.open(d.store, d.instance, who, nil)
	if err != nil {
		return d.offerSignIn(err.Error())
	}
	me, err := api.WhoAmI(ctx)
	switch output.CodeOf(err) {
	case contract.IdentityNotResolved:
		return d.offerSignIn("the instance does not accept the token")
	case contract.AccountDisabled:
		return failing(err.Error(), "")
	}
	if err != nil {
		return unchecked(err.Error())
	}
	d.signedIn, d.me = api, me
	return passed(me.Account + " (" + me.Kind + ")")
}

func (d *doctor) offerSignIn(message string) checkResult {
	if d.tokenGiven() || d.environ()[identity.TokenEnv] != "" || d.record.WorktreeID != "" {
		return failing(message, "")
	}
	return failing(message, `sign in with "jobboard login"`).fixedBy("Sign in to "+d.instance.Name+" now?", func(ctx context.Context) error {
		got, err := d.signInHuman(ctx, d.store, d.instance)
		d.actedAs = got.Account
		return err
	})
}

func (d *doctor) checkBoard(ctx context.Context) checkResult {
	key, err := d.chosenBoard()
	if err != nil {
		return failing(err.Error(), "")
	}
	if d.signedIn == nil {
		return unchecked("it needs a sign-in that passes its check")
	}
	board, err := d.signedIn.Board(ctx, key)
	if output.CodeOf(err) == contract.NotFound {
		return failing("board "+key+" does not exist, or "+d.me.Account+" is not a member of it", "")
	}
	if err != nil {
		return unchecked(err.Error())
	}
	if board.Archived {
		return attention("board "+board.Key+" is archived", `a human can restore it with "jobboard board restore `+board.Key+`"`)
	}
	about := board.Key + " " + board.Name
	if board.Repository == "" {
		return passed(about + ", not linked to a GitHub repository")
	}
	about += ", linked to " + board.Repository
	here, err := d.currentCheckout()
	if err != nil {
		return failing(err.Error(), "")
	}
	if here == nil {
		return passed(about)
	}
	remotes, err := here.RemoteURLs(ctx)
	if err != nil {
		return unchecked("the git remotes cannot be read: " + err.Error())
	}
	for _, remote := range remotes {
		if strings.EqualFold(repositoryOf(remote), board.Repository) {
			return passed(about)
		}
	}
	return attention(about+", but no git remote of this repository points there", "")
}

func repositoryOf(remote string) string {
	remote = strings.TrimSuffix(strings.TrimRight(remote, "/"), ".git")
	parts := strings.FieldsFunc(remote, func(r rune) bool { return r == '/' || r == ':' || r == '\\' })
	return strings.Join(parts[max(0, len(parts)-2):], "/")
}

func (d *doctor) checkEnrollment(ctx context.Context) checkResult {
	board, err := d.chosenBoard()
	if err != nil {
		return unchecked("no board is chosen")
	}
	if d.store == nil || d.instance.UID == "" {
		return unchecked(noInstance)
	}
	creds, err := d.credentials()
	if err != nil {
		return failing(err.Error(), "")
	}
	secret, err := creds.Get(credstore.Service, credstore.EnrollKey(d.instance.UID, board))
	if errors.Is(err, credstore.ErrNotFound) {
		return d.offerEnrollment(failing("this machine has none for board "+board+", so new agents cannot enroll", ""), board)
	}
	if err != nil {
		return failing("the credential store cannot be read: "+err.Error(), "")
	}
	if d.reached == nil {
		return unchecked(noInstance)
	}
	checked, err := d.reached.CheckEnrollment(ctx, secret)
	if output.CodeOf(err) == contract.NotEnrolled {
		return d.offerEnrollment(failing(err.Error(), ""), board)
	}
	if err != nil {
		return unchecked(err.Error())
	}
	until := instant(checked.ExpiresAt)
	switch {
	case checked.Board != board:
		return d.offerEnrollment(failing("the stored credential is for board "+checked.Board+", not "+board, ""), board)
	case checked.Status == client.EnrollmentExpired:
		return d.offerEnrollment(failing("it expired "+until, ""), board)
	case checked.Status == client.EnrollmentExhausted:
		return d.offerEnrollment(failing(fmt.Sprintf("all its %d uses are spent", checked.MaxUses), ""), board)
	case checked.Status != client.EnrollmentActive:
		return d.offerEnrollment(failing("it is "+checked.Status, ""), board)
	case !checked.ExpiresAt.After(d.now().Add(renewEnrollmentBefore)):
		return d.offerEnrollment(attention("it expires soon, "+until, ""), board)
	}
	return passed(fmt.Sprintf("works for board %s until %s, %d of %d uses", board, until, checked.UseCount, checked.MaxUses))
}

func (d *doctor) offerEnrollment(result checkResult, board string) checkResult {
	result.Suggestion = `a signed-in human can create a new one with "jobboard enrollment create --save --board ` + board + `"`
	if d.record.WorktreeID != "" {
		result.Suggestion = `a signed-in human can create a new one outside this agent's worktree, for example in the main checkout, with "jobboard enrollment create --save --board ` + board + `"`
	}
	if d.me.Kind != client.KindHuman {
		return result
	}
	return result.fixedBy("Create a new enrollment credential for board "+board+" and store it on this machine?", func(ctx context.Context) error {
		creds, err := d.credentials()
		if err != nil {
			return err
		}
		got, err := d.createEnrollment(ctx, d.signedIn, board, client.EnrollmentLimits{})
		if err != nil {
			return err
		}
		d.actedAs = got.ActedAs
		if got.Data.Credential == "" {
			return fmt.Errorf("the answer with the credential was lost; revoke credential %d and create another", got.Data.ID)
		}
		return d.keepEnrollment(creds, d.instance, got.Data)
	})
}

func (d *doctor) checkIntegration(context.Context) checkResult {
	dir, err := d.workDir()
	if err != nil {
		return failing(err.Error(), "")
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return failing("this folder is not in a git repository", "")
	}
	templates, err := d.templates()
	if err != nil {
		return failing(err.Error(), "")
	}
	found, err := repoinit.CheckIntegration(root, templates, d.info.Version)
	if err != nil {
		return failing(err.Error(), "")
	}
	const upgrade = `update them with "jobboard repo upgrade"`
	var result checkResult
	switch found.State {
	case repoinit.IntegrationCurrent:
		return passed("all present, version " + found.Version)
	case repoinit.IntegrationAbsent:
		return failing("JobBoard is not set up in this repository", `set it up with "jobboard init"`)
	case repoinit.IntegrationNewer:
		return attention(fmt.Sprintf("version %s is newer than this jobboard %s", found.Version, d.info.Version), "upgrade jobboard on this machine")
	case repoinit.IntegrationOutdated:
		result = attention(fmt.Sprintf("version %s is not the version of this jobboard, %s", found.Version, d.info.Version), upgrade)
	case repoinit.IntegrationMissing:
		result = failing("missing: "+shortList(found.Paths), upgrade)
	default:
		result = attention("changed since they were installed: "+shortList(found.Paths), upgrade)
	}
	return result.fixedBy("Look at the changes that bring the integration up to date?", func(context.Context) error {
		return d.upgradeIntegration(found.Upgrade)
	})
}

func (d *doctor) upgradeIntegration(plan repoinit.Plan) error {
	d.out.Prompt(plan.Preview())
	if !d.ask("Make these changes? Files changed by hand are asked about one by one") {
		return errors.New("the integration files were left as they are")
	}
	var confirmed, declined []string
	for _, op := range plan.NeedsConfirmation() {
		if d.ask(fmt.Sprintf("Replace your version of %s?", op.Path)) {
			confirmed = append(confirmed, op.Path)
		} else {
			declined = append(declined, op.Path)
		}
	}
	plan, err := plan.Without(declined...)
	if err != nil {
		return err
	}
	return plan.Apply(confirmed...)
}

func shortList(paths []string) string {
	if more := len(paths) - listedPaths; more > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(paths[:listedPaths], ", "), more)
	}
	return strings.Join(paths, ", ")
}

func (d *doctor) checkHeartbeat(ctx context.Context) checkResult {
	if err := d.helperTest(ctx); err != nil {
		return failing(err.Error(), `"jobboard __heartbeat --selftest" shows what it needs`)
	}
	return passed("can run")
}
