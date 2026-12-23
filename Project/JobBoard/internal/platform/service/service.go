package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode"
)

const description = "Giraffe.JobBoard Solo instance "

type Item struct {
	Name    string
	Program string
	Args    []string
}

type Manager interface {
	Enabled(ctx context.Context, name string) (bool, error)
	Enable(ctx context.Context, item Item, start bool) error
	Disable(ctx context.Context, name string, running bool) error
	Start(ctx context.Context, name string) error
}

type runner func(ctx context.Context, program string, args ...string) (output string, exit int, err error)

func runProgram(ctx context.Context, program string, args ...string) (string, int, error) {
	out, err := exec.CommandContext(ctx, program, args...).CombinedOutput()
	text := strings.TrimSpace(strings.ToValidUTF8(string(out), "?"))
	var exited *exec.ExitError
	if errors.As(err, &exited) && ctx.Err() == nil {
		return text, exited.ExitCode(), nil
	}
	return text, 0, err
}

func (run runner) must(ctx context.Context, program string, args ...string) error {
	out, exit, err := run(ctx, program, args...)
	if err == nil && exit != 0 {
		err = fmt.Errorf("exit code %d: %s", exit, out)
	}
	if err != nil {
		return fmt.Errorf("service: %s %s: %w", program, strings.Join(args, " "), err)
	}
	return nil
}

func (i Item) check() error {
	for _, text := range append([]string{i.Name, i.Program}, i.Args...) {
		if strings.ContainsFunc(text, unicode.IsControl) {
			return fmt.Errorf("service: %q contains a control character", text)
		}
	}
	return nil
}

func writeDefinition(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		return fmt.Errorf("service: %w", err)
	}
	return nil
}

func removeDefinition(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("service: %w", err)
	}
	return nil
}

func exists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("service: %w", err)
	}
	return true, nil
}
