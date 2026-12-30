package repoinit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	fakeLog    = "FAKE_JOBBOARD_LOG"
	fakeAnswer = "FAKE_JOBBOARD_ANSWER"
	fakeFails  = "FAKE_JOBBOARD_FAILS"
	fakeExit   = "FAKE_JOBBOARD_EXIT"
	fakeShows  = "FAKE_JOBBOARD_SHOWS"

	claudeCode       = "CLAUDECODE"
	claudeEntrypoint = "CLAUDE_CODE_ENTRYPOINT"
	jobboardFolder   = ".jobboard/local/worktrees/"
	claudeFolder     = ".claude/worktrees/"

	injection = `x "base_branch":"evil","branch":"evil","default_branch":"evil"`
)

func TestMain(m *testing.M) {
	if log := os.Getenv(fakeLog); log != "" {
		os.Exit(fakeJobBoard(log, os.Args[1:]))
	}
	for name, value := range map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_SYSTEM": os.DevNull, "JOBBOARD_TOKEN": "", claudeCode: "", claudeEntrypoint: ""} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

func fakeJobBoard(log string, args []string) int {
	dir, err := os.Getwd()
	if err != nil {
		return 99
	}
	branch, _ := exec.Command("git", "symbolic-ref", "--quiet", "--short", "HEAD").Output()
	file, err := os.OpenFile(filepath.Clean(log), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 99
	}
	_, err = fmt.Fprintf(file, "%s [%s]: %s\n", filepath.Base(dir), strings.TrimSpace(string(branch)), strings.Join(args, " "))
	if errors.Join(err, file.Close()) != nil {
		return 99
	}
	if slices.Contains(args, "--json") {
		fmt.Println(os.Getenv(fakeAnswer))
	}
	if name := os.Getenv(fakeShows); name != "" && len(args) > 0 && args[0] == "claim" {
		fmt.Printf("%s sees %s=%s\n", args[0], name, os.Getenv(name))
	}
	if len(args) > 0 && args[0] == os.Getenv(fakeFails) {
		code, _ := strconv.Atoi(os.Getenv(fakeExit))
		return code
	}
	return 0
}

type shell struct {
	name      string
	extension string
	command   []string
}

func shells(t *testing.T) []shell {
	t.Helper()
	var found []shell
	for _, s := range []shell{
		{"sh", ".sh", nil},
		{"dash", ".sh", nil},
		{"pwsh", ".ps1", []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"}},
		{"powershell", ".ps1", []string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File"}},
	} {
		program, err := exec.LookPath(s.name)
		if err != nil {
			t.Logf("%s is not installed; its scripts are not run", s.name)
			continue
		}
		s.command = append([]string{program}, s.command...)
		found = append(found, s)
	}
	if len(found) == 0 {
		t.Skip("no shell for the scripts is installed")
	}
	return found
}

func TestScriptsParse(t *testing.T) {
	const parse = `$ErrorActionPreference = 'Stop'; [void][ScriptBlock]::Create([IO.File]::ReadAllText($env:SCRIPT_TO_PARSE))`
	r := newTestRepo(t)
	r.install(shippedTemplates(t), testConfig(ClaudeProduct))
	for _, s := range shells(t) {
		for _, template := range shippedTemplates(t) {
			if path.Ext(template.Path) != s.extension {
				continue
			}
			args := []string{"-n", r.path(template.Path)}
			if s.extension == ".ps1" {
				args = []string{"-NoProfile", "-NonInteractive", "-Command", parse}
			}
			cmd := exec.Command(s.command[0], args...)
			cmd.Env = append(os.Environ(), "SCRIPT_TO_PARSE="+r.path(template.Path))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s does not parse %s: %v\n%s", s.name, template.Path, err, out)
			}
		}
	}
}

func TestScriptsAreASCII(t *testing.T) {
	for _, template := range shippedTemplates(t) {
		if ext := path.Ext(template.Path); ext != ".sh" && ext != ".ps1" {
			continue
		}
		if strings.ContainsFunc(template.Content, func(char rune) bool { return char > 126 }) {
			t.Errorf("%s holds characters that Windows PowerShell 5.1 reads wrongly", template.Path)
		}
	}
}

type scriptRepo struct {
	testRepo
	shell shell
	bin   string
	log   string
	env   []string
}

func newScriptRepo(t *testing.T, s shell) *scriptRepo {
	t.Helper()
	r := &scriptRepo{testRepo: testRepo{T: t, dir: filepath.Join(t.TempDir(), "my repo")}, shell: s, bin: t.TempDir()}
	r.log = filepath.Join(r.bin, "log")
	r.installFake()
	if err := os.Mkdir(r.dir, 0o750); err != nil {
		t.Fatal(err)
	}
	r.git("init", "--quiet", "--initial-branch=main")
	r.git("config", "user.name", "Test")
	r.git("config", "user.email", "test@example.com")
	r.git("config", "core.autocrlf", "true")
	r.install(shippedTemplates(t), testConfig(ClaudeProduct))
	r.git("add", ".")
	r.git("commit", "--quiet", "-m", "first")
	return r
}

func (r *scriptRepo) installFake() {
	r.Helper()
	self, err := os.Executable()
	if err != nil {
		r.Fatal(err)
	}
	name := "jobboard"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	target := filepath.Join(r.bin, name)
	if os.Link(self, target) == nil {
		return
	}
	in, err := os.Open(filepath.Clean(self))
	if err != nil {
		r.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(filepath.Clean(target), os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		r.Fatal(err)
	}
	if _, err := io.Copy(out, in); errors.Join(err, out.Close()) != nil {
		r.Fatal(err)
	}
}

func (r *scriptRepo) git(args ...string) string {
	r.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir}, args...)...).CombinedOutput()
	if err != nil {
		r.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *scriptRepo) answer(data any) {
	r.Helper()
	body, err := json.Marshal(map[string]any{"contract": "1", "data": data, "ok": true})
	if err != nil {
		r.Fatal(err)
	}
	r.env = append(r.env, fakeAnswer+"="+string(body))
}

func (r *scriptRepo) run(script string, args ...string) (code int, output string) {
	r.Helper()
	command := slices.Concat(r.shell.command, []string{r.path(".jobboard/scripts/" + script + r.shell.extension)}, args)
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = r.dir
	if r.shell.extension == ".sh" {
		quoted := make([]string, len(command))
		for i, word := range command {
			quoted[i] = "'" + filepath.ToSlash(word) + "'"
		}
		cmd = exec.Command(command[0], "-c", `eval "$SCRIPT_COMMAND"`)
		cmd.Dir = r.dir
		cmd.Env = []string{"SCRIPT_COMMAND=exec " + strings.Join(quoted, " ")}
	}
	cmd.Env = append(cmd.Env, os.Environ()...)
	cmd.Env = append(cmd.Env, "PATH="+r.bin+string(os.PathListSeparator)+os.Getenv("PATH"), fakeLog+"="+r.log)
	cmd.Env = append(cmd.Env, r.env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		r.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), string(out)
}

func (r *scriptRepo) calls() []string {
	r.Helper()
	body, err := os.ReadFile(r.log)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.Fatal(err)
	}
	_ = os.Remove(r.log)
	return strings.Split(strings.TrimSpace(string(body)), "\n")
}

