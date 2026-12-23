package clearout

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	FieldOlderThan    = "older_than"
	FieldClosedBefore = "closed_before"
	FieldAll          = "all"

	earliestYear = 1970
	latestYear   = 9999
)

type Choice struct {
	OlderThan    string
	ClosedBefore string
	All          bool
}

type Cutoff struct {
	at time.Time
}

var agePattern = regexp.MustCompile(`^([0-9]{1,5})(d|w|mo|y)$`)

func (c Choice) Resolve(now time.Time) (Cutoff, error) {
	age, date := strings.TrimSpace(c.OlderThan), strings.TrimSpace(c.ClosedBefore)
	given := 0
	for _, set := range []bool{age != "", date != "", c.All} {
		if set {
			given++
		}
	}
	if given != 1 {
		return Cutoff{}, invalid(FieldClosedBefore, "choose exactly one of an age, a date, or all closed tickets")
	}
	switch {
	case c.All:
		return Cutoff{}, nil
	case age != "":
		return cutoffFromAge(age, now)
	default:
		return cutoffFromDate(date)
	}
}

func (c Cutoff) All() bool {
	return c.at.IsZero()
}

func (c Cutoff) Time() time.Time {
	return c.at
}

func (c Cutoff) before() int64 {
	if c.All() {
		return math.MaxInt64
	}
	return c.at.UnixMilli()
}

func (c Cutoff) String() string {
	layout := "2 January 2006 15:04:05 MST"
	if c.at.Equal(c.at.Truncate(24 * time.Hour)) {
		layout = "2 January 2006"
	}
	return c.at.Format(layout)
}

func cutoffFromAge(age string, now time.Time) (Cutoff, error) {
	m := agePattern.FindStringSubmatch(age)
	if m == nil {
		return Cutoff{}, invalid(FieldOlderThan, "must be a whole number and a unit: d (days), w (weeks), mo (months) or y (years), e.g. 30d")
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 {
		return Cutoff{}, invalid(FieldOlderThan, "must be at least 1")
	}
	now = now.UTC()
	var at time.Time
	switch m[2] {
	case "d":
		at = now.AddDate(0, 0, -n)
	case "w":
		at = now.AddDate(0, 0, -7*n)
	case "mo":
		at = monthsBefore(now, n)
	default:
		at = monthsBefore(now, 12*n)
	}
	if at.Year() < earliestYear {
		return Cutoff{}, invalid(FieldOlderThan, fmt.Sprintf("reaches back before %d", earliestYear))
	}
	return newCutoff(at), nil
}

func monthsBefore(t time.Time, n int) time.Time {
	at := t.AddDate(0, -n, 0)
	if at.Day() != t.Day() {
		at = at.AddDate(0, 0, -at.Day())
	}
	return at
}

func cutoffFromDate(date string) (Cutoff, error) {
	at, err := time.Parse(time.DateOnly, date)
	if err != nil {
		at, err = time.Parse(time.RFC3339, date)
	}
	if err != nil {
		return Cutoff{}, invalid(FieldClosedBefore, "must be a date, e.g. 2026-06-01 (midnight UTC), or an RFC 3339 time")
	}
	at = at.UTC()
	if at.Year() < earliestYear || at.Year() > latestYear {
		return Cutoff{}, invalid(FieldClosedBefore, fmt.Sprintf("must be between %d and %d", earliestYear, latestYear))
	}
	return newCutoff(at), nil
}

func newCutoff(at time.Time) Cutoff {
	return Cutoff{at: at.Truncate(time.Second)}
}

func invalid(field, reason string) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: reason})
}
