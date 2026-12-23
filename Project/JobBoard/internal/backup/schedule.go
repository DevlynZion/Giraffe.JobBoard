package backup

import "time"

const (
	ScheduleOff    = "off"
	ScheduleHourly = "hourly"
	ScheduleDaily  = "daily"
	ScheduleWeekly = "weekly"

	DailyHour  = 3
	RetryAfter = time.Hour

	day = 24 * time.Hour
)

var periods = map[string]time.Duration{
	ScheduleHourly: time.Hour,
	ScheduleDaily:  day,
	ScheduleWeekly: 7 * day,
}

func due(schedule string, now, created time.Time, backups []Backup) bool {
	period, on := periods[schedule]
	if !on {
		return false
	}
	last := latest(now, time.Time{}, created)
	lastScheduled := last
	var lastFailed time.Time
	for _, b := range backups {
		switch {
		case b.Succeeded():
			last = latest(now, last, b.StartedAt)
			if b.Kind == KindScheduled {
				lastScheduled = latest(now, lastScheduled, b.StartedAt)
			}
		case b.Kind == KindScheduled:
			lastFailed = latest(now, lastFailed, b.StartedAt)
		}
	}
	if !lastFailed.IsZero() && now.Sub(lastFailed) < RetryAfter {
		return false
	}
	if lastFailed.After(last) || now.Sub(last) >= period {
		return true
	}
	if period < day {
		return false
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), DailyHour, 0, 0, 0, now.Location())
	if now.Before(slot) || now.Sub(slot) >= time.Hour {
		return false
	}
	return lastScheduled.Before(slot.AddDate(0, 0, 1-int(period/day)))
}

func latest(now, a, b time.Time) time.Time {
	if b.After(now) || b.Before(a) {
		return a
	}
	return b
}
