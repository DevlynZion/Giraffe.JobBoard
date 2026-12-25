//go:build !loadtest

package instance

import (
	"log/slog"
	"time"
)

func newClockSource(*slog.Logger) (clockSource, error) {
	return clockSource{now: time.Now}, nil
}
