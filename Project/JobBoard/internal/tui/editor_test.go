package tui

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestEditorCommand(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value, goos string
		want        []string
	}{
		{"", "windows", []string{"notepad"}},
		{"  ", "linux", []string{"vi"}},
		{`""`, "darwin", []string{"vi"}},
		{"no-such-editor --wait", "linux", []string{"no-such-editor", "--wait"}},
		{`"C:\Program Files\e.exe"  -n 'a b'`, "windows", []string{`C:\Program Files\e.exe`, "-n", "a b"}},
		{self, "linux", []string{self}},
	} {
		if got := editorCommand(tc.value, tc.goos); !slices.Equal(got, tc.want) {
			t.Errorf("editorCommand(%q) = %q, want %q", tc.value, got, tc.want)
		}
	}
}

func TestADraftFileIsReadOnceAndRemoved(t *testing.T) {
	for _, failed := range []error{nil, errors.New("exit status 1")} {
		file, err := draftFile("Old")
		if err != nil {
			t.Fatal(err)
		}
		if raw, err := os.ReadFile(filepath.Clean(file)); err != nil || string(raw) != "Old" {
			t.Errorf("the editor finds %q, %v", raw, err)
		}
		text, err := collectDraft(file, failed)
		if !errors.Is(err, failed) || failed == nil && text != "Old" {
			t.Errorf("collectDraft = %q, %v, want the error %v", text, err, failed)
		}
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the draft is left behind: %v", err)
		}
	}
}

type editorModel struct {
	start tea.Cmd
	text  string
	err   error
}

func (m *editorModel) Init() tea.Cmd  { return m.start }
func (m *editorModel) View() tea.View { return tea.NewView("") }
func (m *editorModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if got, ok := msg.(editedMsg); ok {
		m.text, m.err = got.text, got.err
		return m, tea.Quit
	}
	return m, nil
}

func TestOpenEditorRunsTheProgramNamedByEDITOR(t *testing.T) {
	done := func(text string, err error) tea.Msg { return editedMsg{text: text, err: err} }
	run := func(editor string) *editorModel {
		t.Setenv(editorVariable, editor)
		m := &editorModel{start: openEditor("Old", done)}
		if _, err := tea.NewProgram(m, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler()).Run(); err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := run("no-such-editor-anywhere"); !errors.Is(m.err, exec.ErrNotFound) {
		t.Errorf("a missing editor = %v", m.err)
	}
	program, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	if m := run(`"` + program + `" hash-object`); m.err != nil || m.text != "Old" {
		t.Errorf("the edited text = %q, %v", m.text, m.err)
	}
}
