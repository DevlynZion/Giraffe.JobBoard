//go:build !e2e

package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestNormalBuildCannotSeedASession(t *testing.T) {
	c := newTestCLI(t)
	_, stdout, stderr := c.run("server", "seed-session", "alice", "--data-dir", t.TempDir())
	if !strings.Contains(stderr, `unknown command "seed-session"`) {
		t.Errorf("server seed-session: %q, %q; want an unknown command", stdout, stderr)
	}
	a, _ := c.app()
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		if strings.Contains(cmd.Name(), "seed") {
			t.Errorf("a normal build has the command %q", cmd.CommandPath())
		}
		for _, sub := range cmd.Commands() {
			visit(sub)
		}
	}
	visit(a.rootCommand(os.Stdout, os.Stderr))
}

func TestBuildsAndReleasesDoNotUseTheEndToEndTag(t *testing.T) {
	for _, name := range []string{"build.sh", "build.ps1", "release.sh", "../../.goreleaser.yaml"} {
		body, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), "e2e") {
			t.Errorf("%s names e2e; the build tag of the end-to-end tests must stay out of it", name)
		}
	}
}
