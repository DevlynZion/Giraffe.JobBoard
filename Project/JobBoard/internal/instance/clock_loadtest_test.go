//go:build loadtest

package instance

import (
	"testing"
	"time"
)

func TestAcceleratedClockKeepsRunningAcrossRestarts(t *testing.T) {
	origin := time.UnixMilli(1_000_000)
	if got, want := accelerated(origin, origin.Add(90*time.Second), 20), origin.Add(30*time.Minute); !got.Equal(want) {
		t.Errorf("90 s after the origin at speed 20 = %v, want %v", got, want)
	}
}

func TestAcceleratedClockNeedsItsSettings(t *testing.T) {
	for _, c := range []struct{ speed, origin string }{{"", "1"}, {"0", "1"}, {"61", "1"}, {"20", ""}, {"20", "-1"}} {
		t.Setenv(clockSpeedEnv, c.speed)
		t.Setenv(clockOriginEnv, c.origin)
		if _, err := newClockSource(quietLogger()); err == nil {
			t.Errorf("speed %q origin %q: no error", c.speed, c.origin)
		}
	}
	t.Setenv(clockSpeedEnv, "20")
	t.Setenv(clockOriginEnv, "1000000")
	source, err := newClockSource(quietLogger())
	if err != nil || source.ticks == nil {
		t.Errorf("valid settings: ticks %v, error %v", source.ticks, err)
	}
}
