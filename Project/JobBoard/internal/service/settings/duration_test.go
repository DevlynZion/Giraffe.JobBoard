package settings

import "testing"

func TestDurationsAreShownInTheirLargestWholeUnit(t *testing.T) {
	for ms, want := range map[int64]string{
		0: "0 days", 1: "1 millisecond", 1500: "1500 milliseconds", second: "1 second", 90 * second: "90 seconds",
		minute: "1 minute", 90 * minute: "90 minutes", hour: "1 hour", 2 * hour: "2 hours", 36 * hour: "36 hours",
		day: "1 day", 7 * day: "7 days",
	} {
		if got := DurationText(ms); got != want {
			t.Errorf("%d ms = %q, want %q", ms, got, want)
		}
	}
}
