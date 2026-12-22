package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

const testToken = "jbt_AbCdEf0123456789_-XyZabcdefghij"

func TestRedactionRemovesTokensFromEverything(t *testing.T) {
	for _, team := range []bool{true, false} {
		logs := &syncBuffer{}
		logger := NewLogger(logs, team).With(slog.String("preset", "token "+testToken))
		header := http.Header{}
		header.Set("Authorization", "Bearer "+testToken)
		header.Set("Cookie", "session=abc")
		header.Set("X-Note", "carry "+testToken)
		logger.WithGroup("req").Info("saw "+testToken,
			slog.String("plain", "value "+testToken),
			slog.String("Authorization", "Bearer something-else"),
			slog.String("set-cookie", "sid=xyz"),
			slog.Group("nested", slog.String("deep", testToken), slog.String("cookie", "c=1")),
			slog.Any("err", errors.New("failed with "+testToken)),
			slog.Any("headers", header),
			slog.Any("list", []string{"a", testToken}),
			slog.Int("count", 3),
		)
		out := logs.String()
		for _, leaked := range []string{testToken, "something-else", "sid=xyz", "session=abc", "c=1", "AbCdEf"} {
			if strings.Contains(out, leaked) {
				t.Fatalf("team=%v: log leaks %q: %s", team, leaked, out)
			}
		}
		if !strings.Contains(out, "jbt_"+redacted) || !strings.Contains(out, "count") {
			t.Fatalf("team=%v: unexpected log: %s", team, out)
		}
	}
}

func TestLoggerFormatByProfile(t *testing.T) {
	logs := &syncBuffer{}
	NewLogger(logs, true).Info("hello")
	var v map[string]any
	if err := json.Unmarshal([]byte(logs.String()), &v); err != nil {
		t.Fatalf("team log is not JSON: %q", logs.String())
	}
	logs = &syncBuffer{}
	NewLogger(logs, false).Info("hello")
	if !strings.Contains(logs.String(), "msg=hello") {
		t.Fatalf("solo log is not text: %q", logs.String())
	}
}

func TestLogRedactsEnrollmentCredentials(t *testing.T) {
	logs := &syncBuffer{}
	NewLogger(logs, true).Info("enrolling", slog.String("credential", "jbe_ABCDEFGHIJKLMNOPQRSTUVWXYZ"))
	if out := logs.String(); strings.Contains(out, "ABCDEF") || !strings.Contains(out, "jbe_"+redacted) {
		t.Fatalf("log = %s", out)
	}
}

func TestAccessLogRedactsTokenInPath(t *testing.T) {
	h, logs := newTestHandler(t)
	do(t, h, http.MethodGet, APIPrefix+"/tokens/"+testToken, nil, map[string]string{"Authorization": "Bearer " + testToken})
	out := logs.String()
	if strings.Contains(out, testToken) {
		t.Fatalf("access log leaks the token: %s", out)
	}
	if !strings.Contains(out, "jbt_"+redacted) {
		t.Fatalf("access log lost the path: %s", out)
	}
}

func TestRedactionKeepsOrdinaryValues(t *testing.T) {
	logs := &syncBuffer{}
	type point struct{ X, Y int }
	NewLogger(logs, true).Info("ok", slog.Any("p", point{1, 2}), slog.String("s", "plain"))
	var v map[string]any
	if err := json.Unmarshal([]byte(logs.String()), &v); err != nil {
		t.Fatal(err)
	}
	if p, ok := v["p"].(map[string]any); !ok || p["X"] != float64(1) || v["s"] != "plain" {
		t.Fatalf("log = %s", logs.String())
	}
}
