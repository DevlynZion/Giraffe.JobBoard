package service

import (
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

type fakeOS struct {
	calls  []string
	exits  map[string]int
	onCall func(call string)
}

func (f *fakeOS) run(_ context.Context, program string, args ...string) (string, int, error) {
	call := strings.Join(append([]string{program}, args...), " ")
	f.calls = append(f.calls, call)
	if f.onCall != nil {
		f.onCall(call)
	}
	for part, exit := range f.exits {
		if strings.Contains(call, part) {
			return "refused", exit, nil
		}
	}
	return "", 0, nil
}

func (f *fakeOS) want(t *testing.T, want ...string) {
	t.Helper()
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(f.calls, "\n"), strings.Join(want, "\n"))
	}
	f.calls = nil
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("%s differs; check it and run go test ./internal/platform/service -update\n%s", name, got)
	}
}

func unixItem() Item {
	return Item{Name: "default", Program: "/Users/ada/.local/bin/jobboard", Args: []string{"server", "run", "--data-dir", "/Users/ada/R&D 100%/$x/default"}}
}

func windowsItem() Item {
	return Item{Name: "default", Program: `C:\Users\Ada L\AppData\Local\Programs\jobboard\jobboard.exe`, Args: []string{"server", "run", "--data-dir", `C:\Users\Ada L\R&D\default`}}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wantEnabled(t *testing.T, m Manager, want bool) {
	t.Helper()
	if got, err := m.Enabled(t.Context(), "default"); err != nil || got != want {
		t.Errorf("Enabled = %v, %v, want %v", got, err, want)
	}
}

func wantFile(t *testing.T, path string, want bool) {
	t.Helper()
	if got, err := exists(path); err != nil || got != want {
		t.Errorf("%s exists = %v, %v, want %v", path, got, err, want)
	}
}

func wantKeptWithNewDefinition(t *testing.T, m Manager, path string) {
	t.Helper()
	moved := unixItem()
	moved.Program = "/opt/moved/jobboard"
	if err := m.Enable(t.Context(), moved, true); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a refused start of an enabled instance: %v", err)
	}
	wantEnabled(t, m, true)
	body, err := os.ReadFile(filepath.Clean(path))
	if err != nil || !strings.Contains(string(body), moved.Program) {
		t.Errorf("%s = %q, %v, without %s", path, body, err, moved.Program)
	}
}

func TestDefinitionsAreGolden(t *testing.T) {
	task, err := scheduledTasks{userID: "S-1-5-21-1-2-3-1001"}.definition(windowsItem())
	must(t, err)
	golden(t, "task.xml.golden", task)
	plist, err := launchAgents{userID: "501"}.definition(unixItem())
	must(t, err)
	golden(t, "launchagent.plist.golden", plist)
	unit, err := userUnits{}.definition(unixItem())
	must(t, err)
	golden(t, "systemd.service.golden", unit)
}

func TestDefinitionsRefuseWhatTheyCannotHold(t *testing.T) {
	item := unixItem()
	item.Args = append(item.Args, "two\nlines")
	for _, define := range []func(Item) (string, error){scheduledTasks{}.definition, launchAgents{}.definition, userUnits{}.definition} {
		if _, err := define(item); err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("a control character: %v", err)
		}
	}
	for _, arg := range []string{`C:\data\`, `a"b`} {
		if _, err := (scheduledTasks{}).definition(Item{Name: "default", Program: "jobboard.exe", Args: []string{arg}}); err == nil {
			t.Errorf("%q was accepted in a scheduled task", arg)
		}
	}
}

func TestSystemdQuoting(t *testing.T) {
	if got, want := quoteSystemd(`a "b" \c %h`), `"a \"b\" \\c %%h"`; got != want {
		t.Errorf("quoteSystemd = %s, want %s", got, want)
	}
}

func TestScheduledTaskCommands(t *testing.T) {
	const task = "JobBoard-default-S-1-5-21-7"
	osys := &fakeOS{exits: map[string]int{"/Query": int(taskNotFound)}}
	const query = "schtasks /Query /TN " + task + " /HRESULT"
	var file string
	osys.onCall = func(call string) {
		_, rest, found := strings.Cut(call, "/XML ")
		if !found {
			return
		}
		path := strings.TrimSuffix(rest, " /F")
		body, err := os.ReadFile(filepath.Clean(path))
		must(t, err)
		units := make([]uint16, len(body)/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(body[2*i:])
		}
		file = string(utf16.Decode(units))
		osys.calls[len(osys.calls)-1] = strings.Replace(call, path, "FILE", 1)
	}
	m := scheduledTasks{run: osys.run, userID: "S-1-5-21-7"}
	must(t, m.Enable(t.Context(), windowsItem(), true))
	osys.want(t, query, "schtasks /Create /TN "+task+" /XML FILE /F", "schtasks /Run /TN "+task)
	osys.exits = nil
	definition, err := m.definition(windowsItem())
	must(t, err)
	if want := "\ufeff" + strings.ReplaceAll(definition, "\n", "\r\n"); file != want {
		t.Errorf("task file = %q, want %q", file, want)
	}
	must(t, m.Enable(t.Context(), windowsItem(), false))
	osys.want(t, query, "schtasks /Create /TN "+task+" /XML FILE /F")
	must(t, m.Start(t.Context(), "default"))
	must(t, m.Disable(t.Context(), "default", true))
	wantEnabled(t, m, true)
	osys.want(t, "schtasks /Run /TN "+task, "schtasks /Delete /TN "+task+" /F", "schtasks /Query /TN "+task+" /HRESULT")

	for _, exit := range []int{2147942402, -2147024894} {
		osys.exits = map[string]int{"/Query": exit}
		wantEnabled(t, m, false)
	}
	osys.exits = map[string]int{"/Query": 5}
	if _, err := m.Enabled(t.Context(), "default"); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a failed query: %v", err)
	}

	osys.calls = nil
	if err := m.Enable(t.Context(), windowsItem(), true); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("Enable after a failed query: %v", err)
	}
	osys.want(t, query)

	osys.exits = map[string]int{"/Query": int(taskNotFound), "/Run": 1}
	if err := m.Enable(t.Context(), windowsItem(), true); err == nil || !strings.Contains(err.Error(), "exit code 1: refused") {
		t.Errorf("a task that does not start: %v", err)
	}
	osys.want(t, query, "schtasks /Create /TN "+task+" /XML FILE /F", "schtasks /Run /TN "+task, "schtasks /Delete /TN "+task+" /F")

	osys.exits = map[string]int{"/Run": 1}
	moved := windowsItem()
	moved.Program = `D:\jobboard.exe`
	if err := m.Enable(t.Context(), moved, true); err == nil || !strings.Contains(err.Error(), "exit code 1: refused") {
		t.Errorf("an enabled task that does not start: %v", err)
	}
	osys.want(t, query, "schtasks /Create /TN "+task+" /XML FILE /F", "schtasks /Run /TN "+task)
	if !strings.Contains(file, moved.Program) {
		t.Errorf("the enabled task has the definition %q, without %s", file, moved.Program)
	}
}

