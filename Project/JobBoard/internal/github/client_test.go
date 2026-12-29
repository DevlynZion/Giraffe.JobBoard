package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const (
	testApp          = int64(12)
	testInstallation = int64(345)
)

var testKey = sync.OnceValue(newTestKey)

func newTestKey() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
}

func pkcs1(key *rsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func pkcs8(t *testing.T, key any) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

type fixture struct {
	t          *testing.T
	store      *store.Store
	settings   *settings.Service
	client     *Client
	logs       *bytes.Buffer
	credential Credential
	sourceErr  error

	mu      sync.Mutex
	now     time.Time
	mints   []string
	calls   []*http.Request
	bodies  []string
	mint    http.HandlerFunc
	respond http.HandlerFunc
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	credential, err := NewCredential(testApp, testInstallation, pkcs1(testKey()))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, store: st, logs: &bytes.Buffer{}, credential: credential, now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	f.settings = settings.New(st, write.New(st, f.clock))
	server := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(server.Close)
	f.client = f.newClient(server.URL)
	return f
}

func (f *fixture) newClient(address string) *Client {
	c := New(f.store, f.settings, func() (Credential, error) { return f.credential, f.sourceErr })
	c.BaseURL = address
	c.Logger = slog.New(slog.NewTextHandler(f.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c.now, c.Budget.now = f.clock, f.clock
	return c
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	respond := f.respond
	if strings.HasSuffix(r.URL.Path, "/access_tokens") {
		f.mints = append(f.mints, r.URL.Path+" "+bearer)
		respond = f.mint
		if respond == nil {
			token, expires := fmt.Sprintf("ghs_token%d", len(f.mints)), f.now.Add(time.Hour)
			respond = func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"token": token, "expires_at": expires})
			}
		}
	} else {
		f.calls = append(f.calls, r)
		f.bodies = append(f.bodies, string(body))
	}
	f.mu.Unlock()
	if respond == nil {
		_, _ = io.WriteString(w, `{}`)
		return
	}
	respond(w, r)
}

func (f *fixture) get() error {
	_, err := f.client.Get(context.Background(), "/repos/o/r", "", nil)
	return err
}

func (f *fixture) mustGet() {
	f.t.Helper()
	if err := f.get(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) lastBearer() string {
	return strings.TrimPrefix(f.calls[len(f.calls)-1].Header.Get("Authorization"), "Bearer ")
}

func answerWith(status int, body string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestInstallationTokenIsKeptUntilFiveMinutesBeforeItExpires(t *testing.T) {
	f := newFixture(t)
	f.mustGet()
	f.advance(55*time.Minute - time.Second)
	f.mustGet()
	if len(f.mints) != 1 || f.lastBearer() != "ghs_token1" {
		t.Fatalf("mints = %d, bearer = %q, want one token used twice", len(f.mints), f.lastBearer())
	}
	f.advance(time.Second)
	f.mustGet()
	if len(f.mints) != 2 || f.lastBearer() != "ghs_token2" {
		t.Errorf("mints = %d, bearer = %q, want a new token 5 minutes before expiry", len(f.mints), f.lastBearer())
	}
}

func TestConcurrentCallsShareOneToken(t *testing.T) {
	f := newFixture(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := f.get(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(f.mints) != 1 || len(f.calls) != 8 {
		t.Errorf("mints = %d, calls = %d, want 1 and 8", len(f.mints), len(f.calls))
	}
}

func TestAppTokenIsAShortLivedSignedJWT(t *testing.T) {
	f := newFixture(t)
	f.mustGet()
	path, jwt, _ := strings.Cut(f.mints[0], " ")
	if path != "/app/installations/345/access_tokens" {
		t.Errorf("path = %q", path)
	}
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&testKey().PublicKey, crypto.SHA256, sum[:], signature); err != nil {
		t.Errorf("signature: %v", err)
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	if string(header) != `{"alg":"RS256","typ":"JWT"}` {
		t.Errorf("header = %s", header)
	}
	payload, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Iss != "12" || claims.Iat != f.now.Add(-time.Minute).Unix() || claims.Exp != f.now.Add(9*time.Minute).Unix() {
		t.Errorf("claims = %+v", claims)
	}
}

func TestAnUnauthorizedAnswerDropsTheToken(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusUnauthorized, `{"message":"Bad credentials"}`)
	var status *StatusError
	if err := f.get(); !errors.As(err, &status) || status.Status != http.StatusUnauthorized || status.Message != "Bad credentials" {
		t.Fatalf("err = %v", err)
	}
	f.respond = nil
	f.mustGet()
	if len(f.mints) != 2 || f.lastBearer() != "ghs_token2" {
		t.Errorf("mints = %d, bearer = %q, want a new token", len(f.mints), f.lastBearer())
	}
}

func TestANewCredentialReplacesTheTokenAndTheKnownBudget(t *testing.T) {
	f := newFixture(t)
	f.respond = answerWith(http.StatusOK, `{}`, rateHeaders(5000, 10, f.now.Add(time.Hour), "core")...)
	f.mustGet()
	next, err := NewCredential(testApp, testInstallation+1, pkcs1(testKey()))
	if err != nil {
		t.Fatal(err)
	}
	f.credential = next
	f.respond = answerWith(http.StatusOK, `{}`, rateHeaders(5000, 4999, f.now.Add(time.Hour), "core")...)
	f.mustGet()
	if len(f.mints) != 2 || !strings.HasPrefix(f.mints[1], "/app/installations/346/") || f.lastBearer() != "ghs_token2" {
		t.Errorf("mints = %d, bearer = %q", len(f.mints), f.lastBearer())
	}
	f.wantRate(5000, 4999, f.now.Add(time.Hour))
}

func TestWithoutACredentialNothingIsSent(t *testing.T) {
	f := newFixture(t)
	f.credential = Credential{}
	if err := f.get(); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("empty credential: %v", err)
	}
	f.sourceErr = ErrNotConfigured
	if err := f.get(); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("source error: %v", err)
	}
	if len(f.mints)+len(f.calls) != 0 {
		t.Errorf("sent %d requests", len(f.mints)+len(f.calls))
	}
}

func TestMintFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		mint http.HandlerFunc
		want string
	}{
		"unknown installation": {answerWith(http.StatusNotFound, `{"message":"Not Found"}`), "404 Not Found: Not Found"},
		"no token":             {answerWith(http.StatusCreated, `{}`), "no usable token"},
		"not JSON":             {answerWith(http.StatusCreated, `<html>`), "no usable token"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.mint = tc.mint
			if err := f.get(); err == nil || !strings.Contains(err.Error(), tc.want) || len(f.calls) != 0 {
				t.Errorf("err = %v, calls = %d, want %q and none", err, len(f.calls), tc.want)
			}
		})
	}
}

