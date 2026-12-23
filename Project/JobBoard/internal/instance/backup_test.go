package instance

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func TestBackupJobRunsEveryMinuteWithoutWaitingForGrace(t *testing.T) {
	jobs := backupJobs(Deps{Backups: &backup.Service{}})
	if len(jobs) != 1 || jobs[0].Name != "backup" || jobs[0].Every != time.Minute || jobs[0].RespectGrace {
		t.Errorf("backup jobs = %+v", jobs)
	}
}

func TestOnlyATeamInstanceChoosesItsBackupsFolder(t *testing.T) {
	dir, chosen := t.TempDir(), filepath.Join(t.TempDir(), "elsewhere")
	inside := filepath.Join(dir, BackupsDirName)
	for _, c := range []struct {
		name, profile, backups, want string
	}{
		{"solo", "solo", chosen, inside},
		{"no profile", "", chosen, inside},
		{"team", "team", chosen, chosen},
		{"team without a choice", "team", "", inside},
	} {
		got, err := instancePaths(dir, File{Profile: c.profile, Paths: Paths{Backups: c.backups}})
		if err != nil || got.Backups != c.want || got.Data != dir {
			t.Errorf("%s: %+v, %v, want backups in %s", c.name, got, err, c.want)
		}
	}
	if _, err := instancePaths(dir, File{Profile: "team", Paths: Paths{Backups: "backups"}}); err == nil {
		t.Error("a relative backups folder was accepted")
	}
}

func backupRows(t *testing.T, dir string) (kinds []string) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.Task.Reader.Query(`SELECT kind, path, sha256 FROM backup WHERE error IS NULL ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var kind, path string
		var sum sql.RawBytes
		if err := rows.Scan(&kind, &path, &sum); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(path, store.TaskFileName)); err != nil || len(sum) != 32 {
			t.Errorf("backup %s: %v, sha256 of %d bytes", path, err, len(sum))
		}
		kinds = append(kinds, kind)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return kinds
}

func TestStartBacksUpOnlyWhenItUpgrades(t *testing.T) {
	t.Run("in use", func(t *testing.T) { startBacksUpOnlyWhenItUpgrades(t, 0) })
	t.Run("in maintenance mode", func(t *testing.T) { startBacksUpOnlyWhenItUpgrades(t, 1) })
}

func startBacksUpOnlyWhenItUpgrades(t *testing.T, maintenance int) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "inst")
	start := func() {
		t.Helper()
		if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
			t.Fatal(err)
		}
	}
	body, err := fs.ReadFile(os.DirFS(filepath.Join("..", "store", "migrations", "task")), "0001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	old, err := store.Open(context.Background(), dir, store.Options{TaskMigrations: fstest.MapFS{"0001_init.sql": {Data: body}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Task.Writer.Exec(`INSERT INTO instance (id, instance_uid, name, profile, maintenance, clock_saved_at, created_at) VALUES (1, 'uid', 'old', 'solo', ?, 1, ?)`, maintenance, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	start()
	if kinds := backupRows(t, dir); len(kinds) != 1 || kinds[0] != "pre_upgrade" {
		t.Fatalf("backups after the upgrade = %v, want one pre_upgrade", kinds)
	}
	start()
	if kinds := backupRows(t, dir); len(kinds) != 1 {
		t.Errorf("backups after a start without an upgrade = %v, want still one", kinds)
	}

	dir = filepath.Join(t.TempDir(), "new")
	start()
	if kinds := backupRows(t, dir); len(kinds) != 0 {
		t.Errorf("a new instance has backups %v", kinds)
	}
}
