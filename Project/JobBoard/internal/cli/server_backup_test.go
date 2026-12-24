package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func takenPath(t *testing.T, stdout string) string {
	t.Helper()
	var got struct {
		Data struct {
			Kind string `json:"kind"`
			Path string `json:"path"`
			Size int64  `json:"size_bytes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("%v in %q", err, stdout)
	}
	if got.Data.Kind != "manual" || got.Data.Size == 0 {
		t.Errorf("backup = %+v", got.Data)
	}
	if _, err := os.Stat(filepath.Join(got.Data.Path, store.TaskFileName)); err != nil {
		t.Error(err)
	}
	return got.Data.Path
}

func TestServerBackupOfAStoppedInstanceNeedsNoSignIn(t *testing.T) {
	c := newTestCLI(t)
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, true)
	code, stdout, stderr := c.run("server", "backup", "--data-dir", dir, "--json")
	if code != 0 || stderr != "" || strings.Contains(stdout, "acted_as") {
		t.Fatalf("backup: %d, %q, %q", code, stdout, stderr)
	}
	name := filepath.Base(takenPath(t, stdout))
	if code, _, stderr := c.run("server", "restore", name, "--data-dir", dir); code != 0 {
		t.Errorf("restoring it: %d, %q", code, stderr)
	}

	if code, _, stderr := c.run("server", "maintenance", "on", "--data-dir", dir); code != 0 {
		t.Fatalf("maintenance on: %d, %q", code, stderr)
	}
	if code, stdout, stderr := c.run("server", "backup", "--data-dir", dir); code != 21 || stdout != "" {
		t.Errorf("in maintenance mode: %d, %q, %q", code, stdout, stderr)
	}
}

func TestServerStatusOfABackupNamesTheRemedy(t *testing.T) {
	c := newTestCLI(t)
	dir := t.TempDir()
	newMaintenanceDataDir(t, dir, true)
	code, stdout, stderr := c.run("server", "backup", "--data-dir", dir, "--json")
	if code != 0 {
		t.Fatalf("backup: %d, %q", code, stderr)
	}
	path := takenPath(t, stdout)
	code, stdout, stderr = c.run("server", "status", "--data-dir", path)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "is a backup") || !strings.Contains(stderr, `jobboard server restore "`+path+`"`) {
		t.Errorf("status of a backup: %d, %q, %q", code, stdout, stderr)
	}
	if code, _, stderr := c.run("server", "restore", path, "--data-dir", dir); code != 0 {
		t.Errorf("restoring it: %d, %q", code, stderr)
	}
}

func approveStepUp(t *testing.T, dir, link string) {
	t.Helper()
	st, err := store.Open(context.Background(), dir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var session int64
	if err := st.Task.Reader.QueryRow(`SELECT MAX(id) FROM web_session`).Scan(&session); err != nil {
		t.Fatal(err)
	}
	if err := stepup.New(st).Approve(context.Background(), link[strings.LastIndex(link, "/")+1:], session); err != nil {
		t.Fatal(err)
	}
}

func TestServerBackupOfARunningInstanceIsConfirmedByAHuman(t *testing.T) {
	dir, port := startInstance(t)
	c := newTestCLI(t)
	c.terminal = true
	address := fmt.Sprintf("http://localhost:%d", port)
	backup := []string{"server", "backup", "--data-dir", dir, "--json"}
	if code, stdout, stderr := c.run(backup...); code != 8 || !strings.Contains(stdout, "jobboard connect "+address) || stderr != "" {
		t.Fatalf("before connecting: %d, %q, %q", code, stdout, stderr)
	}

	code, _, err := instance.ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	web := &webUser{t: t, address: address}
	web.join(port, code, "alice")
	if code, _, stderr := c.run("connect", address, "--yes"); code != 0 {
		t.Fatalf("connect: %d, %q", code, stderr)
	}
	login, run := c.app("login")
	login.openBrowser = func(link string) error {
		var decided any
		web.post("/cli-signins/"+link[strings.LastIndex(link, "/")+1:]+"/approve", map[string]string{}, &decided)
		return nil
	}
	if code, _, stderr := run(); code != 0 {
		t.Fatalf("login: %d, %q", code, stderr)
	}

	a, run := c.app(backup...)
	opened := ""
	a.openBrowser = func(link string) error {
		opened = link
		approveStepUp(t, dir, link)
		return nil
	}
	exit, stdout, stderr := run()
	if exit != 0 || !strings.Contains(stdout, `"acted_as":"alice"`) || !strings.HasPrefix(opened, fmt.Sprintf("http://localhost:%d/step-up/", port)) || !strings.Contains(stderr, opened) {
		t.Fatalf("backup: %d, %q, %q, opened %q", exit, stdout, stderr, opened)
	}
	path := takenPath(t, stdout)
	if code, stdout, _ := c.run("server", "status", "--data-dir", dir); code != 0 || !strings.Contains(stdout, " (manual) in "+path+"\n") {
		t.Errorf("status: %d, %q", code, stdout)
	}
}

func TestServerBackupEndsWithoutAConfirmation(t *testing.T) {
	for _, tc := range []struct {
		status, message string
		exit            int
	}{
		{"rejected", "no backup taken: it was rejected in the browser", 12},
		{"expired", "no backup taken: the confirmation expired before it was approved; run the command again", 20},
		{"odd", `no backup taken: the instance answered with the unknown status "odd"`, 1},
	} {
		asked := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			status := "pending"
			if asked++; asked > 1 {
				status = tc.status
			}
			_, _ = fmt.Fprintf(w, `{"data":{"id":"s1","status":%q}}`, status)
		}))
		api, err := client.New(client.Options{Address: server.URL})
		if err != nil {
			t.Fatal(err)
		}
		a, _ := newTestCLI(t).app()
		a.openBrowser = func(string) error { t.Error("a link of another site was opened"); return nil }
		err = a.awaitStepUp(context.Background(), api, "no backup taken", &client.Error{Details: client.Details{StepUpID: "s1", URL: "https://elsewhere.example/step-up/s1"}})
		if err == nil || err.Error() != tc.message || a.out.Failure(err) != tc.exit || asked != 2 {
			t.Errorf("%s: %v after %d requests", tc.status, err, asked)
		}
		server.Close()
	}
}
