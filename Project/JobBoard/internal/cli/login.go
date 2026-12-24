package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const (
	signInWait         = 10 * time.Minute
	maxClientLabelRune = 200
)

type loginData struct {
	Instance string `json:"instance"`
	Account  string `json:"account"`
}

func newLoginCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Sign in to the instance as a human, by approving in the browser",
		Long: "Print a link and a code, and wait up to 10 minutes until you approve the sign-in with your passkey in a\n" +
			"browser where you are signed in. The token is kept in this user's protected credential storage.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, instance, _, err := a.connectedInstance(cmd.Context())
			if err != nil {
				return err
			}
			got, err := a.signInHuman(cmd.Context(), store, instance)
			if err != nil {
				return err
			}
			return a.out.As(got.Account).Message(
				"Signed in as "+sanitize.Line(got.Account),
				loginData{Instance: instance.Name, Account: got.Account},
			)
		},
	}
}

func (a *app) signInHuman(ctx context.Context, store *client.InstanceStore, instance client.Instance) (client.CollectedSignIn, error) {
	creds, err := a.credentials()
	if err != nil {
		return client.CollectedSignIn{}, err
	}
	api, err := a.open(store, instance, identity.Identity{}, nil)
	if err != nil {
		return client.CollectedSignIn{}, err
	}
	got, err := a.approveInBrowser(ctx, api, instance)
	if err != nil {
		return client.CollectedSignIn{}, err
	}
	if err := creds.Set(credstore.Service, credstore.HumanKey(instance.UID), got.Token); err != nil {
		a.dropToken(ctx, store, instance, got.Token)
		return client.CollectedSignIn{}, identity.NotResolved("the token cannot be stored", err)
	}
	return got, nil
}

func (a *app) credentials() (credstore.Store, error) {
	creds, err := a.openCreds()
	if err != nil {
		return nil, identity.NotResolved("the credential store cannot be opened", err)
	}
	return creds, nil
}

func (a *app) approveInBrowser(parent context.Context, api *client.Client, instance client.Instance) (client.CollectedSignIn, error) {
	ctx, cancel := context.WithTimeout(parent, a.signInWait)
	defer cancel()
	signIn, err := api.StartSignIn(ctx, a.clientLabel())
	if err != nil {
		return client.CollectedSignIn{}, err
	}
	a.out.Prompt(fmt.Sprintf("To sign in to %s, open this link in a browser where you are signed in:\n\n  %s\n\n"+
		"Approve only if the page shows the code %s. Waiting up to 10 minutes.\n",
		sanitize.Line(instance.Name), sanitize.Line(signIn.ApproveURL), sanitize.Line(signIn.UserCode)))
	if !onInstance(signIn.ApproveURL, instance.Address) || a.openBrowser(signIn.ApproveURL) != nil {
		a.out.Notice("the browser was not opened; open the link yourself")
	}
	for {
		got, err := api.CollectSignIn(ctx, signIn)
		switch {
		case err != nil && ctx.Err() != nil && parent.Err() == nil:
			return client.CollectedSignIn{}, errSignInExpired()
		case err != nil:
			return client.CollectedSignIn{}, err
		}
		switch got.Status {
		case client.SignInPending:
		case client.SignInRejected:
			return client.CollectedSignIn{}, &client.Error{Code: contract.Forbidden, Message: "not signed in: the sign-in was rejected in the browser"}
		case client.SignInExpired:
			return client.CollectedSignIn{}, errSignInExpired()
		case client.SignInCollected:
			if got.Token == "" {
				return client.CollectedSignIn{}, identity.NotResolved("the instance approved the sign-in without a token", nil)
			}
			return got, nil
		default:
			return client.CollectedSignIn{}, fmt.Errorf("not signed in: the instance answered with the unknown status %q", got.Status)
		}
	}
}

func errSignInExpired() error {
	return identity.NotResolved("the sign-in expired before it was approved; run jobboard login again", nil)
}

func (a *app) clientLabel() string {
	label := "jobboard " + a.info.Version
	if host, err := os.Hostname(); err == nil && host != "" {
		label += " on " + host
	}
	runes := []rune(sanitize.Line(label))
	return string(runes[:min(len(runes), maxClientLabelRune)])
}

func (a *app) dropToken(ctx context.Context, store *client.InstanceStore, instance client.Instance, token string) {
	if _, err := a.revokeHumanToken(ctx, store, instance, token); err != nil {
		a.out.Warning("the new token is still valid on the instance; revoke it there: " + err.Error())
	}
}

func (a *app) revokeHumanToken(ctx context.Context, store *client.InstanceStore, instance client.Instance, token string) (account string, err error) {
	api, err := a.open(store, instance, identity.Identity{Token: token, Source: client.TokenFromStore}, nil)
	if err != nil {
		return "", err
	}
	me, err := api.WhoAmI(ctx)
	if err != nil {
		return "", err
	}
	if me.TokenID == 0 {
		return "", errors.New("the instance did not name the token to revoke")
	}
	revoked, err := api.RevokeToken(ctx, me.TokenID)
	return revoked.ActedAs, err
}