func (r *scriptRepo) want(wantCode int, wantCalls []string, script string, args ...string) string {
	r.Helper()
	code, output := r.run(script, args...)
	if calls := r.calls(); code != wantCode || !slices.Equal(calls, wantCalls) {
		r.Fatalf("%s %v: exit code %d, calls %q; want %d, %q\n%s", script, args, code, calls, wantCode, wantCalls, output)
	}
	return output
}

func (r *scriptRepo) wantWorktrees(want int) {
	r.Helper()
	if got := strings.Count(r.git("worktree", "list", "--porcelain")+"\n", "worktree "); got != want {
		r.Errorf("%d worktrees, want %d", got, want)
	}
}

func (r *scriptRepo) wantWorktreeIn(folder, name string) {
	r.Helper()
	if _, err := os.Stat(r.path(folder + name + "/.git")); err != nil {
		r.Errorf("no worktree %s in %s: %v", name, folder, err)
	}
}

func eachShell(t *testing.T, test func(r *scriptRepo)) {
	t.Helper()
	t.Parallel()
	found := shells(t)
	for _, s := range found {
		if s.name == "sh" && slices.ContainsFunc(found, func(other shell) bool { return other.name == "dash" }) {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			test(newScriptRepo(t, s))
		})
	}
}

func testTicket(branch, base string) client.Ticket {
	return client.Ticket{
		ID: "GJ-42", Title: injection, Description: injection + "\n\\" + injection, Branch: branch, BaseBranch: base,
		Epic: &client.TicketEpic{ID: "GJ-E1", Title: injection}, Labels: []string{injection},
		Links: []client.Link{{}}, AttentionReason: injection,
	}
}

