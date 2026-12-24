package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

const (
	schtasks          = "schtasks"
	taskNotFound      = uint32(0x80070002)
	taskConsoleHost   = `%SystemRoot%\System32\conhost.exe`
	taskFileByteOrder = 0xFEFF
)

type scheduledTasks struct {
	run    runner
	userID string
}

func (m scheduledTasks) taskName(name string) string {
	return "JobBoard-" + name + "-" + m.userID
}

func (m scheduledTasks) Enabled(ctx context.Context, name string) (bool, error) {
	args := []string{"/Query", "/TN", m.taskName(name), "/HRESULT"}
	out, exit, err := m.run(ctx, schtasks, args...)
	switch {
	case err != nil:
		return false, fmt.Errorf("service: %s %s: %w", schtasks, strings.Join(args, " "), err)
	case exit == 0:
		return true, nil
	case uint32(exit&0xFFFFFFFF) == taskNotFound:
		return false, nil
	}
	return false, fmt.Errorf("service: %s %s: exit code %#x: %s", schtasks, strings.Join(args, " "), uint32(exit&0xFFFFFFFF), out)
}

func (m scheduledTasks) Enable(ctx context.Context, item Item, start bool) (err error) {
	definition, err := m.definition(item)
	if err != nil {
		return err
	}
	wasEnabled, err := m.Enabled(ctx, item.Name)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "jobboard-task-*")
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	path := filepath.Join(dir, "task.xml")
	if err := writeDefinition(path, utf16File(definition)); err != nil {
		return err
	}
	if err := m.run.must(ctx, schtasks, "/Create", "/TN", m.taskName(item.Name), "/XML", path, "/F"); err != nil {
		return err
	}
	if !start {
		return nil
	}
	if err := m.Start(ctx, item.Name); err != nil {
		if wasEnabled {
			return err
		}
		return errors.Join(err, m.Disable(ctx, item.Name, false))
	}
	return nil
}

func (m scheduledTasks) Disable(ctx context.Context, name string, _ bool) error {
	return m.run.must(ctx, schtasks, "/Delete", "/TN", m.taskName(name), "/F")
}

func (m scheduledTasks) Start(ctx context.Context, name string) error {
	return m.run.must(ctx, schtasks, "/Run", "/TN", m.taskName(name))
}

func (m scheduledTasks) definition(item Item) (string, error) {
	if err := item.check(); err != nil {
		return "", err
	}
	command := []string{"--headless"}
	for _, arg := range append([]string{item.Program}, item.Args...) {
		quoted, err := quoteWindows(arg)
		if err != nil {
			return "", err
		}
		command = append(command, quoted)
	}
	user := escapeXML(m.userID)
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>` + escapeXML(description+item.Name) + `</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>` + user + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + user + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + taskConsoleHost + `</Command>
      <Arguments>` + escapeXML(strings.Join(command, " ")) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`, nil
}

func quoteWindows(arg string) (string, error) {
	if strings.Contains(arg, `"`) || strings.HasSuffix(arg, `\`) {
		return "", fmt.Errorf("service: %q cannot be used in a scheduled task", arg)
	}
	if arg == "" || strings.ContainsAny(arg, " \t") {
		return `"` + arg + `"`, nil
	}
	return arg, nil
}

func utf16File(text string) string {
	var out strings.Builder
	for _, unit := range append([]uint16{taskFileByteOrder}, utf16.Encode([]rune(strings.ReplaceAll(text, "\n", "\r\n")))...) {
		out.WriteByte(byte(unit & 0xFF))
		out.WriteByte(byte(unit >> 8))
	}
	return out.String()
}