func TestLaunchAgentCommands(t *testing.T) {
	const target = "gui/501/giraffe.jobboard.default"
	osys := &fakeOS{exits: map[string]int{"print": 113}}
	m := launchAgents{run: osys.run, home: t.TempDir(), userID: "501"}
	plist := filepath.Join(m.home, "Library", "LaunchAgents", "giraffe.jobboard.default.plist")
	wantEnabled(t, m, false)
	must(t, m.Enable(t.Context(), unixItem(), true))
	osys.want(t, "launchctl enable "+target, "launchctl print "+target, "launchctl bootstrap gui/501 "+plist)
	wantEnabled(t, m, true)
	must(t, m.Enable(t.Context(), unixItem(), false))
	osys.want(t, "launchctl enable "+target)

	osys.exits = nil
	must(t, m.Start(t.Context(), "default"))
	osys.want(t, "launchctl print "+target, "launchctl bootout "+target, "launchctl bootstrap gui/501 "+plist)

	must(t, m.Disable(t.Context(), "default", true))
	osys.want(t)
	wantEnabled(t, m, false)
	must(t, m.Disable(t.Context(), "default", false))
	osys.want(t, "launchctl print "+target, "launchctl bootout "+target)

	osys.exits = map[string]int{"bootstrap": 5}
	if err := m.Enable(t.Context(), unixItem(), true); err == nil {
		t.Error("a refused bootstrap was not reported")
	}
	wantFile(t, plist, false)

	for _, refused := range []string{"bootstrap", "launchctl enable"} {
		osys.exits = nil
		must(t, m.Enable(t.Context(), unixItem(), true))
		osys.exits = map[string]int{refused: 5}
		wantKeptWithNewDefinition(t, m, plist)
	}
}

func TestSystemdCommands(t *testing.T) {
	osys := &fakeOS{}
	m := userUnits{run: osys.run, configDir: t.TempDir()}
	unit := filepath.Join(m.configDir, "systemd", "user", "jobboard-default.service")
	must(t, m.Enable(t.Context(), unixItem(), true))
	osys.want(t, "systemctl --user daemon-reload", "systemctl --user enable --now jobboard-default.service")
	wantFile(t, unit, true)
	must(t, m.Enable(t.Context(), unixItem(), false))
	osys.want(t, "systemctl --user daemon-reload", "systemctl --user enable jobboard-default.service")
	must(t, m.Start(t.Context(), "default"))
	osys.want(t, "systemctl --user start jobboard-default.service")

	wantEnabled(t, m, false)
	must(t, writeDefinition(filepath.Join(m.configDir, "systemd", "user", "default.target.wants", "jobboard-default.service"), ""))
	wantEnabled(t, m, true)

	must(t, m.Disable(t.Context(), "default", true))
	osys.want(t, "systemctl --user disable jobboard-default.service", "systemctl --user daemon-reload")
	wantFile(t, unit, false)
	must(t, removeDefinition(filepath.Join(m.configDir, "systemd", "user", "default.target.wants", "jobboard-default.service")))

	osys.exits = map[string]int{"enable": 1}
	if err := m.Enable(t.Context(), unixItem(), true); err == nil {
		t.Error("a refused enable was not reported")
	}
	osys.want(t, "systemctl --user daemon-reload", "systemctl --user enable --now jobboard-default.service", "systemctl --user disable jobboard-default.service")
	wantFile(t, unit, false)

	must(t, writeDefinition(filepath.Join(m.configDir, "systemd", "user", "default.target.wants", "jobboard-default.service"), ""))
	wantKeptWithNewDefinition(t, m, unit)
	osys.want(t, "systemctl --user daemon-reload", "systemctl --user enable --now jobboard-default.service")
}

func TestRunProgramReportsTheExitCode(t *testing.T) {
	if _, exit, err := runProgram(t.Context(), "go", "no-such-command"); err != nil || exit == 0 {
		t.Errorf("a failing program: exit %d, %v", exit, err)
	}
	if _, _, err := runProgram(t.Context(), "jobboard-no-such-program"); err == nil {
		t.Error("a missing program was not reported")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := runProgram(ctx, "go", "version"); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled call: %v", err)
	}
}
