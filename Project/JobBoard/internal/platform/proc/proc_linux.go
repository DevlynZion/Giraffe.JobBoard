package proc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"math/bits"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	startTimeField      = 22
	firstFieldAfterName = 3
	auxvClockTicks      = 17
	defaultClockTicks   = 100
	maxClockTicks       = 1_000_000
)

var (
	clockTicks = sync.OnceValue(readClockTicks)
	bootTime   = fixedBootTime(readProcStat)
)

func StartTime(pid int) (time.Time, error) {
	if pid <= 0 {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
		}
		return time.Time{}, fmt.Errorf("read stat of process %d: %w", pid, err)
	}
	state, ticks, err := parseStat(data)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse stat of process %d: %w", pid, err)
	}
	if state == "Z" || state == "X" || state == "x" {
		return time.Time{}, fmt.Errorf("process %d: %w", pid, ErrNotRunning)
	}
	boot, err := bootTime()
	if err != nil {
		return time.Time{}, err
	}
	return startFromTicks(boot, ticks, clockTicks()), nil
}

func parseStat(data []byte) (string, int64, error) {
	end := bytes.LastIndexByte(data, ')')
	if end < 0 {
		return "", 0, errors.New("no command name")
	}
	fields := strings.Fields(string(data[end+1:]))
	index := startTimeField - firstFieldAfterName
	if len(fields) <= index {
		return "", 0, fmt.Errorf("only %d fields after the command name", len(fields))
	}
	ticks, err := strconv.ParseInt(fields[index], 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("start time: %w", err)
	}
	if ticks < 0 {
		return "", 0, fmt.Errorf("negative start time %d", ticks)
	}
	return fields[0], ticks, nil
}

func startFromTicks(boot time.Time, ticks, perSecond int64) time.Time {
	seconds := ticks / perSecond
	remainder := ticks % perSecond
	return boot.Add(time.Duration(seconds)*time.Second + time.Duration(remainder*int64(time.Second)/perSecond))
}

func readProcStat() ([]byte, error) {
	return os.ReadFile("/proc/stat")
}

func fixedBootTime(read func() ([]byte, error)) func() (time.Time, error) {
	return sync.OnceValues(func() (time.Time, error) {
		data, err := read()
		if err != nil {
			return time.Time{}, fmt.Errorf("read boot time: %w", err)
		}
		return parseBootTime(data)
	})
}

func parseBootTime(data []byte) (time.Time, error) {
	for _, line := range strings.Split(string(data), "\n") {
		value, ok := strings.CutPrefix(line, "btime ")
		if !ok {
			continue
		}
		seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("boot time: %w", err)
		}
		return time.Unix(seconds, 0), nil
	}
	return time.Time{}, errors.New("boot time: no btime line in /proc/stat")
}

func readClockTicks() int64 {
	data, err := os.ReadFile("/proc/self/auxv")
	if err != nil {
		return defaultClockTicks
	}
	return parseClockTicks(data, bits.UintSize/8)
}

func parseClockTicks(auxv []byte, wordSize int) int64 {
	word := func(b []byte) uint64 {
		if wordSize == 8 {
			return binary.NativeEndian.Uint64(b)
		}
		return uint64(binary.NativeEndian.Uint32(b))
	}
	for i := 0; i+2*wordSize <= len(auxv); i += 2 * wordSize {
		key := word(auxv[i:])
		if key == 0 {
			break
		}
		if key == auxvClockTicks {
			if value := word(auxv[i+wordSize:]); value > 0 && value <= maxClockTicks {
				return int64(value)
			}
			break
		}
	}
	return defaultClockTicks
}
