package instance

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/scheduler"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type runResult struct {
	running Running
	stdout  *syncBuffer
	stop    func() error
}

func portPtr(p int) *int { return &p }

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func startRun(t *testing.T, cfg Config) runResult {
	t.Helper()
	out := &syncBuffer{}
	cfg.Stdout = out
	if cfg.Logger == nil {
		cfg.Logger = quietLogger()
	}
	if cfg.AppVersion == "" {
		cfg.AppVersion = "test"
	}
	ready := make(chan Running, 1)
	cfg.Ready = func(r Running) { ready <- r }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	var stopped bool
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			return errors.New("Run did not return after cancel")
		}
	}
	t.Cleanup(func() { _ = stop() })
	select {
	case r := <-ready:
		return runResult{running: r, stdout: out, stop: stop}
	case err := <-done:
		stopped = true
		cancel()
		t.Fatalf("Run returned before ready: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not become ready")
	}
	return runResult{}
}

func getHealthz(t *testing.T, port int) {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ok"`) {
		t.Fatalf("GET /healthz = %d %s", resp.StatusCode, body)
	}
}

var bootstrapLine = regexp.MustCompile(`(?m)^Bootstrap code \(shown once, on first start only\): (\S+)$`)

func TestRunServesHealthzAndWritesInstanceFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if r.running.Port == 0 {
		t.Fatal("Running.Port = 0, want the chosen port")
	}
	getHealthz(t, r.running.Port)

	f, found, err := ReadFile(dir)
	if err != nil || !found {
		t.Fatalf("ReadFile = found %v, err %v", found, err)
	}
	if f.Format != FileFormat || f.Profile != "solo" || f.Listen.Host != DefaultHost {
		t.Errorf("instance.json = %+v", f)
	}
	if f.Listen.Port != r.running.Port {
		t.Errorf("instance.json port = %d, want the chosen port %d", f.Listen.Port, r.running.Port)
	}
	abs, _ := filepath.Abs(dir)
	want := Paths{
		Data:       abs,
		TaskDB:     filepath.Join(abs, store.TaskFileName),
		SecurityDB: filepath.Join(abs, store.SecurityFileName),
		Secrets:    filepath.Join(abs, SecretsDirName),
		Backups:    filepath.Join(abs, BackupsDirName),
	}
	if f.Paths != want {
		t.Errorf("paths = %+v, want %+v", f.Paths, want)
	}
	for _, p := range []string{want.TaskDB, want.SecurityDB} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("stat %s: %v", p, err)
		}
	}
	if err := r.stop(); err != nil {
		t.Fatalf("Run after cancel = %v, want nil", err)
	}
	if _, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", r.running.Port)); err == nil {
		t.Error("server still answers after shutdown")
	}
}

func TestRunCreatesOwnerOnlyFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits do not apply on Windows")
	}
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, SecretsDirName)} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o700 {
			t.Errorf("%s mode = %o, want 700", p, mode)
		}
	}
	info, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("instance.json mode = %o, want 600", mode)
	}
}

func TestBootstrapCodeIsPrintedOnFirstStartOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	first := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := first.stop(); err != nil {
		t.Fatal(err)
	}
	matches := bootstrapLine.FindAllStringSubmatch(first.stdout.String(), -1)
	if len(matches) != 1 || len(matches[0][1]) < 16 {
		t.Fatalf("first start stdout = %q, want one bootstrap code line", first.stdout.String())
	}

	second := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	getHealthz(t, second.running.Port)
	if err := second.stop(); err != nil {
		t.Fatal(err)
	}
	if out := second.stdout.String(); strings.Contains(out, "Bootstrap code") || strings.Contains(out, matches[0][1]) {
		t.Errorf("second start stdout = %q, want no bootstrap code", out)
	}
}

func TestPortComesFromInstanceFileWhenNotGiven(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	first := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	port := first.running.Port
	if err := first.stop(); err != nil {
		t.Fatal(err)
	}
	second := startRun(t, Config{DataDir: dir})
	defer func() { _ = second.stop() }()
	if second.running.Port != port {
		t.Errorf("port = %d, want %d from instance.json", second.running.Port, port)
	}
}

