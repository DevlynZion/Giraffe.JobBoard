package cli

import (
	"os"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

func TestEnvironmentNamesInAnyCase(t *testing.T) {
	for _, name := range []string{identity.TokenEnv, identity.AgentEnv, "CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "GEMINI_CLI"} {
		t.Setenv(name, "")
	}
	creds := credstore.NewMemory()
	if err := creds.Set(credstore.Service, credstore.HumanKey("u1"), "jbt_human"); err != nil {
		t.Fatal(err)
	}
	resolve := func() (identity.Identity, error) {
		r := identity.Resolver{
			Instance:    client.Instance{UID: "u1"},
			Env:         environment(),
			Interactive: func() bool { return true },
			OpenCreds:   func() (credstore.Store, error) { return creds, nil },
		}
		return r.Resolve(t.Context())
	}
	for _, sign := range []string{"jobboard_agent", "claudecode", "Codex_Home"} {
		t.Run(sign, func(t *testing.T) {
			setInCase(t, sign, "1")
			if who, err := resolve(); contract.CodeOf(err) != contract.NotEnrolled {
				t.Errorf("identity = %+v, %v; want not_enrolled", who, err)
			}
		})
	}
	setInCase(t, "jobboard_token", "from-env")
	if who, err := resolve(); err != nil || who != (identity.Identity{Token: "from-env", Source: client.TokenFromEnv}) {
		t.Errorf("identity = %+v, %v; want the token of the environment", who, err)
	}
}

func setInCase(t *testing.T, name, value string) {
	t.Helper()
	t.Setenv(name, value)
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv(name, value); err != nil {
		t.Fatal(err)
	}
}
