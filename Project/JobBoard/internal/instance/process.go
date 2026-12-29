package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

const (
	ProcessFileName  = "instance.pid"
	StopFileName     = "instance.stop"
	stopPollInterval = 200 * time.Millisecond
	readerWait       = 2 * time.Second
	readerInterval   = 20 * time.Millisecond
)

type Process struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	StartedAt time.Time `json:"started_at,omitzero"`
}

func (p Process) Address() string {
	return hostAddress(Listen{Port: p.Port})
}

func ReadProcess(dataDir string) (Process, bool, error) {
	body, err := readDataFile(dataDir, ProcessFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return Process{}, false, nil
	}
	if err != nil {
		return Process{}, false, fmt.Errorf("instance: read %s: %w", ProcessFileName, err)
	}
	var p Process
	if json.Unmarshal(body, &p) != nil || p.PID <= 0 || p.Port <= 0 {
		return Process{}, false, nil
	}
	return p, true, nil
}

func RequestStop(dataDir string) error {
	if err := os.WriteFile(filepath.Join(dataDir, StopFileName), nil, 0o600); err != nil {
		return fmt.Errorf("instance: ask for a stop: %w", err)
	}
	return nil
}

func ownProcess(port int, startTime func(pid int) (time.Time, error)) Process {
	p := Process{PID: os.Getpid(), Port: port}
	if started, err := startTime(p.PID); err == nil {
		p.StartedAt = started.UTC()
	}
	return p
}

func writeProcess(dataDir string, port int) error {
	body, err := json.Marshal(ownProcess(port, proc.StartTime))
	if err == nil {
		err = os.WriteFile(filepath.Join(dataDir, ProcessFileName), append(body, '\n'), 0o600)
	}
	if err != nil {
		return fmt.Errorf("instance: write %s: %w", ProcessFileName, err)
	}
	return nil
}

func clearProcess(dataDir string) error {
	for _, name := range []string{ProcessFileName, StopFileName} {
		if err := removeSoon(filepath.Join(dataDir, name)); err != nil {
			return fmt.Errorf("instance: remove %s: %w", name, err)
		}
	}
	return nil
}

func removeSoon(path string) error {
	return retrySoon(func() error {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
}

func retrySoon(change func() error) error {
	deadline := time.Now().Add(readerWait)
	for {
		err := change()
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(readerInterval)
	}
}

func watchStopRequest(ctx context.Context, dataDir string) <-chan struct{} {
	requested := make(chan struct{})
	go func() {
		ticker := time.NewTicker(stopPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := os.Stat(filepath.Join(dataDir, StopFileName)); err == nil {
					close(requested)
					return
				}
			}
		}
	}()
	return requested
}
