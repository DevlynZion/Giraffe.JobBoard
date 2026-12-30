package settings

import (
	"slices"
	"strconv"
	"strings"
)

type DurationUnit struct {
	Key          string
	Name         string
	Milliseconds int64
}

var durationUnits = []DurationUnit{
	{"ms", "milliseconds", 1},
	{"s", "seconds", second},
	{"m", "minutes", minute},
	{"h", "hours", hour},
	{"d", "days", day},
}

func DurationUnits() []DurationUnit {
	return slices.Clone(durationUnits)
}

func DurationUnitOf(ms int64) DurationUnit {
	for i := len(durationUnits) - 1; i > 0; i-- {
		if ms%durationUnits[i].Milliseconds == 0 {
			return durationUnits[i]
		}
	}
	return durationUnits[0]
}

func DurationText(ms int64) string {
	unit := DurationUnitOf(ms)
	n := ms / unit.Milliseconds
	if n == 1 {
		return "1 " + strings.TrimSuffix(unit.Name, "s")
	}
	return strconv.FormatInt(n, 10) + " " + unit.Name
}
