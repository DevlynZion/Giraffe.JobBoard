package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

const systemctl = "systemctl"

type userUnits struct {
	run       runner
	configDir string
}

func (m userUnits) unit(name string) string {
	return "jobboard-" + name + ".service"
}

func (m userUnits) dir() string {
	return filepath.Join(m.configDir, "systemd", "user")
}

func (m userUnits) path(name string) string {
	return filepath.Join(m.dir(), m.unit(name))
}

func (m userUnits) Enabled(_ context.Context, name string) (bool, error) {
	return exists(filepath.Join(m.dir(), "default.target.wants", m.unit(name)))
}

func (m userUnits) Enable(ctx context.Context, item Item, start bool) error {
	definition, err := m.definition(item)
	if err != nil {
		return err
	}
	wasEnabled, err := m.Enabled(ctx, item.Name)
	if err != nil {
		return err
	}
	if err := writeDefinition(m.path(item.Name), definition); err != nil {
		return err
	}
	args := []string{"--user", "enable", m.unit(item.Name)}
	if start {
		args = []string{"--user", "enable", "--now", m.unit(item.Name)}
	}
	err = m.reload(ctx)
	if err == nil {
		err = m.run.must(ctx, systemctl, args...)
	}
	if err == nil || wasEnabled {
		return err
	}
	_, _, _ = m.run(ctx, systemctl, "--user", "disable", m.unit(item.Name))
	return errors.Join(err, removeDefinition(m.path(item.Name)))
}

func (m userUnits) Disable(ctx context.Context, name string, _ bool) error {
	if err := m.run.must(ctx, systemctl, "--user", "disable", m.unit(name)); err != nil {
		return err
	}
	if err := removeDefinition(m.path(name)); err != nil {
		return err
	}
	return m.reload(ctx)
}

func (m userUnits) Start(ctx context.Context, name string) error {
	return m.run.must(ctx, systemctl, "--user", "start", m.unit(name))
}

func (m userUnits) reload(ctx context.Context) error {
	return m.run.must(ctx, systemctl, "--user", "daemon-reload")
}

func (m userUnits) definition(item Item) (string, error) {
	if err := item.check(); err != nil {
		return "", err
	}
	command := []string{quoteSystemd(item.Program)}
	for _, arg := range item.Args {
		command = append(command, strings.ReplaceAll(quoteSystemd(arg), "$", "$$"))
	}
	return `[Unit]
Description=` + strings.ReplaceAll(description+item.Name, "%", "%%") + `

[Service]
Type=exec
ExecStart=` + strings.Join(command, " ") + `
StandardOutput=null
StandardError=journal

[Install]
WantedBy=default.target
`, nil
}

func quoteSystemd(arg string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(arg) + `"`
}
