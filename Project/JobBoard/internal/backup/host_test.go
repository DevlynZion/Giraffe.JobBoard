package backup

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestABackupTakenOnTheHostIsRecordedWithoutAnAccount(t *testing.T) {
	f := newFixture(t)
	b, err := f.svc.CreateOnHost(context.Background())
	if err != nil || b.Kind != KindManual || !b.Succeeded() {
		t.Fatalf("CreateOnHost = %+v, %v", b, err)
	}
	events := f.created()
	if len(events) != 1 || events[0].AccountID != 0 || events[0].Interface != "cli" || !strings.Contains(string(events[0].Details), `"on_host":true`) {
		t.Errorf("security events = %+v", events)
	}
}

func TestLatestIsTheNewestBackupThatCanBeRestored(t *testing.T) {
	f := newFixture(t)
	latest := func(want string) {
		t.Helper()
		b, found, err := f.svc.Latest(context.Background())
		if err != nil || found != (want != "") || b.Path != want {
			t.Errorf("Latest = %q, %v, %v, want %q", b.Path, found, err, want)
		}
	}
	latest("")
	older := f.take(KindScheduled)
	f.now = f.now.Add(time.Hour)
	newer := f.take(KindManual)
	latest(newer.Path)
	f.exec(`INSERT INTO backup (kind, path, started_at, finished_at, error, schema_version, epoch) VALUES ('manual', 'x', ?, ?, 'full disk', 1, 3)`,
		f.now.Add(time.Minute).UnixMilli(), f.now.Add(time.Minute).UnixMilli())
	latest(newer.Path)
	if err := os.RemoveAll(newer.Path); err != nil {
		t.Fatal(err)
	}
	latest(older.Path)
}
