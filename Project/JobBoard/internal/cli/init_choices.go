package cli

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func (i *initializer) ChooseInstance(ctx context.Context, setUp bool) (chosen client.Instance, err error) {
	if !setUp && i.yes && i.board == "" && i.createBoard == "" {
		return client.Instance{}, i.boardNeeded(ctx)
	}
	if setUp || i.byToken() || i.flags.instance != "" {
		i.store, chosen, _, err = i.connectedInstance(ctx)
		return chosen, err
	}
	if i.store, err = client.OpenInstanceStore(); err != nil {
		return client.Instance{}, err
	}
	saved, err := i.store.List()
	if err != nil {
		return client.Instance{}, err
	}
	var known []client.Instance
	for _, one := range saved {
		if !slices.ContainsFunc(known, func(k client.Instance) bool { return k.UID == one.UID }) {
			known = append(known, one)
		}
	}
	if i.yes {
		switch len(known) {
		case 0:
			if i.board != "" {
				return client.Instance{}, identity.NotResolved("this machine is not connected to an instance that has board "+i.board+
					"; run \"jobboard connect <address>\" first, or start a new instance here with --create-board instead of --board", nil)
			}
			return i.startLocal(ctx)
		case 1:
			return known[0], nil
		}
		return client.Instance{}, invalidInput("instance", "several instances are connected; choose one with --instance")
	}
	var options []string
	for _, one := range known {
		options = append(options, one.Name+" at "+one.Address)
	}
	options = append(options, "Start an instance on this machine, now and at every sign-in", "Connect to an instance at another address")
	picked, err := i.choose("Which JobBoard instance should this repository use?", options, 0)
	switch {
	case err != nil:
		return client.Instance{}, err
	case picked < len(known):
		return known[picked], nil
	case picked == len(known):
		return i.startLocal(ctx)
	}
	return i.connectToAddress(ctx)
}

func (i *initializer) connectToAddress(ctx context.Context) (client.Instance, error) {
	var address string
	err := i.question("Address, such as https://jobboard.example.com", "", func(answer string) (err error) {
		address, err = client.NormalizeAddress(answer)
		return err
	})
	if err != nil {
		return client.Instance{}, err
	}
	found, err := i.fetchInstance(ctx, address)
	if err != nil {
		return client.Instance{}, err
	}
	if err := i.warnWhenKnownOtherwise(i.store, found); err != nil {
		return client.Instance{}, err
	}
	if err := i.confirmInstance(i.in, found, found.Name); err != nil {
		return client.Instance{}, err
	}
	i.out.Prompt("No account there yet? First open the link of your invitation in your browser.\n")
	return found, i.store.SaveConfirmed(found)
}

func (i *initializer) startLocal(ctx context.Context) (client.Instance, error) {
	solo, err := findSolo(instance.DefaultDirName)
	if err != nil {
		return client.Instance{}, err
	}
	manager, err := i.loginItems()
	if err != nil {
		return client.Instance{}, err
	}
	i.out.Prompt("Starting an instance on this machine; its data folder is " + solo.dir + "\n")
	if err := i.enableSolo(ctx, solo, manager); err != nil {
		return client.Instance{}, err
	}
	now, err := i.soloState(ctx, solo)
	if err != nil {
		return client.Instance{}, err
	}
	if now.state != hostRunning {
		return client.Instance{}, &client.Error{Code: contract.ConnectionError, Message: "the instance on this machine does not answer; " + startAdvice(ctx, solo)}
	}
	found, err := i.fetchInstance(ctx, now.process.Address())
	if err != nil {
		return client.Instance{}, err
	}
	saved, err := i.store.List()
	if err != nil {
		return client.Instance{}, err
	}
	for _, one := range saved {
		if one.UID == found.UID && one.Address == found.Address {
			return one, nil
		}
	}
	if err := i.warnWhenKnownOtherwise(i.store, found); err != nil {
		return client.Instance{}, err
	}
	i.out.Prompt(connectedText(found, found.Name) + "\n")
	return found, i.store.SaveConfirmed(found)
}