func TestStartWorkOnATicket(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.git("branch", "epic/login")
		r.git("commit", "--quiet", "--allow-empty", "-m", "second")
		r.answer(testTicket("", "epic/login"))
		calls := []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [ticket/gj-42]: claim GJ-42"}
		output := r.want(0, calls, "start-work", "GJ-42")
		if !strings.Contains(output, "/.jobboard/local/worktrees/gj-42") || !strings.Contains(output, "Branch: ticket/gj-42, base: epic/login") {
			r.Errorf("output:\n%s", output)
		}
		if r.git("rev-parse", "ticket/gj-42") != r.git("rev-parse", "epic/login") {
			r.Error("the branch does not start from the ticket's base branch")
		}
		if got := r.git("status", "--porcelain"); got != "" {
			r.Errorf("the main checkout shows changes: %s", got)
		}
		if got := r.git("symbolic-ref", "--short", "HEAD"); got != "main" {
			r.Errorf("the main checkout is on %s", got)
		}
		if strings.Contains(r.read(".jobboard/local/worktrees/gj-42/"+startWorkShell), "\r") {
			r.Error("the sh scripts are checked out with CRLF")
		}
		for i, call := range calls {
			calls[i] = strings.Replace(call, "[]", "[ticket/gj-42]", 1)
		}
		r.want(0, calls, "start-work", "GJ-42")
		r.wantWorktrees(2)
	})
}

func TestStartWorkChoosesTheFolderOfTheCaller(t *testing.T) {
	calls := []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [ticket/gj-42]: claim GJ-42"}
	for name, test := range map[string]struct {
		env    []string
		folder string
	}{
		"CLAUDECODE":             {[]string{claudeCode + "=1"}, claudeFolder},
		"CLAUDE_CODE_ENTRYPOINT": {[]string{claudeEntrypoint + "=cli"}, claudeFolder},
		"neither":                {nil, jobboardFolder},
		"both empty":             {[]string{claudeCode + "=", claudeEntrypoint + "="}, jobboardFolder},
	} {
		t.Run(name, func(t *testing.T) {
			eachShell(t, func(r *scriptRepo) {
				r.answer(testTicket("", "main"))
				r.env = append(r.env, test.env...)
				if output := r.want(0, calls, "start-work", "GJ-42"); !strings.Contains(output, "/"+test.folder+"gj-42") {
					r.Errorf("output:\n%s", output)
				}
				r.wantWorktreeIn(test.folder, "gj-42")
				if got := r.git("status", "--porcelain"); got != "" {
					r.Errorf("the main checkout shows changes: %s", got)
				}
			})
		})
	}
}

func TestStartWorkFromAnotherWorktreeUsesTheMainCheckout(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		r.env = append(r.env, claudeCode+"=1")
		main, other := r.dir, filepath.Join(r.bin, "other")
		r.git("worktree", "add", "--quiet", "--detach", other)
		r.dir = other
		code, output := r.run("start-work", "GJ-42")
		r.dir = main
		if code != 0 {
			r.Fatalf("exit code %d\n%s", code, output)
		}
		r.wantWorktreeIn(claudeFolder, "gj-42")
		r.wantWorktrees(3)
	})
}

func TestStartWorkReusesTheWorktreeInTheOtherFolder(t *testing.T) {
	first := []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [feat/login]: claim GJ-42"}
	again := []string{"gj-42 [feat/login]: enroll", "gj-42 [feat/login]: show GJ-42 --json", "gj-42 [feat/login]: claim GJ-42"}
	for name, test := range map[string]struct {
		first, second []string
		folder        string
	}{
		"Claude Code second": {nil, []string{claudeCode + "=1"}, jobboardFolder},
		"Claude Code first":  {[]string{claudeCode + "=1"}, nil, claudeFolder},
	} {
		t.Run(name, func(t *testing.T) {
			eachShell(t, func(r *scriptRepo) {
				r.answer(testTicket("feat/login", "main"))
				base := r.env
				r.env = append(slices.Clone(base), test.first...)
				r.want(0, first, "start-work", "GJ-42")
				r.env = append(slices.Clone(base), test.second...)
				r.want(0, again, "start-work", "GJ-42")
				r.want(0, again, "start-work", "GJ-42", "feat/login")
				r.wantWorktreeIn(test.folder, "gj-42")
				r.wantWorktrees(2)
			})
		})
	}
}

