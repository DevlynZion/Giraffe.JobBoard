package cli

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

const (
	repoAddress = "http://localhost:7744"
	userIgnores = "# mine\n/bin/\n"
	archiveGJ   = `Board GJ on the instance is not changed; a signed-in human can archive it with "jobboard board archive GJ" (with --instance <name> when this machine knows several)` + "\n"
)

func newIntegratedCLI(t *testing.T, version string) *testCLI {
	t.Helper()
	c := newTestCLI(t)
	c.write(".gitignore", userIgnores)
	c.write("notes.md", "my notes\n")
	c.installIntegration(repoAddress, "u1", version)
	return c
}

func (c *testCLI) files() map[string]string {
	c.t.Helper()
	files := map[string]string{}
	root := os.DirFS(c.dir)
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(root, name)
		files[name] = string(body)
		return err
	})
	if err != nil {
		c.t.Fatal(err)
	}
	return files
}

func (c *testCLI) edit(name, old, replacement string) {
	c.t.Helper()
	body := c.files()[name]
	if !strings.Contains(body, old) {
		c.t.Fatalf("%s holds no %q:\n%s", name, old, body)
	}
	c.write(name, strings.Replace(body, old, replacement, 1))
}

func (c *testCLI) unchanged(before map[string]string) {
	c.t.Helper()
	if after := c.files(); !maps.Equal(after, before) {
		c.t.Errorf("files = %q\nwant %q", after, before)
	}
}

func TestRepoPreviewsAreGolden(t *testing.T) {
	for _, command := range []string{"upgrade", "remove"} {
		t.Run(command, func(t *testing.T) {
			var got strings.Builder
			for _, edited := range []bool{false, true} {
				c := newIntegratedCLI(t, "0.9.0")
				if edited {
					c.edit(".jobboard/start.sh", "echo start", "echo mine")
					c.edit(".gitignore", "/.jobboard/local/", "/.jobboard/local/*")
				}
				before := c.files()
				code, stdout, stderr := c.run("repo", command)
				if code != contract.InvalidInput.ExitCode() || stdout != "" {
					t.Errorf("exit %d, %q", code, stdout)
				}
				c.unchanged(before)
				got.WriteString("$ jobboard repo " + command + "\n" + stderr + "\n")
			}
			path := filepath.Join("testdata", "repo_"+command+".golden")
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
				t.Errorf("the preview changed; check it and run go test ./internal/cli -run TestRepoPreviewsAreGolden -update\n%s", got.String())
			}
		})
	}
}

func TestRepoUpgrade(t *testing.T) {
	c := newIntegratedCLI(t, "0.9.0")
	c.terminal, c.stdin = true, "y\n"
	code, stdout, stderr := c.run("repo", "upgrade")
	if want := "Updated the integration files to version 1.0.0\n" + notCommit + "\n"; code != 0 || stdout != want || strings.Count(stderr, "[y/N]") != 1 {
		t.Fatalf("upgrade = %d, %q, %q", code, stdout, stderr)
	}
	fresh := newIntegratedCLI(t, "1.0.0")
	c.unchanged(fresh.files())
	c.terminal = false
	c.want([]string{"repo", "upgrade"}, 0, "The integration files are up to date, version 1.0.0\n", "")
	c.want([]string{"repo", "upgrade", "--json"}, 0,
		`{"contract":"1","ok":true,"data":{"version":"1.0.0","previous_version":"1.0.0","changes":[],"left":[],"kept":[]}}`+"\n", "")
	c.unchanged(fresh.files())
}

func TestRepoUpgradeWorksInASubfolder(t *testing.T) {
	c := newIntegratedCLI(t, "0.9.0")
	root := c.dir
	c.write("src/main.txt", "")
	c.dir = filepath.Join(root, "src")
	if code, _, stderr := c.run("repo", "upgrade", "--yes"); code != 0 {
		t.Fatalf("exit %d, %q", code, stderr)
	}
	c.dir = root
	if got := c.files()[".jobboard/start.sh"]; !strings.Contains(got, "JobBoard 1.0.0") {
		t.Errorf("start.sh = %q", got)
	}
}

