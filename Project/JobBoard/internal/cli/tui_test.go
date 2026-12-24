package cli

import (
	"context"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/tui"
)

func TestTUIOpensTheBoard(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		goos  string
		board string
		ascii bool
	}{
		{[]string{"tui"}, "windows", "GJ", false},
		{[]string{"tui", "--board", "ab"}, "linux", "AB", true},
	} {
		c, s := newWorkCLI(t)
		c.terminal, c.goos = true, tc.goos
		s.answers["GET boards/"+tc.board] = `{"data":{"key":"` + tc.board + `","name":"Giraffe"}}`
		a, run := c.app(tc.args...)
		var got tui.Options
		a.runTUI = func(_ context.Context, opts tui.Options) error {
			got = opts
			return nil
		}
		if code, stdout, stderr := run(); code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("%v = %d, %q, %q", tc.args, code, stdout, stderr)
		}
		if got.API == nil || got.Board.Key != tc.board || got.Board.Name != "Giraffe" || got.Instance != "Home" || got.ASCII != tc.ascii {
			t.Errorf("%v opened %+v", tc.args, got)
		}
		if !a.clientOptions("http://localhost:1").SingleAttempt {
			t.Error("the client retries by itself, which would print notices over the board")
		}
	}
}

func TestTUIRefusals(t *testing.T) {
	c, _ := newWorkCLI(t)
	c.terminal = true
	refuse := func(code int, stderr string, args ...string) {
		t.Helper()
		a, run := c.app(args...)
		a.runTUI = func(context.Context, tui.Options) error {
			t.Errorf("%v opened the board", args)
			return nil
		}
		if got, _, errText := run(); got != code || errText != stderr {
			t.Errorf("%v = %d, %q, want %d, %q", args, got, errText, code, stderr)
		}
	}
	refuse(2, "error: not_found\n", "tui", "--board", "NO")
	c.terminal = false
	refuse(13, "error: the terminal UI needs a terminal for its input and output\n", "tui")
	c.write(".jobboard/config.json", `{}`)
	c.terminal = true
	refuse(13, "error: no board chosen: pass --board, or run the command in a repository linked to a board\n", "tui")
	if code, stdout, _ := c.run("tui", "--json"); code != 13 || stdout == "" {
		t.Errorf("tui --json = %d, %q", code, stdout)
	}
}