func TestNewInstanceFileDefaultsToPort7744(t *testing.T) {
	dir := t.TempDir()
	f, err := prepareFile(Config{DataDir: dir}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Listen != (Listen{Host: "localhost", Port: 7744}) || DefaultPort != 7744 {
		t.Errorf("listen = %+v, want localhost:7744", f.Listen)
	}
}

func TestTeamAndUnknownProfilesAreRefused(t *testing.T) {
	for _, profile := range []string{"team", "Team", "cluster"} {
		dir := filepath.Join(t.TempDir(), "inst")
		err := Run(context.Background(), Config{DataDir: dir, Profile: profile, Stdout: io.Discard, Logger: quietLogger()})
		if err == nil {
			t.Errorf("profile %q: Run = nil, want an error", profile)
			continue
		}
		if profile != "cluster" && !errors.Is(err, ErrTeamOnHold) {
			t.Errorf("profile %q: err = %v, want ErrTeamOnHold", profile, err)
		}
		if profile == "cluster" && !errors.Is(err, ErrUnknownProfile) {
			t.Errorf("profile %q: err = %v, want ErrUnknownProfile", profile, err)
		}
		if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("profile %q: data folder was created", profile)
		}
	}
}

func TestTeamProfileInInstanceFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	body, _ := json.Marshal(File{Format: 1, Profile: "team", Listen: Listen{Host: DefaultHost, Port: 0}})
	if err := os.WriteFile(filepath.Join(dir, FileName), body, 0o600); err != nil {
		t.Fatal(err)
	}
	err := Run(context.Background(), Config{DataDir: dir, Stdout: io.Discard, Logger: quietLogger()})
	if !errors.Is(err, ErrTeamOnHold) {
		t.Errorf("Run = %v, want ErrTeamOnHold", err)
	}
}

