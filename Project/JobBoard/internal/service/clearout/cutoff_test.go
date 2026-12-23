package clearout

import (
	"errors"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func TestResolveTurnsAChoiceIntoACutoff(t *testing.T) {
	now := time.Date(2026, 3, 31, 14, 30, 5, 123e6, time.FixedZone("CEST", 2*3600))
	for _, c := range []struct {
		choice Choice
		want   string
		shown  string
	}{
		{Choice{OlderThan: "7d"}, "2026-03-24T12:30:05Z", "24 March 2026 12:30:05 UTC"},
		{Choice{OlderThan: "30d"}, "2026-03-01T12:30:05Z", "1 March 2026 12:30:05 UTC"},
		{Choice{OlderThan: "90d"}, "2025-12-31T12:30:05Z", "31 December 2025 12:30:05 UTC"},
		{Choice{OlderThan: "1y"}, "2025-03-31T12:30:05Z", "31 March 2025 12:30:05 UTC"},
		{Choice{OlderThan: "2w"}, "2026-03-17T12:30:05Z", "17 March 2026 12:30:05 UTC"},
		{Choice{OlderThan: "1mo"}, "2026-02-28T12:30:05Z", "28 February 2026 12:30:05 UTC"},
		{Choice{ClosedBefore: "2026-06-01"}, "2026-06-01T00:00:00Z", "1 June 2026"},
		{Choice{ClosedBefore: "2026-06-01T02:00:00.999+02:00"}, "2026-06-01T00:00:00Z", "1 June 2026"},
	} {
		got, err := c.choice.Resolve(now)
		if err != nil || got.Time().Format(time.RFC3339Nano) != c.want || got.String() != c.shown || got.All() {
			t.Errorf("Resolve(%+v) = %s %q, %v; want %s %q", c.choice, got.Time().Format(time.RFC3339Nano), got, err, c.want, c.shown)
		}
	}
	if got, err := (Choice{All: true}).Resolve(now); err != nil || !got.All() {
		t.Errorf("Resolve(all) = %+v, %v", got, err)
	}
}

func TestResolveRefusesUnclearChoices(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		choice Choice
		field  string
	}{
		{Choice{}, FieldClosedBefore},
		{Choice{OlderThan: "7d", All: true}, FieldClosedBefore},
		{Choice{OlderThan: "7d", ClosedBefore: "2026-06-01"}, FieldClosedBefore},
		{Choice{OlderThan: "0d"}, FieldOlderThan},
		{Choice{OlderThan: "-7d"}, FieldOlderThan},
		{Choice{OlderThan: "7m"}, FieldOlderThan},
		{Choice{OlderThan: "999999d"}, FieldOlderThan},
		{Choice{OlderThan: "99y"}, FieldOlderThan},
		{Choice{ClosedBefore: "1 June 2026"}, FieldClosedBefore},
		{Choice{ClosedBefore: "2026-02-30"}, FieldClosedBefore},
		{Choice{ClosedBefore: "0001-01-01"}, FieldClosedBefore},
	} {
		_, err := c.choice.Resolve(now)
		if d, _ := errs.DetailsOf(err); !errors.Is(err, errs.ErrInvalidInput) || d.Field != c.field {
			t.Errorf("Resolve(%+v) = %v, want invalid_input for %s", c.choice, err, c.field)
		}
	}
}
