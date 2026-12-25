package cli

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

func TestServerHelpIsGolden(t *testing.T) {
	c := newTestCLI(t)
	var got strings.Builder
	for _, command := range []string{
		"server", "server run", "server status", "server backup", "server restore", "server export", "server import",
		"server maintenance", "server maintenance on", "server maintenance off", "server recovery-code",
		"server github", "server github set-app",
	} {
		code, stdout, stderr := c.run(append(strings.Fields(command), "--help")...)
		if code != 0 || stderr != "" {
			t.Fatalf("%s --help: %d, %q", command, code, stderr)
		}
		got.WriteString("$ jobboard " + command + " --help\n" + stdout + "\n")
	}
	path := filepath.Join("testdata", "server_help.golden")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("the help changed; check it and run go test ./internal/cli -run TestServerHelpIsGolden -update\n%s", got.String())
	}
}

func TestServerCommandsShareTheDataFolderFlag(t *testing.T) {
	c := newTestCLI(t)
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, true)
	for _, args := range [][]string{
		{"server", "--data-dir", dir, "maintenance", "on"},
		{"server", "maintenance", "--data-dir", dir, "off"},
		{"server", "status", "--data-dir", dir},
	} {
		if code, _, stderr := c.run(args...); code != 0 {
			t.Errorf("%v: %d, %q", args, code, stderr)
		}
	}
}