func (i *initializer) awaitFirstAdministrator(parent context.Context) error {
	solo, err := findSolo(instance.DefaultDirName)
	if err != nil {
		return err
	}
	now, err := i.soloState(parent, solo)
	if err != nil || now.state != hostRunning || !onInstance(now.process.Address(), i.instance.Address) {
		return err
	}
	code, pending, err := instance.ReadBootstrapCode(solo.dir)
	if err != nil || !pending {
		return err
	}
	link := instance.JoinURL(now.process.Port)
	i.out.Prompt(fmt.Sprintf("Nobody has an account on this instance yet. Register your passkey in the browser to become its administrator:\n\n  %s\n\n"+
		"If the page asks for a code, it is in %s. Waiting up to 10 minutes; Ctrl+C cancels.\n", link, instance.BootstrapCodePath(solo.dir)))
	if i.openBrowser(link+"&code="+url.QueryEscape(code)) != nil {
		i.out.Notice("the browser was not opened; open the link yourself")
	}
	ctx, stop := i.interrupts(parent)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, i.signInWait)
	defer cancel()
	ticker := time.NewTicker(soloPollInterval)
	defer ticker.Stop()
	for pending {
		select {
		case <-ctx.Done():
			return &client.Error{Code: contract.IdentityNotResolved, Message: "not set up: nobody registered on the new instance; it keeps running, so run \"jobboard init\" again to go on"}
		case <-ticker.C:
		}
		if _, pending, err = instance.ReadBootstrapCode(solo.dir); err != nil {
			return err
		}
	}
	return nil
}

func (i *initializer) ChooseBoard(ctx context.Context) (string, error) {
	chosen, err := i.chooseBoard(ctx)
	if err != nil {
		return "", err
	}
	i.offerLink(ctx, chosen)
	return chosen.Key, ctx.Err()
}

func (i *initializer) chooseBoard(ctx context.Context) (client.Board, error) {
	if i.board != "" {
		return i.existingBoard(ctx, i.board)
	}
	if i.createBoard != "" {
		return i.newBoard(ctx, i.createBoard)
	}
	active, err := i.api.Boards(ctx, false)
	if err != nil {
		return client.Board{}, err
	}
	archived, err := i.api.Boards(ctx, true)
	if err != nil {
		return client.Board{}, err
	}
	suggested, _ := board.SuggestKeyFrom(i.repositoryName(ctx), func(key string) bool {
		return slices.ContainsFunc(slices.Concat(active, archived), func(b client.Board) bool { return b.Key == key })
	})
	if len(active) > 0 {
		linked := i.linkedBoard(ctx, active)
		var options []string
		for _, one := range active {
			options = append(options, one.Key+" "+one.Name)
		}
		if linked < 0 {
			linked = len(options)
		}
		picked, err := i.choose("Which board has the tickets of this repository?", append(options, "Create a new board"), linked)
		if err != nil {
			return client.Board{}, err
		}
		if picked < len(active) {
			return active[picked], nil
		}
	}
	i.out.Prompt("\nCreate a board. Its key starts the ID of every ticket, as in GJ-42.\n")
	var key string
	err = i.question("Board key, 2 to 6 letters", suggested, func(answer string) (err error) {
		key, err = newBoardKey(answer)
		return err
	})
	if err != nil {
		return client.Board{}, err
	}
	return i.newBoard(ctx, key)
}

func (i *initializer) boardNeeded(ctx context.Context) error {
	example, found := board.SuggestKeyFrom(i.repositoryName(ctx), func(string) bool { return false })
	if !found {
		example = "<KEY>"
	}
	return invalidInput(flagBoard, "nothing changed: with --yes, choose the board with --board <KEY>, or create one with --create-board "+example)
}

func (i *initializer) linkedBoard(ctx context.Context, boards []client.Board) int {
	remotes, err := i.checkout(i.root).RemoteURLs(ctx)
	if err != nil {
		return -1
	}
	return slices.IndexFunc(boards, func(b client.Board) bool {
		return b.Repository != "" && slices.ContainsFunc(remotes, func(remote string) bool {
			return strings.EqualFold(repositoryOf(remote), b.Repository)
		})
	})
}

func (i *initializer) existingBoard(ctx context.Context, key string) (client.Board, error) {
	found, err := i.api.Board(ctx, key)
	if output.CodeOf(err) == contract.NotFound {
		return client.Board{}, &client.Error{Code: contract.NotFound, Message: "not set up: there is no board " + key + " on " + i.instance.Name + "; create it with --create-board " + key, Err: err}
	}
	if err != nil {
		return client.Board{}, err
	}
	if found.Archived {
		return client.Board{}, &client.Error{Code: contract.Conflict, Message: "not set up: board " + found.Key + " is archived; restore it first with \"jobboard board restore " + found.Key + "\""}
	}
	return found, nil
}