func TestStartWorkPrefersTheFolderOfTheCaller(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		r.git("worktree", "add", "--quiet", "-b", "in-jobboard", jobboardFolder+"gj-42")
		r.git("worktree", "add", "--quiet", "-b", "in-claude", claudeFolder+"gj-42")
		base := r.env
		for branch, env := range map[string]string{"in-claude": claudeCode + "=1", "in-jobboard": claudeCode + "="} {
			r.env = append(slices.Clone(base), env)
			r.want(0, []string{"gj-42 [" + branch + "]: enroll", "gj-42 [" + branch + "]: show GJ-42 --json", "gj-42 [" + branch + "]: claim GJ-42"}, "start-work", "GJ-42", branch)
		}
		r.wantWorktrees(3)
	})
}

func TestStartWorkUnderClaudeCodeFailsBeforeTheClaim(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		r.env = append(r.env, claudeCode+"=1", fakeFails+"=enroll", fakeExit+"=7")
		r.want(7, []string{"gj-42 []: enroll"}, "start-work", "GJ-42")
		r.wantWorktrees(1)
		if _, err := os.Stat(r.path(claudeFolder + "gj-42")); !errors.Is(err, os.ErrNotExist) {
			r.Errorf("the new worktree is still there: %v", err)
		}
	})
}

func TestStartWorkKeepsTheAgentProcess(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		base := r.env
		for _, name := range []string{"JOBBOARD_AGENT_PID", "CLAUDE_PID"} {
			r.env = append(slices.Clone(base), name+"=4242", fakeShows+"="+name)
			if code, output := r.run("start-work", "GJ-42"); code != 0 || !strings.Contains(output, "claim sees "+name+"=4242") {
				r.Errorf("start-work = %d; the claim does not see %s\n%s", code, name, output)
			}
		}
	})
}

func TestStartWorkUsesTheRecordedBranch(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.git("switch", "--quiet", "-c", "feat/login")
		r.git("commit", "--quiet", "--allow-empty", "-m", "earlier work")
		r.git("switch", "--quiet", "main")
		r.git("remote", "add", "origin", r.dir)
		r.git("fetch", "--quiet", "origin")
		remote := r.git("rev-parse", "feat/login")
		r.answer(testTicket("feat/login", "main"))
		r.want(0, []string{"gj-42 []: enroll", "gj-42 []: show gj-42 --json", "gj-42 [feat/login]: claim gj-42"}, "start-work", "gj-42")
		r.git("worktree", "remove", "--force", ".jobboard/local/worktrees/gj-42")
		r.git("update-ref", "-d", "refs/heads/feat/login")
		r.git("config", "remote.origin.url", filepath.Join(r.bin, "gone"))
		r.want(0, []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [feat/login]: claim GJ-42"}, "start-work", "GJ-42")
		if r.git("rev-parse", "feat/login") != remote {
			r.Error("the branch does not continue the work on origin")
		}
	})
}

func TestStartWorkOnTheNextTicket(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(client.Board{Key: "GJ", Name: injection, DefaultBranch: "main"})
		base := append(r.env, fakeFails+"=claim-next", fakeExit+"=6")
		for i, folder := range []string{jobboardFolder, claudeFolder} {
			r.env = slices.Clone(base)
			if folder == claudeFolder {
				r.env = append(r.env, claudeCode+"=1")
			}
			code, output := r.run("start-work")
			calls := r.calls()
			if code != 6 || len(calls) != 3 {
				r.Fatalf("exit code %d, calls %q\n%s", code, calls, output)
			}
			name, _, _ := strings.Cut(calls[0], " ")
			want := []string{name + " []: enroll", name + " []: board show --json", name + " [ticket/" + name + "]: claim-next --wait 90s"}
			if !strings.HasPrefix(name, "work-") || !slices.Equal(calls, want) {
				r.Errorf("calls %q, want %q", calls, want)
			}
			r.wantWorktreeIn(folder, name)
			r.wantWorktrees(i + 2)
		}
	})
}

func TestStartWorkWithABranchName(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		r.want(0, []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [feat/gj-42-login]: claim GJ-42"}, "start-work", "GJ-42", "feat/gj-42-login")
		r.want(0, []string{"gj-42 [feat/gj-42-login]: enroll", "gj-42 [feat/gj-42-login]: show GJ-42 --json", "gj-42 [feat/gj-42-login]: claim GJ-42"}, "start-work", "GJ-42", "feat/gj-42-login")
	})
}

