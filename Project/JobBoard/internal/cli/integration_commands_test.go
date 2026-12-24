package cli

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

func TestCommandsOfTheAgentIntegrationExist(t *testing.T) {
	notBuiltYet := []string{"RepoUpgrade", "RepoRemove"}
	for name, line := range repoinit.Commands() {
		words := strings.Fields(line)
		cmd, rest, err := NewRootCommand(BuildInfo{}, io.Discard, io.Discard).Find(words[1:])
		if err == nil {
			err = cmd.ParseFlags(rest)
		}
		found := err == nil && cmd.HasParent() && len(cmd.Flags().Args()) == 0
		if !found && !slices.Contains(notBuiltYet, name) {
			t.Errorf("%s: %q is not a command: %v", name, line, err)
		}
	}
	for line, flags := range map[string][]string{
		"show": {"json"}, "board show": {"json"}, "whoami": {"json"}, "list": {"holder", "column"},
		"release": {"to"}, "comment": {"message"}, "request-changes": {"message"},
	} {
		cmd, _, err := NewRootCommand(BuildInfo{}, io.Discard, io.Discard).Find(strings.Fields(line))
		if err != nil {
			t.Fatal(err)
		}
		for _, flag := range flags {
			if cmd.Flag(flag) == nil {
				t.Errorf("%s has no option --%s", line, flag)
			}
		}
		if slices.Contains(flags, "message") && cmd.Flags().ShorthandLookup("m") == nil {
			t.Errorf("%s has no option -m", line)
		}
	}
}
