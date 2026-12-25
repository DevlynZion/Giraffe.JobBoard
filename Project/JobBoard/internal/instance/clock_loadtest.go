//go:build loadtest

package instance

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
)

const (
	clockSpeedEnv  = "JOBBOARD_LOADTEST_CLOCK_SPEED"
	clockOriginEnv = "JOBBOARD_LOADTEST_CLOCK_ORIGIN_MS"
	maxClockSpeed  = 60
)

func newClockSource(logger *slog.Logger) (clockSource, error) {
	speed, err := strconv.Atoi(os.Getenv(clockSpeedEnv))
	if err != nil || speed < 1 || speed > maxClockSpeed {
		return clockSource{}, fmt.Errorf("instance: load test build: %s must be 1 to %d", clockSpeedEnv, maxClockSpeed)
	}
	originMS, err := strconv.ParseInt(os.Getenv(clockOriginEnv), 10, 64)
	if err != nil || originMS <= 0 {
		return clockSource{}, fmt.Errorf("instance: load test build: %s must be a Unix time in milliseconds", clockOriginEnv)
	}
	origin := time.UnixMilli(originMS)
	logger.Warn("load test build: the instance clock is accelerated", "speed", speed, "origin", origin.UTC())
	return clockSource{
		now:   func() time.Time { return accelerated(origin, time.Now(), speed) },
		ticks: time.NewTicker(scheduler.TickInterval / time.Duration(speed)).C,
	}, nil
}

func accelerated(origin, now time.Time, speed int) time.Time {
	return origin.Add(now.Sub(origin) * time.Duration(speed))
}
