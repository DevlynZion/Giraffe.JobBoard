package output

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func TestSpan(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0", 72 * time.Hour: "3d", 36 * time.Hour: "36h", 90 * time.Second: "1m30s", 10 * time.Minute: "10m",
		90 * time.Minute: "1h30m", 1500 * time.Millisecond: "1.5s", time.Hour + time.Second: "1h0m1s", 20 * time.Second: "20s",
	} {
		if got := Span(d); got != want {
			t.Errorf("Span(%d) = %q, want %q", d, got, want)
		}
	}
}

func TestSettingValue(t *testing.T) {
	for _, tc := range []struct{ key, raw, want string }{
		{"stale_timeout_ms", `1800000`, "30m"}, {"backup_keep", `14`, "14"}, {"agent_idle_disable", `false`, "false"},
		{"backup_schedule", `"daily"`, "daily"}, {"future_ms", `99999999999999999`, "99999999999999999"}, {"future_ms", `-1`, "-1"},
	} {
		if got := SettingValue(client.Setting{Key: tc.key, Value: json.RawMessage(tc.raw)}); got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.key, tc.raw, got, tc.want)
		}
	}
}
