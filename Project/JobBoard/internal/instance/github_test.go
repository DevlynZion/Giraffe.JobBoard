package instance

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newKeyPEM(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func TestARunningInstanceUsesTheGitHubAppSetOnItsHost(t *testing.T) {
	captured := captureDeps(t)
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	client := (<-captured).GitHub
	var mu sync.Mutex
	var paths []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		paths = append(paths, req.URL.Path)
		mu.Unlock()
		if strings.HasSuffix(req.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"ghs_x","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(fake.Close)
	client.BaseURL = fake.URL
	ctx := context.Background()
	if _, err := client.Get(ctx, "/rate_limit", "", nil); !errors.Is(err, github.ErrNotConfigured) {
		t.Fatalf("without an App: %v", err)
	}

	for _, installation := range []int64{22, 23} {
		key := newKeyPEM(t)
		if err := SetGitHubApp(ctx, dir, GitHubApp{AppID: 11, InstallationID: installation}, key, "test"); err != nil {
			t.Fatal(err)
		}
		if saved, err := os.ReadFile(GitHubKeyPath(dir)); err != nil || !bytes.Equal(saved, key) {
			t.Errorf("saved key differs: %v", err)
		}
		if _, err := client.Get(ctx, "/rate_limit", "", nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(paths, " "); got != "/app/installations/22/access_tokens /rate_limit /app/installations/23/access_tokens /rate_limit" {
		t.Errorf("calls = %s", got)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}

	again := startRun(t, Config{DataDir: dir})
	if err := again.stop(); err != nil {
		t.Fatal(err)
	}
	file, _, err := ReadFile(dir)
	if err != nil || file.GitHub == nil || *file.GitHub != (GitHubApp{AppID: 11, InstallationID: 23}) || file.Listen.Port != r.running.Port {
		t.Errorf("instance.json after a restart = %+v (%+v), %v", file, file.GitHub, err)
	}
	if err := os.Remove(GitHubKeyPath(dir)); err != nil {
		t.Fatal(err)
	}
	if _, err := gitHubCredential(dir)(); !errors.Is(err, github.ErrNotConfigured) || !strings.Contains(err.Error(), GitHubKeyFileName) {
		t.Errorf("without the key file: %v", err)
	}
}

func TestSetGitHubAppKeepsTheKeyOwnerOnlyAndOutOfEverythingElse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
		t.Fatal(err)
	}
	key := newKeyPEM(t)
	if err := SetGitHubApp(context.Background(), dir, GitHubApp{AppID: 11, InstallationID: 22}, key, "test"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(GitHubKeyPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("key file mode = %o", mode)
		}
	}
	secret := bytes.Split(key, []byte("\n"))[1]
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path == GitHubKeyPath(dir) {
			return err
		}
		body, err := readDataFile(filepath.Dir(path), entry.Name())
		if bytes.Contains(body, secret) || strings.HasSuffix(path, ".tmp") {
			t.Errorf("%s holds the key or is a leftover", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if in, err := InUse(dir); err != nil || in {
		t.Errorf("the data folder is still locked: %v, %v", in, err)
	}

	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var details string
	err = st.SecurityRead(context.Background(), func(sec *store.Security) error {
		events, err := sec.Events(context.Background())
		for _, e := range events {
			if e.Event == EventGitHubSetApp && e.Interface == "cli" {
				details += string(e.Details)
			}
		}
		return err
	})
	if err != nil || details != `{"on_host":true,"app_id":11,"installation_id":22}` {
		t.Errorf("security events = %s, %v", details, err)
	}
}

func TestSetGitHubAppRefusals(t *testing.T) {
	ctx := context.Background()
	key := newKeyPEM(t)
	app := GitHubApp{AppID: 11, InstallationID: 22}
	empty := t.TempDir()
	if err := SetGitHubApp(ctx, empty, app, key, "test"); contract.CodeOf(err) != contract.NotFound {
		t.Errorf("never started: %v", err)
	}
	if err := SetGitHubApp(ctx, filepath.Join(empty, "missing"), app, key, "test"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing folder: %v", err)
	}
	if err := SetGitHubApp(ctx, empty, app, []byte("nonsense"), "test"); !errors.Is(err, github.ErrBadKey) {
		t.Errorf("bad key: %v", err)
	}
	if err := SetGitHubApp(ctx, empty, GitHubApp{AppID: 11}, key, "test"); err == nil {
		t.Error("no installation: want an error")
	}
	if _, err := os.Stat(GitHubKeyPath(empty)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused call left a key: %v", err)
	}
}

func TestSetGitHubAppWaitsForWhoeverHoldsTheFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
		t.Fatal(err)
	}
	saved := lockWait
	lockWait = 50 * time.Millisecond
	t.Cleanup(func() { lockWait = saved })
	unlock, err := tryLockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = SetGitHubApp(context.Background(), dir, GitHubApp{AppID: 11, InstallationID: 22}, newKeyPEM(t), "test")
	if !errors.Is(err, ErrRunning) {
		t.Errorf("err = %v, want ErrRunning", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
}

func TestARunningInstanceLinksBoardsThroughItsGitHubApp(t *testing.T) {
	captured := captureDeps(t)
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	d := <-captured
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"ghs_x","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":77,"name":"Giraffe","owner":{"login":"Zoo"},"default_branch":"trunk"}`)
	}))
	t.Cleanup(fake.Close)
	d.GitHub.BaseURL = fake.URL
	token := issueTestToken(t, d)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) SELECT 1, id, 1 FROM account WHERE name = 'alice'`,
	} {
		if _, err := d.Store.Task.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	call := func(method, action string) string {
		req, err := http.NewRequest(method, "http://127.0.0.1:"+strconv.Itoa(r.running.Port)+"/api/v1/boards/GJ/"+action, strings.NewReader(`{"owner":"zoo","name":"giraffe"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Jobboard-Token-Source", "store")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", action)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	link := func() string { return call(http.MethodPut, "repository") }
	if got := link(); !strings.Contains(got, "no GitHub App") {
		t.Errorf("without an App: %s", got)
	}
	if err := SetGitHubApp(context.Background(), dir, GitHubApp{AppID: 11, InstallationID: 22}, newKeyPEM(t), "test"); err != nil {
		t.Fatal(err)
	}
	if got := link(); !strings.Contains(got, "step_up_required") {
		t.Errorf("with an App: %s", got)
	}
	if got := call(http.MethodPost, "import-issues"); !strings.Contains(got, "not linked to a GitHub repository") {
		t.Errorf("import: %s", got)
	}
	var shown string
	if err := d.Store.Task.Reader.QueryRow(`SELECT description FROM step_up WHERE action = 'board.link_repository'`).Scan(&shown); err != nil || !strings.Contains(shown, "Zoo/Giraffe") {
		t.Errorf("the confirmation shows %q, %v", shown, err)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
}

func TestARunningInstanceSynchronisesPullRequests(t *testing.T) {
	jobs := pullRequestJobs(Deps{})
	if len(jobs) != 2 || jobs[0].Name != "pr-sync" || jobs[0].Every != time.Minute || jobs[0].RespectGrace || !jobs[0].Background ||
		jobs[1].Name != "github-gateway" || jobs[1].Every != 5*time.Second || jobs[1].RespectGrace || !jobs[1].Background {
		t.Errorf("jobs = %+v", jobs)
	}
	captured := captureDeps(t)
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	deps := <-captured
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"ghs_x","expires_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
			return
		}
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "100")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		_, _ = io.WriteString(w, `{"data":{"repository":{"databaseId":77,"p0":{"number":12,"state":"OPEN"}}}}`)
	}))
	t.Cleanup(fake.Close)
	deps.GitHub.BaseURL = fake.URL
	ctx := context.Background()
	if err := SetGitHubApp(ctx, dir, GitHubApp{AppID: 11, InstallationID: 22}, newKeyPEM(t), "test"); err != nil {
		t.Fatal(err)
	}
	token := issueTestToken(t, deps)
	exec := func(query string) {
		t.Helper()
		if _, err := deps.Store.Task.Writer.Exec(query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	exec(`INSERT INTO board (id, key, name, repo_host, repo_owner, repo_name, repo_github_id, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1)`)
	exec(`INSERT INTO board_member (board_id, account_id, added_at) SELECT 1, id, 1 FROM account WHERE name = 'alice'`)
	exec(`INSERT INTO ticket (id, board_id, number, title, stage, priority, rank, created_at, updated_at) VALUES (1, 1, 1, 'T', 'ready', 2, 'm', 1, 1)`)
	exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (1, 'pr', 'https://github.com/Zoo/Giraffe/pull/12', 1)`)

	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(r.running.Port)+"/api/v1/tickets/GJ-1/pr-sync", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", "sync-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"outcome":"synced"`)) {
		t.Fatalf("sync = %d %s, %v", resp.StatusCode, body, err)
	}

	exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('pr_sync_interval_ms', '900000', 1)`)
	exec(`UPDATE board SET last_pr_sync_at = 1`)
	exec(`UPDATE pull_request SET synced_at = 1`)
	if _, err := deps.Pulls.RunScheduled(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var synced int64
	if err := deps.Store.Task.Reader.QueryRow(`SELECT synced_at FROM pull_request`).Scan(&synced); err != nil || synced != 1 {
		t.Errorf("synced_at = %d, %v, want no scheduled sync below the budget reserve", synced, err)
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
}

func TestAGitHubThatDoesNotAnswerHoldsUpNothing(t *testing.T) {
	t.Run("scheduled sync", func(t *testing.T) { gitHubThatDoesNotAnswer(t, "('pr_sync_interval_ms', '900000', 1)", false) })
	t.Run("gateway", func(t *testing.T) { gitHubThatDoesNotAnswer(t, "('github_gateway_mode', '\"polling\"', 1)", true) })
}

func gitHubThatDoesNotAnswer(t *testing.T, setting string, resumes bool) {
	captured := captureDeps(t)
	dir := filepath.Join(t.TempDir(), "inst")
	first := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	deps := <-captured
	for _, q := range []string{
		`INSERT INTO board (id, key, name, repo_host, repo_owner, repo_name, repo_github_id, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1)`,
		`INSERT INTO ticket (id, board_id, number, title, stage, priority, rank, created_at, updated_at) VALUES (1, 1, 1, 'T', 'ready', 2, 'm', 1, 1)`,
		`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (1, 'pr', 'https://github.com/Zoo/Giraffe/pull/12', 1)`,
		`INSERT INTO instance_setting (key, value, updated_at) VALUES ` + setting,
	} {
		if _, err := deps.Store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := first.stop(); err != nil {
		t.Fatal(err)
	}
	if err := SetGitHubApp(context.Background(), dir, GitHubApp{AppID: 11, InstallationID: 22}, newKeyPEM(t), "test"); err != nil {
		t.Fatal(err)
	}

	asked, left := make(chan struct{}, 8), make(chan struct{}, 8)
	fake := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		asked <- struct{}{}
		<-req.Context().Done()
		left <- struct{}{}
	}))
	t.Cleanup(fake.Close)
	var otherRuns atomic.Int64
	RegisterJobs(func(d Deps) []scheduler.Job {
		d.GitHub.BaseURL = fake.URL
		return []scheduler.Job{{Name: "other", Every: time.Second, Run: func(context.Context, int64) (bool, error) {
			otherRuns.Add(1)
			return false, nil
		}}}
	})
	r := startRun(t, Config{DataDir: dir})
	deps = <-captured
	select {
	case <-asked:
	case <-time.After(30 * time.Second):
		t.Fatal("GitHub was not asked")
	}
	clock, runs := deps.Clock.NowITime(), otherRuns.Load()
	waitFor(t, "the clock and the other job to go on", func() bool {
		return deps.Clock.NowITime() >= clock+2500 && otherRuns.Load() >= runs+2
	})
	if len(left) != 0 {
		t.Fatal("the clock and the other job went on only after the call to GitHub had ended")
	}

	if resumes {
		maintenance := func(on int) {
			t.Helper()
			if _, err := deps.Store.Task.Writer.Exec(`UPDATE instance SET maintenance = ?`, on); err != nil {
				t.Fatal(err)
			}
		}
		maintenance(1)
		select {
		case <-left:
		case <-time.After(5 * time.Second):
			t.Fatal("the call to GitHub goes on in maintenance mode")
		}
		maintenance(0)
		select {
		case <-asked:
		case <-time.After(30 * time.Second):
			t.Fatal("GitHub was not asked again after maintenance mode")
		}
	}

	stopping := time.Now()
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(stopping); took > 5*time.Second {
		t.Errorf("stopping took %s, want the call to be cancelled", took)
	}
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Error("the call to GitHub outlived the instance")
	}
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test", ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var recorded string
	if err := st.Task.Reader.QueryRow(`SELECT COALESCE(p.last_error, '') || '|' || COALESCE(b.last_pr_sync_at, '') FROM pull_request p, board b`).Scan(&recorded); err != nil || recorded != "|" {
		t.Errorf("the cancelled sync recorded %q, %v", recorded, err)
	}
}

func TestTheInstanceTellsWhetherItHasAGitHubAppAndNothingAboutIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	u := newPasskeyUser(t, dir, r.running.Port)
	want := func(configured string) {
		t.Helper()
		got := u.instance()
		if !strings.Contains(got, `"github_configured":`+configured) {
			t.Errorf("instance = %s, want github_configured %s", got, configured)
		}
		for _, detail := range []string{"4711", "8822", "PRIVATE KEY", GitHubKeyFileName} {
			if strings.Contains(got, detail) {
				t.Errorf("instance = %s, which holds %s", got, detail)
			}
		}
	}
	want("false")
	if err := SetGitHubApp(context.Background(), dir, GitHubApp{AppID: 4711, InstallationID: 8822}, newKeyPEM(t), "test"); err != nil {
		t.Fatal(err)
	}
	want("true")
	if err := os.Remove(GitHubKeyPath(dir)); err != nil {
		t.Fatal(err)
	}
	want("false")
}
