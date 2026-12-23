package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey/passkeytest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

type webUser struct {
	t       *testing.T
	address string
	headers map[string]string
}

func (u *webUser) post(path string, payload, out any) *http.Response {
	u.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		u.t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, u.address+api.APIPrefix+path, bytes.NewReader(raw))
	if err != nil {
		u.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(client.HeaderIdempotencyKey, client.NewRequestKey())
	for name, value := range u.headers {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		u.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode/100 != 2 {
		u.t.Fatalf("POST %s = %d %s (%v)", path, resp.StatusCode, body, err)
	}
	if err := json.Unmarshal(body, out); err != nil {
		u.t.Fatal(err)
	}
	return resp
}

func (u *webUser) join(port int, code, name string) {
	u.t.Helper()
	var begun struct {
		Data struct {
			CeremonyID string          `json:"ceremony_id"`
			Options    json.RawMessage `json:"options"`
		} `json:"data"`
	}
	u.post("/bootstrap/begin", map[string]string{"code": code, "name": name}, &begun)
	credential, _, err := passkeytest.New(passkey.LocalOrigin(port)).Register(begun.Data.Options)
	if err != nil {
		u.t.Fatal(err)
	}
	var joined any
	resp := u.post("/bootstrap/finish", map[string]any{"ceremony_id": begun.Data.CeremonyID, "credential": json.RawMessage(credential)}, &joined)
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		u.t.Fatalf("cookies = %v", cookies)
	}
	u.headers = map[string]string{
		"Cookie":           cookies[0].Name + "=" + cookies[0].Value,
		session.CSRFHeader: session.CSRFToken(cookies[0].Value),
	}
}

func startInstance(t *testing.T) (dir string, port int) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "inst")
	ready := make(chan instance.Running, 1)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	free := 0
	go func() {
		done <- instance.Run(ctx, instance.Config{
			DataDir: dir, Port: &free, Name: "Home", Profile: "solo", AppVersion: "1.0.0",
			Stdout: io.Discard, Logger: api.NewLogger(io.Discard, false),
			Ready: func(r instance.Running) { ready <- r },
		})
	}()
	select {
	case r := <-ready:
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("stop: %v", err)
			}
		})
		return dir, r.Port
	case err := <-done:
		cancel()
		t.Fatalf("instance: %v", err)
	case <-time.After(30 * time.Second):
		cancel()
		t.Fatal("the instance did not start")
	}
	return "", 0
}

func TestAHumanConnectsSignsInAndOutOfARealInstance(t *testing.T) {
	dir, port := startInstance(t)
	address := fmt.Sprintf("http://127.0.0.1:%d", port)
	code, _, err := instance.ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	web := &webUser{t: t, address: address}
	web.join(port, code, "alice")

	c := newTestCLI(t)
	c.terminal = true
	if code, stdout, stderr := c.run("connect", address, "--yes"); code != 0 || !strings.HasPrefix(stdout, "Connected to Home at "+address+" (ID ") || stderr != "" {
		t.Fatalf("connect: %d, %q, %q", code, stdout, stderr)
	}
	uid := c.known()[0].UID

	a, run := c.app("login")
	a.openBrowser = func(link string) error {
		id := link[strings.LastIndex(link, "/")+1:]
		var decided any
		web.post("/cli-signins/"+id+"/approve", map[string]string{}, &decided)
		return nil
	}
	if code, stdout, stderr := run(); code != 0 || stdout != "Signed in as alice\nas alice\n" {
		t.Fatalf("login: %d, %q, %q", code, stdout, stderr)
	}
	token, err := c.creds.Get(credstore.Service, credstore.HumanKey(uid))
	if err != nil {
		t.Fatal(err)
	}
	c.want([]string{"whoami"}, 0, "alice (human)\ninstance: Home at "+address+"\nboards: none\n", "")
	if code, stdout, stderr := c.run("account", "list"); code != 0 || !strings.Contains(stdout, "\nalice  human  active  last active ") {
		t.Errorf("account list: %d, %q, %q", code, stdout, stderr)
	}
	c.want([]string{"logout"}, 0, "Signed out of Home\nas alice\n", "")
	if _, err := c.creds.Get(credstore.Service, credstore.HumanKey(uid)); err == nil {
		t.Error("the token is still stored")
	}
	if code, _, stderr := c.run("whoami", "--token", token); code != 8 {
		t.Errorf("the revoked token still works: %d, %q", code, stderr)
	}
}