func TestBadInstanceFileIsRefused(t *testing.T) {
	cases := map[string]string{
		"not json":       "{",
		"newer format":   `{"format": 99, "profile": "solo"}`,
		"network host":   `{"format": 1, "profile": "solo", "listen": {"host": "0.0.0.0", "port": 0}}`,
		"port too large": `{"format": 1, "profile": "solo", "listen": {"host": "localhost", "port": 70000}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Run(context.Background(), Config{DataDir: dir, Stdout: io.Discard, Logger: quietLogger()}); err == nil {
				t.Error("Run = nil, want an error")
			}
		})
	}
}

func TestMissingDataDirIsRefused(t *testing.T) {
	if err := Run(context.Background(), Config{Stdout: io.Discard, Logger: quietLogger()}); !errors.Is(err, ErrNoDataDir) {
		t.Errorf("Run = %v, want ErrNoDataDir", err)
	}
}

func TestBuiltinCatalogueIsMergedAtStart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0)})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var count int
	if err := st.Task.Reader.QueryRow("SELECT COUNT(*) FROM ai_product").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Error("ai_product is empty, want the built-in catalogue")
	}
}

func TestRegisteredJobsRunOnTheScheduler(t *testing.T) {
	ran := make(chan struct{}, 1)
	jobsMu.Lock()
	saved := jobFactories
	jobsMu.Unlock()
	t.Cleanup(func() {
		jobsMu.Lock()
		jobFactories = saved
		jobsMu.Unlock()
	})
	RegisterJobs(func(d Deps) []scheduler.Job {
		if d.Store == nil || d.Clock == nil || d.Pipeline == nil || d.Catalogue == nil || d.Tokens == nil || d.Backups == nil || d.Events == nil || d.Logger == nil {
			t.Error("Deps has a nil field")
		}
		return []scheduler.Job{{
			Name:  "test-job",
			Every: time.Hour,
			Run: func(context.Context, scheduler.ITime) (bool, error) {
				select {
				case ran <- struct{}{}:
				default:
				}
				return false, nil
			},
		}}
	})
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
		t.Error("registered job did not run")
	}
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
}

var (
	slowEntered = make(chan struct{}, 1)
	slowRelease = make(chan struct{})
)

func init() {
	api.Register(func(r *api.Router) {
		r.Get("/test-slow", func(w http.ResponseWriter, _ *http.Request) {
			slowEntered <- struct{}{}
			<-slowRelease
			w.WriteHeader(http.StatusOK)
		})
	})
}

func TestInFlightRequestFinishesBeforeShutdown(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	status := make(chan int, 1)
	go func() {
		resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/test-slow", r.running.Port))
		if err != nil {
			status <- 0
			return
		}
		_ = resp.Body.Close()
		status <- resp.StatusCode
	}()
	<-slowEntered
	stopped := make(chan error, 1)
	go func() { stopped <- r.stop() }()
	select {
	case err := <-stopped:
		t.Fatalf("Run returned %v while a request was in flight", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(slowRelease)
	if got := <-status; got != http.StatusOK {
		t.Errorf("in-flight request status = %d, want 200", got)
	}
	if err := <-stopped; err != nil {
		t.Errorf("Run = %v, want a clean shutdown", err)
	}
}

func TestAPIDepsCarryTheFeedAndLoopbackOrigins(t *testing.T) {
	d := apiDeps(nil, nil, nil, nil, 7744)
	want := []string{"http://127.0.0.1:7744", "http://[::1]:7744", "http://localhost:7744"}
	if strings.Join(d.Origins, " ") != strings.Join(want, " ") {
		t.Errorf("origins = %v, want %v", d.Origins, want)
	}
	if got := apiDeps(nil, nil, nil, nil, 0).Origins; len(got) != 0 {
		t.Errorf("origins for port 0 = %v, want none", got)
	}
}

func TestRunTightensAnExistingDataFolderAndLogsIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0), Logger: slog.New(slog.NewTextHandler(logs, nil))})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "tightened folder permissions to owner-only") || !strings.Contains(logs.String(), dir) {
		t.Errorf("logs = %q, want a line about tightening %s", logs.String(), dir)
	}

	logs2 := &syncBuffer{}
	again := startRun(t, Config{DataDir: dir, Port: portPtr(0), Logger: slog.New(slog.NewTextHandler(logs2, nil))})
	if err := again.stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs2.String(), "tightened") {
		t.Errorf("second start logs = %q, want no tightening", logs2.String())
	}
}

func TestRunDoesNotLogTighteningForANewDataFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	logs := &syncBuffer{}
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0), Logger: slog.New(slog.NewTextHandler(logs, nil))})
	if err := r.stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), "tightened") {
		t.Errorf("logs = %q, want no tightening for a folder Run created", logs.String())
	}
}

func TestRunServesPasskeySignInForTheLocalhostOrigin(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/v1/webauthn/login/begin", r.running.Port), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Idempotency-Key", "k1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST login/begin: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"ceremony_id"`) || !strings.Contains(string(body), `"rpId":"localhost"`) {
		t.Fatalf("login/begin = %d %s", resp.StatusCode, body)
	}
	resp2, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/api/v1/webauthn/passkeys", r.running.Port))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("passkeys without a session = %d", resp2.StatusCode)
	}
}

func TestRunServesTheWebUI(t *testing.T) {
	r := startRun(t, Config{DataDir: filepath.Join(t.TempDir(), "inst"), Port: portPtr(0)})
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", r.running.Port))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/signin" {
		t.Errorf("GET / = %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestRunKeepsStreamsWithAccessOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inst")
	if err := startRun(t, Config{DataDir: dir, Port: portPtr(0)}).stop(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, dir, store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	for _, q := range []string{
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1)`,
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1)`,
	} {
		if _, err := st.Task.Writer.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	issued, err := token.NewService(st, nil).Issue(ctx, 1, "cli", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	signedIn, err := session.NewService(st, nil).Create(ctx, 1, session.Client{})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	r := startRun(t, Config{DataDir: dir, Port: portPtr(0), eventStreams: api.EventStreamOptions{KeepAlive: 20 * time.Millisecond}})
	for _, credential := range []struct{ name, header, value string }{
		{"token", api.HeaderAuthorization, "Bearer " + issued.Token},
		{"session", "Cookie", session.CookieName + "=" + signedIn.Value},
	} {
		t.Run(credential.name, func(t *testing.T) {
			reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/v1/boards/GJ/events", r.running.Port), nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(credential.header, credential.value)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			lines := bufio.NewScanner(resp.Body)
			checks := 0
			for checks < 3 && lines.Scan() {
				if lines.Text() == ": keep-alive" {
					checks++
				}
			}
			if checks < 3 {
				t.Fatalf("the stream ended after %d checks (%v), want it to stay open", checks, lines.Err())
			}
		})
	}
}
