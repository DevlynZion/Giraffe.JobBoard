package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

const launchctl = "launchctl"

type launchAgents struct {
	run    runner
	home   string
	userID string
}

func (m launchAgents) label(name string) string {
	return "giraffe.jobboard." + name
}

func (m launchAgents) path(name string) string {
	return filepath.Join(m.home, "Library", "LaunchAgents", m.label(name)+".plist")
}

func (m launchAgents) domain() string {
	return "gui/" + m.userID
}

func (m launchAgents) target(name string) string {
	return m.domain() + "/" + m.label(name)
}

func (m launchAgents) Enabled(_ context.Context, name string) (bool, error) {
	return exists(m.path(name))
}

func (m launchAgents) Enable(ctx context.Context, item Item, start bool) error {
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
	err = m.run.must(ctx, launchctl, "enable", m.target(item.Name))
	if err == nil && start {
		err = m.Start(ctx, item.Name)
	}
	if err == nil || wasEnabled {
		return err
	}
	return errors.Join(err, removeDefinition(m.path(item.Name)))
}

func (m launchAgents) Disable(ctx context.Context, name string, running bool) error {
	if err := removeDefinition(m.path(name)); err != nil {
		return err
	}
	if running {
		return nil
	}
	return m.unload(ctx, name)
}

func (m launchAgents) Start(ctx context.Context, name string) error {
	if err := m.unload(ctx, name); err != nil {
		return err
	}
	return m.run.must(ctx, launchctl, "bootstrap", m.domain(), m.path(name))
}

func (m launchAgents) unload(ctx context.Context, name string) error {
	_, exit, err := m.run(ctx, launchctl, "print", m.target(name))
	if err != nil {
		return fmt.Errorf("service: %s print %s: %w", launchctl, m.target(name), err)
	}
	if exit != 0 {
		return nil
	}
	return m.run.must(ctx, launchctl, "bootout", m.target(name))
}

func (m launchAgents) definition(item Item) (string, error) {
	if err := item.check(); err != nil {
		return "", err
	}
	var args strings.Builder
	for _, arg := range append([]string{item.Program}, item.Args...) {
		args.WriteString("    <string>" + escapeXML(arg) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + escapeXML(m.label(item.Name)) + `</string>
  <key>ProgramArguments</key>
  <array>
` + args.String() + `  </array>
  <key>RunAtLoad</key>
  <true/>
</dict>
</plist>
`, nil
}