func TestRepoUpgradeAsksForEachFileChangedByHand(t *testing.T) {
	c := newIntegratedCLI(t, "0.9.0")
	c.edit(".jobboard/start.sh", "echo start", "echo mine")
	mine := c.files()[".jobboard/start.sh"]
	c.terminal, c.stdin = true, "y\nn\n"
	code, stdout, stderr := c.run("repo", "upgrade", "--json")
	const want = `{"contract":"1","ok":true,"data":{"version":"1.0.0","previous_version":"0.9.0","changes":[{"path":".jobboard/config.json","action":"update"}],"left":[".jobboard/start.sh"],"kept":[]}}` + "\n"
	if code != 0 || stdout != want || !strings.Contains(stderr, "+echo start\n") || !strings.Contains(stderr, "Replace your version of .jobboard/start.sh? [y/N]") {
		t.Errorf("declined = %d, %s%s", code, stdout, stderr)
	}
	if got := c.files()[".jobboard/start.sh"]; got != mine {
		t.Errorf("start.sh = %q", got)
	}
	before := c.files()
	code, stdout, _ = c.run("repo", "upgrade", "--yes")
	if code != 0 || stdout != "Nothing changed\nLeft as they are: .jobboard/start.sh\n" {
		t.Errorf("--yes = %d, %q", code, stdout)
	}
	c.unchanged(before)
	c.stdin = "y\ny\n"
	if code, _, stderr := c.run("repo", "upgrade"); code != 0 {
		t.Errorf("accepted = %d, %q", code, stderr)
	}
	c.unchanged(newIntegratedCLI(t, "1.0.0").files())
}

func TestRepoUpgradeSaysWhenTheConfigurationStaysOld(t *testing.T) {
	c := newIntegratedCLI(t, "0.9.0")
	c.edit(repoinit.ConfigPath, `"board": "GJ"`, `"board": "GK"`)
	config := c.files()[repoinit.ConfigPath]
	code, stdout, _ := c.run("repo", "upgrade", "--yes")
	const want = "Updated the integration files, but the configuration still names version 0.9.0\nLeft as they are: .jobboard/config.json\n" + notCommit + "\n"
	if code != 0 || stdout != want || c.files()[repoinit.ConfigPath] != config {
		t.Errorf("exit %d, %q", code, stdout)
	}
}

