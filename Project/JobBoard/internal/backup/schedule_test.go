package backup

import (
	"testing"
	"time"
)

func TestDue(t *testing.T) {
	zone := time.FixedZone("test", 2*60*60)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, zone) }
	good := func(kind Kind, started time.Time) Backup {
		return Backup{Kind: kind, StartedAt: started, FinishedAt: started}
	}
	failed := func(started time.Time) Backup {
		return Backup{Kind: KindScheduled, StartedAt: started, FinishedAt: started, Error: "disk full"}
	}
	old := at(1, 12, 0)
	for _, c := range []struct {
		name     string
		schedule string
		now      time.Time
		created  time.Time
		backups  []Backup
		want     bool
	}{
		{"off", ScheduleOff, at(23, 3, 0), old, nil, false},
		{"never backed up", ScheduleDaily, at(23, 14, 0), old, nil, true},
		{"new instance waits", ScheduleDaily, at(23, 14, 0), at(23, 13, 0), nil, false},
		{"new instance at its first 03:00", ScheduleDaily, at(24, 3, 0), at(23, 13, 0), nil, true},
		{"new instance created after 03:00", ScheduleDaily, at(24, 3, 20), at(24, 3, 10), nil, false},
		{"daily just before 03:00", ScheduleDaily, at(23, 2, 59), old, []Backup{good(KindScheduled, at(22, 3, 0))}, false},
		{"daily at 03:00", ScheduleDaily, at(23, 3, 0), old, []Backup{good(KindScheduled, at(22, 3, 1))}, true},
		{"daily once per 03:00", ScheduleDaily, at(23, 3, 1), old, []Backup{good(KindScheduled, at(23, 3, 0))}, false},
		{"a manual backup does not replace 03:00", ScheduleDaily, at(23, 3, 0), old, []Backup{good(KindManual, at(23, 2, 0)), good(KindScheduled, at(22, 3, 0))}, true},
		{"missed, under 24 hours", ScheduleDaily, at(23, 9, 0), old, []Backup{good(KindScheduled, at(22, 9, 1))}, false},
		{"missed, 24 hours after the last", ScheduleDaily, at(23, 9, 0), old, []Backup{good(KindScheduled, at(22, 9, 0))}, true},
		{"missed, but a manual one is recent", ScheduleDaily, at(23, 9, 0), old, []Backup{good(KindManual, at(22, 20, 0)), good(KindScheduled, at(21, 3, 0))}, false},
		{"back to 03:00 after a late one", ScheduleDaily, at(23, 3, 0), old, []Backup{good(KindScheduled, at(22, 9, 0))}, true},
		{"failed, waits an hour", ScheduleDaily, at(23, 3, 59), old, []Backup{failed(at(23, 3, 0)), good(KindScheduled, at(22, 3, 0))}, false},
		{"failed, tries again", ScheduleDaily, at(23, 4, 0), old, []Backup{failed(at(23, 3, 0)), good(KindScheduled, at(22, 3, 0))}, true},
		{"failed, a manual one is recent, waits an hour", ScheduleDaily, at(24, 3, 59), old, []Backup{failed(at(24, 3, 0)), good(KindManual, at(23, 15, 0)), good(KindScheduled, at(23, 3, 0))}, false},
		{"failed, a manual one is recent, tries again", ScheduleDaily, at(24, 4, 0), old, []Backup{failed(at(24, 3, 0)), good(KindManual, at(23, 15, 0)), good(KindScheduled, at(23, 3, 0))}, true},
		{"failed twice, waits an hour after the second", ScheduleDaily, at(24, 4, 30), old, []Backup{failed(at(24, 4, 0)), failed(at(24, 3, 0)), good(KindManual, at(23, 15, 0))}, false},
		{"failed, but a later one succeeded", ScheduleDaily, at(24, 5, 0), old, []Backup{good(KindManual, at(24, 3, 30)), failed(at(24, 3, 0))}, false},
		{"weekly, failed, a manual one is recent", ScheduleWeekly, at(23, 4, 0), old, []Backup{failed(at(23, 3, 0)), good(KindManual, at(22, 15, 0)), good(KindScheduled, at(16, 3, 0))}, true},
		{"a time in the future is ignored", ScheduleDaily, at(23, 9, 0), old, []Backup{good(KindScheduled, at(30, 3, 0)), good(KindScheduled, at(21, 3, 0))}, true},
		{"hourly, too early", ScheduleHourly, at(23, 3, 59), old, []Backup{good(KindScheduled, at(23, 3, 0))}, false},
		{"hourly", ScheduleHourly, at(23, 4, 0), old, []Backup{good(KindScheduled, at(23, 3, 0))}, true},
		{"weekly, six days", ScheduleWeekly, at(22, 3, 30), old, []Backup{good(KindScheduled, at(16, 3, 1))}, false},
		{"weekly, on the seventh day", ScheduleWeekly, at(23, 3, 0), old, []Backup{good(KindScheduled, at(16, 3, 1))}, true},
		{"weekly, missed", ScheduleWeekly, at(23, 9, 0), old, []Backup{good(KindScheduled, at(16, 3, 1))}, true},
	} {
		if got := due(c.schedule, c.now, c.created, c.backups); got != c.want {
			t.Errorf("%s: due = %v, want %v", c.name, got, c.want)
		}
	}
}