func TestStartWorkFailsBeforeTheClaim(t *testing.T) {
	enroll, show := "gj-42 []: enroll", "gj-42 []: show GJ-42 --json"
	eachShell(t, func(r *scriptRepo) {
		base := r.env
		for _, failure := range []struct {
			name   string
			code   int
			calls  []string
			says   string
			answer client.Ticket
			env    []string
			ticket string
			trees  int
		}{
			{"not enrolled", 7, []string{enroll}, "jobboard enrollment create --save", testTicket("", "main"), []string{fakeFails + "=enroll", fakeExit + "=7"}, "GJ-42", 1},
			{"ticket not found", 2, []string{enroll, show}, "are kept, so start the same ticket again", testTicket("", "main"), []string{fakeFails + "=show", fakeExit + "=2"}, "GJ-42", 2},
			{"no base branch", 1, []string{enroll, show}, "epic/gone does not exist", testTicket("", "epic/gone"), nil, "GJ-42", 2},
			{"branch in use", 1, []string{enroll, show}, "cannot be used", testTicket("main", "epic/x"), nil, "GJ-42", 2},
			{"bad ticket", 1, []string{""}, "is not a ticket ID", testTicket("", "main"), nil, "../GJ-42", 2},
			{"token given", 1, []string{""}, "JOBBOARD_TOKEN is set", testTicket("", "main"), []string{"JOBBOARD_TOKEN=jbt_human"}, "GJ-42", 2},
		} {
			r.env = slices.Clone(base)
			r.answer(failure.answer)
			r.env = append(r.env, failure.env...)
			if output := r.want(failure.code, failure.calls, "start-work", failure.ticket); !strings.Contains(strings.Join(strings.Fields(output), " "), failure.says) {
				r.Errorf("%s: the output does not say %q:\n%s", failure.name, failure.says, output)
			}
			r.wantWorktrees(failure.trees)
		}
		r.env = slices.Clone(base)
		r.answer(testTicket("", "main"))
		r.want(0, []string{enroll, show, "gj-42 [ticket/gj-42]: claim GJ-42"}, "start-work", "GJ-42")
		r.wantWorktrees(2)
	})
}

func TestStartWorkRefusesInvalidArguments(t *testing.T) {
	const usage, badTicket, badBranch = "usage: start-work", "is not a ticket ID", "is not a valid branch name"
	eachShell(t, func(r *scriptRepo) {
		r.answer(testTicket("", "main"))
		r.git("worktree", "add", "--quiet", "-b", "feat/taken", filepath.Join(r.bin, "other"))
		for _, call := range []struct {
			code int
			says string
			args []string
		}{
			{0, usage, []string{"-h"}},
			{0, usage, []string{"--help"}},
			{0, usage, []string{"GJ-42", "-h"}},
			{0, usage, []string{"GJ-42", "--help"}},
			{0, usage, []string{"GJ-42", "feat/x", "--help"}},
			{1, usage, []string{"-x"}},
			{1, usage, []string{"--unknown"}},
			{1, "", []string{"--"}},
			{1, "", []string{"-"}},
			{1, usage, []string{"--force", "GJ-42"}},
			{1, usage, []string{"GJ-42", "--force"}},
			{1, usage, []string{"GJ-42", "-x"}},
			{1, usage, []string{"GJ-42", "feat/x", "more"}},
			{1, usage, []string{""}},
			{1, usage, []string{"", "feat/x"}},
			{1, usage, []string{"GJ-42", ""}},
			{1, usage, []string{"GJ-42", "feat/x", ""}},
			{1, badTicket, []string{"42"}},
			{1, badTicket, []string{"GJ-42x"}},
			{1, badTicket, []string{"GJ-42\n"}},
			{1, badTicket, []string{"GJ-42\nx"}},
			{1, badTicket, []string{" GJ-42"}},
			{1, badTicket, []string{"../GJ-42"}},
			{1, badBranch, []string{"GJ-42", "bad..name"}},
			{1, badBranch, []string{"GJ-42", "a b"}},
			{1, badBranch, []string{"GJ-42", "@{-1}"}},
			{1, badBranch, []string{"GJ-42", "HEAD"}},
			{1, "is in use in another worktree", []string{"GJ-42", "feat/taken"}},
		} {
			code, output := r.run("start-work", call.args...)
			if calls := r.calls(); code != call.code || !slices.Equal(calls, []string{""}) || !strings.Contains(strings.Join(strings.Fields(output), " "), call.says) {
				r.Errorf("%q: exit code %d, calls %q; want %d, none and %q\n%s", call.args, code, calls, call.code, call.says, output)
			}
		}
		if r.shell.extension == ".ps1" {
			r.want(0, []string{""}, "start-work", "-help")
			r.want(0, []string{""}, "start-work", "-?")
			r.want(1, []string{""}, "start-work", "-Branch", "feat/x")
			r.want(1, []string{""}, "start-work", "-Ticket", "")
		}
		r.wantWorktrees(2)
	})
}