func TestRepoRemoveLeavesTheUsersContent(t *testing.T) {
	c := newTestCLI(t)
	c.write(".gitignore", userIgnores)
	c.write(".gitattributes", "*.png binary\r\n")
	c.write("CLAUDE.md", "# Rules\r\n\r\nBe kind.\r\n")
	c.write(".claude/settings.json", "{}\n")
	before := c.files()
	templates, err := repoinit.Templates()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := repoinit.PlanInstall(c.dir, templates, repoinit.Config{
		Board: "GJ", Instance: "Home", InstanceUID: "u1", Address: repoAddress, Agents: []string{repoinit.ClaudeProduct, repoinit.GenericProduct}, IntegrationVersion: "0.9.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	c.edit("CLAUDE.md", "Be kind.", "Be very kind.")
	before["CLAUDE.md"] = "# Rules\r\n\r\nBe very kind.\r\n"
	a, run := c.app("repo", "remove", "--yes")
	a.templates = repoinit.Templates
	if code, stdout, stderr := run(); code != 0 || stdout != "Removed the integration from this repository\n"+notCommit+"\n"+archiveGJ {
		t.Errorf("remove = %d, %q, %q", code, stdout, stderr)
	}
	c.unchanged(before)
	if _, err := os.Stat(filepath.Join(c.dir, ".jobboard")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(".jobboard is still there: %v", err)
	}
	c.want([]string{"repo", "remove"}, 0, "Nothing to remove: JobBoard is not set up in this repository\n", "")
	c.want([]string{"repo", "remove", "--json"}, 0, `{"contract":"1","ok":true,"data":{"changes":[],"left":[],"kept":[]}}`+"\n", "")
	c.unchanged(before)
}

func TestRepoRemoveAsksForWhatWasChangedByHand(t *testing.T) {
	c := newIntegratedCLI(t, "1.0.0")
	c.edit(".jobboard/start.sh", "echo start", "echo mine")
	c.edit(".gitignore", "/.jobboard/local/", "/.jobboard/local/*")
	mine := c.files()[".jobboard/start.sh"]
	c.terminal, c.stdin = true, "y\ny\nn\n"
	code, stdout, stderr := c.run("repo", "remove", "--json")
	const want = `{"contract":"1","ok":true,"data":{"board":"GJ","changes":[{"path":".gitignore","action":"remove_section"},{"path":".jobboard/config.json","action":"remove"}],"left":[".jobboard/start.sh"],"kept":[]}}` + "\n"
	if code != 0 || stdout != want || !strings.Contains(stderr, "Remove your version of the JobBoard section in .gitignore? [y/N]") || !strings.Contains(stderr, "Remove your version of .jobboard/start.sh? [y/N]") {
		t.Errorf("remove = %d, %s%s", code, stdout, stderr)
	}
	c.unchanged(map[string]string{".git": "gitdir: elsewhere", ".gitignore": userIgnores, "notes.md": "my notes\n", ".jobboard/start.sh": mine})
}

func TestRepoRemoveKeepsFilesItDidNotWrite(t *testing.T) {
	c := newIntegratedCLI(t, "1.0.0")
	c.write(".jobboard/start.sh", "#!/bin/sh\necho all mine\n")
	code, stdout, stderr := c.run("repo", "remove", "--yes", "--json")
	if code != 0 || !strings.Contains(stdout, `"kept":[".jobboard/start.sh"]`) || !strings.Contains(stderr, "keep            .jobboard/start.sh (not managed by JobBoard)\n") {
		t.Errorf("remove = %d, %s%s", code, stdout, stderr)
	}
	if got := c.files()[".jobboard/start.sh"]; got != "#!/bin/sh\necho all mine\n" {
		t.Errorf("start.sh = %q", got)
	}
}

func TestRepoRemoveWarnsAboutLocalWorktrees(t *testing.T) {
	const jobboard, claude = ".jobboard/local", ".claude/worktrees"
	for name, test := range map[string]struct {
		work string
		want []string
	}{
		"none":     {"", nil},
		"jobboard": {".jobboard/local/worktrees/one/work.txt", []string{jobboard}},
		"claude":   {".claude/worktrees/one/work.txt", []string{claude}},
		"both":     {".jobboard/local/worktrees/one/work.txt .claude/worktrees/one/work.txt", []string{jobboard, claude}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newIntegratedCLI(t, "1.0.0")
			for _, file := range strings.Fields(test.work) {
				c.write(file, "unfinished")
			}
			code, _, stderr := c.run("repo", "remove", "--yes")
			want := ""
			for _, folder := range test.want {
				want += "warning: " + folder + " is still there, with the worktrees that agents use on this machine, and git no longer ignores it\n"
			}
			if code != 0 || !strings.HasSuffix(stderr, want) || strings.Count(stderr, "warning: ") != len(test.want) {
				t.Errorf("remove = %d, %q; want the warnings %q", code, stderr, want)
			}
			for _, file := range strings.Fields(test.work) {
				if c.files()[file] != "unfinished" {
					t.Errorf("%s is gone", file)
				}
			}
		})
	}
}

func TestRepoRemoveWithoutAskingLeavesWhatWasChangedByHand(t *testing.T) {
	c := newIntegratedCLI(t, "1.0.0")
	c.edit(".jobboard/start.sh", "echo start", "echo mine")
	mine := c.files()[".jobboard/start.sh"]
	code, stdout, _ := c.run("repo", "remove", "--yes")
	const want = "Removed the rest of the integration from this repository\nLeft as they are: .jobboard/start.sh\n" + notCommit + "\n" + archiveGJ
	if code != 0 || stdout != want || c.files()[".jobboard/start.sh"] != mine {
		t.Errorf("remove = %d, %q", code, stdout)
	}
}

func TestRepoRemovePrintsNoCommandFromTheConfiguration(t *testing.T) {
	c := newIntegratedCLI(t, "1.0.0")
	c.edit(repoinit.ConfigPath, `"board": "GJ"`, `"board": "GJ; rm x"`)
	code, stdout, _ := c.run("repo", "remove", "--yes")
	if code != 0 || strings.Contains(stdout, "rm x") || !strings.Contains(stdout, `"jobboard board archive <KEY>"`) {
		t.Errorf("remove = %d, %q", code, stdout)
	}
}

func TestRepoRefusals(t *testing.T) {
	const newer = "error: nothing changed: the integration has version 1.1.0, which is newer than this jobboard 1.0.0; upgrade jobboard on this machine\n"
	for _, tc := range []struct {
		name    string
		command string
		setup   func(c *testCLI)
		code    int
		stderr  string
	}{
		{"upgrade with a board", "upgrade --board GJ", nil, 13, "error: leave out --board: " + notByBoard + "\n"},
		{"remove with a board", "remove --board GJ", nil, 13, "error: leave out --board: " + notByBoard + "\n"},
		{"upgrade outside a repository", "upgrade", func(c *testCLI) { c.dir = c.t.TempDir() }, 13, "error: this folder is not in a git repository\n"},
		{"remove outside a repository", "remove", func(c *testCLI) { c.dir = c.t.TempDir() }, 13, "error: this folder is not in a git repository\n"},
		{"upgrade without the integration", "upgrade", func(c *testCLI) {
			if err := os.Remove(filepath.Join(c.dir, ".jobboard", "config.json")); err != nil {
				c.t.Fatal(err)
			}
		}, 13, "error: JobBoard is not set up in this repository; set it up with \"jobboard init\"\n"},
		{"upgrade of a newer integration", "upgrade --yes", func(c *testCLI) { c.installIntegration(repoAddress, "u1", "1.1.0") }, 5, newer},
		{"upgrade declined", "upgrade", func(c *testCLI) { c.terminal, c.stdin = true, "n\n" }, 1, "[y/N] error: nothing changed: the changes were not confirmed\n"},
		{"remove declined", "remove", func(c *testCLI) { c.terminal = true }, 1, "[y/N] error: nothing changed: the changes were not confirmed\n"},
		{"upgrade with a broken configuration", "upgrade", func(c *testCLI) { c.write(repoinit.ConfigPath, "{") }, 13, "error: repoinit: "},
		{"remove with a broken configuration", "remove --yes", func(c *testCLI) { c.write(repoinit.ConfigPath, "{") }, 13, "error: repoinit: "},
		{"remove with damaged markers", "remove --yes", func(c *testCLI) { c.edit(".gitignore", "# jobboard:end", "") }, 13, "error: repoinit: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newIntegratedCLI(t, "0.9.0")
			if tc.setup != nil {
				tc.setup(c)
			}
			before := c.files()
			code, stdout, stderr := c.run(append([]string{"repo"}, strings.Fields(tc.command)...)...)
			if code != tc.code || stdout != "" || !strings.Contains(stderr, tc.stderr) {
				t.Errorf("exit %d, %q, %q; want %d, %q", code, stdout, stderr, tc.code, tc.stderr)
			}
			c.unchanged(before)
		})
	}
}

func TestRepoFailureCodes(t *testing.T) {
	if err := repoFailure(nil); err != nil {
		t.Errorf("no failure = %v", err)
	}
	var coded *client.Error
	if err := repoFailure(repoinit.ErrChanged); !errors.As(err, &coded) || coded.Code != contract.Conflict {
		t.Errorf("a changed file = %v", err)
	}
	other := errors.New("disk full")
	if err := repoFailure(other); !errors.Is(err, other) || errors.As(err, &coded) && coded.Code == contract.InvalidInput {
		t.Errorf("another failure = %v", err)
	}
}
