package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const editorVariable = "EDITOR"

func openEditor(text string, done func(text string, err error) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		file, err := draftFile(text)
		if err != nil {
			return done("", err)
		}
		args := editorCommand(os.Getenv(editorVariable), runtime.GOOS)
		return tea.ExecProcess(exec.Command(args[0], append(args[1:], file)...), func(err error) tea.Msg {
			return done(collectDraft(file, err))
		})()
	}
}

func draftFile(text string) (string, error) {
	f, err := os.CreateTemp("", "jobboard-*.md")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Close()); err != nil {
		return "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), nil
}

func collectDraft(file string, err error) (string, error) {
	defer func() { _ = os.Remove(file) }()
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(filepath.Clean(file))
	return string(raw), err
}

func editorCommand(value, goos string) []string {
	value = strings.TrimSpace(value)
	if _, err := exec.LookPath(value); err == nil {
		return []string{value}
	}
	if args := splitCommand(value); len(args) > 0 && args[0] != "" {
		return args
	}
	if goos == "windows" {
		return []string{"notepad"}
	}
	return []string{"vi"}
}

func splitCommand(line string) []string {
	var args []string
	var arg strings.Builder
	var quote rune
	started := false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote, started = r, true
		case quote == 0 && (r == ' ' || r == '\t'):
			if started {
				args = append(args, arg.String())
			}
			arg.Reset()
			started = false
		default:
			arg.WriteRune(r)
			started = true
		}
	}
	if started {
		args = append(args, arg.String())
	}
	return args
}