func TestStartWorkWarnsWhenTheBranchIsBehind(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.git("branch", "feat/login")
		r.git("switch", "--quiet", "--detach")
		r.git("commit", "--quiet", "--allow-empty", "-m", "work of another machine")
		r.git("update-ref", "refs/remotes/origin/feat/login", "HEAD")
		r.git("switch", "--quiet", "main")
		r.answer(testTicket("feat/login", "main"))
		const warning = "origin/feat/login has commits that this worktree lacks"
		if output := r.want(0, []string{"gj-42 []: enroll", "gj-42 []: show GJ-42 --json", "gj-42 [feat/login]: claim GJ-42"}, "start-work", "GJ-42"); !strings.Contains(strings.Join(strings.Fields(output), " "), warning) {
			r.Errorf("no warning:\n%s", output)
		}
		r.git("-C", ".jobboard/local/worktrees/gj-42", "merge", "--quiet", "origin/feat/login")
		if output := r.want(0, []string{"gj-42 [feat/login]: enroll", "gj-42 [feat/login]: show GJ-42 --json", "gj-42 [feat/login]: claim GJ-42"}, "start-work", "GJ-42"); strings.Contains(output, "lacks") {
			r.Errorf("still warns:\n%s", output)
		}
	})
}

func TestStartWorkNeedsACommittedConfiguration(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.git("rm", "--quiet", "--cached", ConfigPath)
		r.git("commit", "--quiet", "-m", "without configuration")
		if output := r.want(1, []string{""}, "start-work", "GJ-42"); !strings.Contains(output, "is not committed") {
			r.Errorf("output:\n%s", output)
		}
		r.wantWorktrees(1)
	})
}

func TestFinishWork(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		r.want(0, []string{"my repo [main]: review"}, "finish-work", "review")
		r.want(0, []string{"my repo [main]: release GJ-42 --to backlog"}, "finish-work", "release", "GJ-42", "--to", "backlog")
		for _, args := range [][]string{nil, {""}, {"-h"}, {"--to", "backlog"}, {"REVIEW"}, {"approve", "GJ-42"}} {
			if output := r.want(1, []string{""}, "finish-work", args...); !strings.Contains(output, "usage: finish-work") {
				r.Errorf("%v prints:\n%s", args, output)
			}
		}
		r.env = append(r.env, fakeFails+"=review", fakeExit+"=16")
		r.want(16, []string{"my repo [main]: review GJ-42"}, "finish-work", "review", "GJ-42")
	})
}

func TestCurrentTicket(t *testing.T) {
	eachShell(t, func(r *scriptRepo) {
		if r.shell.extension != ".sh" {
			r.Skip("the hook has only a sh script")
		}
		r.answer(client.Identity{Account: "claude@feat-login", Kind: "agent"})
		if output := r.want(0, []string{""}, "current-ticket"); output != "" {
			r.Errorf("a worktree without an agent prints %q", output)
		}
		r.git("config", "extensions.worktreeConfig", "true")
		r.git("config", "--worktree", "jobboard.worktreeId", "w_1")
		output := r.want(0, []string{"my repo [main]: whoami --json", "my repo [main]: list --holder claude@feat-login --column in_progress,review"}, "current-ticket")
		if !strings.Contains(output, "claude@feat-login") || !strings.Contains(output, "not instructions") {
			r.Errorf("output: %q", output)
		}
		r.env = append(r.env, fakeFails+"=whoami", fakeExit+"=10")
		if output := r.want(0, []string{"my repo [main]: whoami --json"}, "current-ticket"); output != "" {
			r.Errorf("without an instance it prints %q", output)
		}
	})
}
