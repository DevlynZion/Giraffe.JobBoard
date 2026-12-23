package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type logoutData struct {
	Instance string `json:"instance"`
	Revoked  bool   `json:"revoked"`
}

func newLogoutCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign the human out: revoke the token on the instance and delete it here",
		Long: "Revoke the token that jobboard login stored for the instance, then delete it from this machine. If the\n" +
			"instance cannot revoke it now, the token is kept, so you can try again. --token and JOBBOARD_TOKEN are not used.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			store, instance, err := a.chooseInstance()
			if err != nil {
				return err
			}
			creds, err := a.credentials()
			if err != nil {
				return err
			}
			key := credstore.HumanKey(instance.UID)
			token, err := creds.Get(credstore.Service, key)
			if errors.Is(err, credstore.ErrNotFound) {
				return identity.NotResolved("nobody is signed in to this instance", nil)
			}
			if err != nil {
				return identity.NotResolved("the credential store cannot be read", err)
			}
			account, err := a.revokeHumanToken(cmd.Context(), store, instance, token)
			if err != nil && !tokenIsDead(err) {
				return err
			}
			revoked := err == nil
			if err := creds.Delete(credstore.Service, key); err != nil && !errors.Is(err, credstore.ErrNotFound) {
				return identity.NotResolved("the token cannot be deleted from the credential store", err)
			}
			text := "Signed out of " + sanitize.Line(instance.Name)
			if !revoked {
				text += "; the token had already stopped working"
			}
			return a.out.As(account).Message(text, logoutData{Instance: instance.Name, Revoked: revoked})
		},
	}
}

func tokenIsDead(err error) bool {
	switch contract.CodeOf(err) {
	case contract.IdentityNotResolved, contract.AccountDisabled, contract.NotFound:
		return true
	}
	return false
}