func TestGetSendsAndKeepsTheETag(t *testing.T) {
	f := newFixture(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `W/"one"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		answerWith(http.StatusOK, `{"name":"r"}`, "ETag", `W/"one"`)(w, r)
	}
	ctx := context.Background()
	var repo struct{ Name string }
	first, err := f.client.Get(ctx, "/repos/o/r?x=1", "", &repo)
	if err != nil || first != (Reply{ETag: `W/"one"`}) || repo.Name != "r" {
		t.Fatalf("first = %+v, %+v, %v", first, repo, err)
	}
	repo.Name = "kept"
	second, err := f.client.Get(ctx, "/repos/o/r?x=1", first.ETag, &repo)
	if err != nil || second != (Reply{ETag: `W/"one"`, NotModified: true}) || repo.Name != "kept" {
		t.Errorf("second = %+v, %+v, %v", second, repo, err)
	}
	sent := f.calls[0]
	if sent.URL.String() != "/repos/o/r?x=1" || sent.Header.Get("User-Agent") != "jobboard" || sent.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
		t.Errorf("sent %s with %v", sent.URL, sent.Header)
	}
	if _, err := f.client.Get(ctx, "repos/o/r", "", nil); err == nil {
		t.Error("a path without a slash: want an error")
	}
}

func TestGraphQL(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.respond = answerWith(http.StatusOK, `{"data":{"viewer":{"login":"app"}}}`)
	var out struct{ Viewer struct{ Login string } }
	if err := f.client.GraphQL(ctx, "query($n:Int){viewer{login}}", map[string]any{"n": 1}, &out); err != nil || out.Viewer.Login != "app" {
		t.Fatalf("out = %+v, %v", out, err)
	}
	if want := `{"query":"query($n:Int){viewer{login}}","variables":{"n":1}}`; f.bodies[0] != want || f.calls[0].Method != http.MethodPost || f.calls[0].URL.Path != "/graphql" {
		t.Errorf("sent %s %s %s", f.calls[0].Method, f.calls[0].URL, f.bodies[0])
	}
	f.respond = answerWith(http.StatusOK, `{"data":{"viewer":{"login":"partial"}},"errors":[{"type":"NOT_FOUND","message":"no such repository"},{"message":"x"}]}`)
	var failed GraphQLErrors
	err := f.client.GraphQL(ctx, "{viewer{login}}", nil, &out)
	if !errors.As(err, &failed) || failed[0].Type != "NOT_FOUND" || out.Viewer.Login != "partial" || !strings.HasSuffix(err.Error(), "no such repository (and 1 more)") {
		t.Errorf("partial answer: %v, %+v", err, out)
	}
	for name, body := range map[string]string{"not JSON": `<html>`, "cut off": `{"data":{"viewer"`, "other data": `{"data":[]}`} {
		f.respond = answerWith(http.StatusOK, body)
		if err := f.client.GraphQL(ctx, "{viewer{login}}", nil, &out); !errors.Is(err, ErrBadAnswer) {
			t.Errorf("%s: %v, want ErrBadAnswer", name, err)
		}
	}
}

func TestGitHubBeingDownIsOnlyAnError(t *testing.T) {
	f := newFixture(t)
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	f.client.BaseURL = down.URL
	if err := f.get(); err == nil {
		t.Fatal("want an error")
	}
	var rows int
	if err := f.store.Task.Reader.QueryRow(`SELECT COUNT(*) FROM github_state`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("github_state rows = %d, %v, want none", rows, err)
	}
	if allowed, err := f.client.Budget.AllowScheduled(context.Background()); err != nil || !allowed {
		t.Errorf("AllowScheduled = %v, %v", allowed, err)
	}
}

func TestAWaitingCallStopsWithItsContext(t *testing.T) {
	f := newFixture(t)
	f.client.turn <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.client.installationToken(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

func TestSecretsNeverReachLogsOrErrors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var seen strings.Builder
	note := func(err error) {
		t.Helper()
		if err == nil {
			t.Error("want an error")
		}
		fmt.Fprintf(&seen, "%v %+v\n", err, err)
	}
	f.mustGet()
	f.respond = answerWith(http.StatusUnauthorized, `{"message":"Bad credentials"}`)
	note(f.get())
	f.mint = answerWith(http.StatusUnauthorized, `{"message":"A JSON web token could not be decoded"}`)
	note(f.get())
	f.mint = nil
	f.respond = answerWith(http.StatusForbidden, `{"message":"secondary rate limit"}`, "Retry-After", "1")
	note(f.get())
	f.advance(time.Minute)
	f.client.BaseURL = "http://127.0.0.1:0"
	note(f.get())
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.client.Budget.record(ctx, header(rateHeaders(5000, 1, f.now, "core"))); err == nil {
		t.Error("a closed store: want an error")
	}
	_, badKey := NewCredential(1, 1, bytes.Replace(pkcs1(testKey()), []byte("MII"), []byte("AAA"), 1))
	note(badKey)

	logger := f.client.Logger
	logger.Info("credential", "credential", f.credential, "pointer", &f.credential)
	slog.New(slog.NewJSONHandler(f.logs, nil)).Info("credential", "credential", f.credential)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x"} {
		if got := fmt.Sprintf(verb, f.credential); got != "GitHub App 12, installation 345" {
			t.Errorf("%s = %q", verb, got)
		}
	}

	seen.WriteString(f.logs.String())
	secrets := []string{"PRIVATE KEY", "ghs_token", testKey().D.String(), fmt.Sprintf("%x", testKey().D), testKey().Primes[0].String()}
	for line := range strings.Lines(string(pkcs1(testKey()))) {
		secrets = append(secrets, strings.TrimSpace(line))
	}
	for _, mint := range f.mints {
		_, jwt, _ := strings.Cut(mint, " ")
		secrets = append(secrets, jwt)
	}
	if !strings.Contains(seen.String(), "GitHub rate limit reached") || !strings.Contains(seen.String(), "GitHub App 12") {
		t.Fatalf("the test logged too little: %s", seen.String())
	}
	for _, secret := range secrets {
		if strings.Contains(seen.String(), secret) {
			t.Errorf("%q reached a log or an error", secret[:min(len(secret), 12)])
		}
	}
}

func TestNewCredentialChecksItsInput(t *testing.T) {
	good := pkcs1(testKey())
	for _, format := range [][]byte{good, pkcs8(t, testKey())} {
		if _, err := NewCredential(1, 2, format); err != nil {
			t.Errorf("a good key: %v", err)
		}
	}
	elliptical, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("x")})
	broken := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})
	for i, key := range [][]byte{nil, []byte("no key"), public, broken, pkcs8(t, elliptical)} {
		if _, err := NewCredential(1, 2, key); !errors.Is(err, ErrBadKey) {
			t.Errorf("bad key %d: %v", i, err)
		}
	}
	for _, ids := range [][2]int64{{0, 2}, {1, 0}, {-1, 2}} {
		if _, err := NewCredential(ids[0], ids[1], good); err == nil {
			t.Errorf("IDs %v: want an error", ids)
		}
	}
}

func rateHeaders(limit, remaining int64, reset time.Time, resource string) []string {
	return []string{
		"X-RateLimit-Limit", strconv.FormatInt(limit, 10), "X-RateLimit-Remaining", strconv.FormatInt(remaining, 10),
		"X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10), "X-RateLimit-Resource", resource,
	}
}

func header(pairs []string) http.Header {
	h := http.Header{}
	for i := 0; i < len(pairs); i += 2 {
		h.Set(pairs[i], pairs[i+1])
	}
	return h
}
