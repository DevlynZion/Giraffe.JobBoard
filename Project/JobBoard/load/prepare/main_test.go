package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
)

func startInstance(t *testing.T, dir string) int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan int, 1)
	done := make(chan error, 1)
	port := 0
	go func() {
		done <- instance.Run(ctx, instance.Config{
			DataDir: dir, Port: &port, Stdout: io.Discard, Logger: slog.New(slog.DiscardHandler),
			Ready: func(r instance.Running) { ready <- r.Port },
		})
	}()
	select {
	case p := <-ready:
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
		return p
	case err := <-done:
		cancel()
		t.Fatalf("instance: %v", err)
		return 0
	}
}

func post(t *testing.T, url, token, payload string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(api.HeaderIdempotencyKey, "test-"+filepath.Base(url)+token)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func TestRunPreparesBoardsWhoseAgentsMakeTheirOwnWork(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	address := fmt.Sprintf("http://127.0.0.1:%d", startInstance(t, dir))
	out := filepath.Join(t.TempDir(), "boards.json")
	opts, err := parse([]string{"-data-dir", dir, "-address", address, "-out", out, "-boards", "2", "-agents-per-board", "3", "-setting", "rate_limit_global=120000"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Clean(out))
	if err != nil {
		t.Fatal(err)
	}
	var got prepared
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Boards) != 2 || got.Boards[1].Key != "LB" {
		t.Fatalf("boards = %+v, %v", got, err)
	}
	status, body := post(t, address+"/api/v1/enroll", "", fmt.Sprintf(`{"credential":%q,"worktree_folder":"one"}`, got.Boards[1].Credential))
	var enrolled struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &enrolled); err != nil || status != http.StatusCreated {
		t.Fatalf("enroll = %d %s, %v", status, body, err)
	}
	if status, body := post(t, address+"/api/v1/boards/LB/tickets", enrolled.Data.Token, `{"title":"Work","column":"ready"}`); status != http.StatusCreated {
		t.Fatalf("an agent creating a ready ticket = %d %s", status, body)
	}
	if status, body := post(t, address+"/api/v1/boards/LB/review-next", enrolled.Data.Token, `{}`); status != http.StatusNotFound || !strings.Contains(body, "no_work") {
		t.Fatalf("review-next = %d %s, want no_work", status, body)
	}
	if err := run(context.Background(), opts); err == nil {
		t.Error("a second run on the same instance: no error")
	}
}

func TestParseRefusesOtherHostsAndBadValues(t *testing.T) {
	good := []string{"-data-dir", "d", "-out", "o", "-address", "http://127.0.0.1:1"}
	if _, err := parse(good, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{
		{"-address", "http://192.168.1.2:80"}, {"-address", "http://example.com:80"}, {"-address", "http://127.0.0.1"}, {"-address", "https://127.0.0.1:1"},
		{"-boards", "0"}, {"-boards", "27"}, {"-agents-per-board", "0"}, {"-setting", "x"}, {"-setting", "x=y"}, {"-out", ""},
	} {
		if _, err := parse(append(append([]string{}, good...), extra...), io.Discard); err == nil {
			t.Errorf("%v: no error", extra)
		}
	}
}