func (i *initializer) newBoard(ctx context.Context, key string) (client.Board, error) {
	wanted := client.NewBoard{Key: key}
	err := i.question("Board name", i.repositoryName(ctx), func(answer string) error {
		if answer == "" {
			return invalidInput(flagName, "the board needs a name")
		}
		wanted.Name = answer
		return nil
	})
	if err != nil {
		return client.Board{}, err
	}
	branch, err := i.checkout(i.root).DefaultBranch(ctx)
	if err != nil {
		return client.Board{}, err
	}
	if branch == "" {
		branch = board.DefaultBranch
	}
	err = i.question("Branch that finished work is merged into", branch, func(answer string) error {
		wanted.DefaultBranch = answer
		return nil
	})
	if err != nil {
		return client.Board{}, err
	}
	got, err := withStepUpOr(ctx, i.app, i.api, "not confirmed", func(opts ...client.WriteOption) (client.Acted[client.Board], error) {
		return i.api.CreateBoard(ctx, wanted, opts...)
	})
	if output.CodeOf(err) == contract.Conflict {
		if found, lookup := i.api.Board(ctx, key); lookup == nil && !found.Archived {
			err = &client.Error{Code: contract.Conflict, Message: "it exists already; link the repository to it with --board " + key, Err: err}
		}
	}
	if err != nil {
		return client.Board{}, fmt.Errorf("board %s was not created: %w", key, err)
	}
	i.boardCreated = true
	return got.Data, nil
}

func (i *initializer) offerLink(ctx context.Context, chosen client.Board) {
	repository, onGitHub := gitHubRepository(i.mainRemote(ctx))
	if !onGitHub || i.linkedAlready(ctx, chosen, repository) {
		return
	}
	status, err := i.api.InstanceStatus(ctx)
	if err == nil {
		if !status.GitHubConfigured {
			return
		}
		i.notLinkedTo = repository
		if !i.yes && !i.ask(i.in, "Link board "+chosen.Key+" to the GitHub repository "+repository+"?") {
			return
		}
		err = i.linkBoard(ctx, chosen.Key, repository)
	}
	if err != nil {
		i.notLinkedTo = repository
		i.out.Warning("board " + chosen.Key + " is not linked to " + repository + ": " + strings.TrimSuffix(err.Error(), runAgain))
	}
}

func (i *initializer) linkBoard(ctx context.Context, key, repository string) error {
	current, err := i.api.Board(ctx, key)
	if err != nil {
		return err
	}
	if i.linkedAlready(ctx, current, repository) {
		i.notLinkedTo = ""
		return nil
	}
	owner, name, _ := strings.Cut(repository, "/")
	got, err := withStepUpOr(ctx, i.app, i.api, "not confirmed", func(opts ...client.WriteOption) (client.Acted[client.LinkedBoard], error) {
		return i.api.LinkRepository(ctx, key, owner, name, opts...)
	})
	linked := got.Data.Board
	if output.CodeOf(err) == contract.OutcomeUnknown {
		if found, lookup := i.api.Board(ctx, key); lookup == nil && found.Repository != "" {
			linked, err = found, nil
		}
	}
	if err != nil {
		return err
	}
	i.linkedTo, i.notLinkedTo = linked.Repository, ""
	i.out.Prompt("Linked board " + linked.Key + " to " + linked.Repository + "; default branch: " + linked.DefaultBranch + "\n")
	return nil
}

func (i *initializer) linkedAlready(ctx context.Context, current client.Board, repository string) bool {
	if current.Repository == "" {
		return false
	}
	remotes, err := i.checkout(i.root).RemoteURLs(ctx)
	if err != nil || !slices.ContainsFunc(remotes, func(remote string) bool {
		found, onGitHub := gitHubRepository(remote)
		return onGitHub && strings.EqualFold(found, current.Repository)
	}) {
		i.out.Notice("board " + current.Key + " is already linked to " + current.Repository + ", not to " + repository + "; the link was not changed")
	}
	return true
}

func gitHubRepository(remote string) (string, bool) {
	host, path, _ := strings.Cut(remote, ":")
	host = host[strings.LastIndex(host, "@")+1:]
	if strings.Contains(remote, "://") {
		address, err := url.Parse(remote)
		if err != nil {
			return "", false
		}
		host, path = address.Hostname(), address.Path
	}
	repository := strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, name, _ := strings.Cut(repository, "/")
	return repository, strings.EqualFold(host, board.RepositoryHost) && validate.GitHubRepository(owner, name) == nil
}

func (i *initializer) ChooseProducts(_ context.Context, found, suggested []string) (products []string, err error) {
	about := "\nAgent products to support:\n"
	for _, product := range repoinit.Products() {
		about += fmt.Sprintf("  %-6s  %s\n", repoinit.ProductList([]string{product.Key}), product.Name)
	}
	if len(found) > 0 {
		about += "Found in this repository: " + strings.Join(found, ", ") + "\n"
	}
	if !i.yes {
		i.out.Prompt(sanitize.Terminal(about))
	}
	err = i.question("Products, separated by a comma", repoinit.ProductList(suggested), func(answer string) (err error) {
		products, err = repoinit.ParseProducts(answer)
		return err
	})
	return products, err
}
