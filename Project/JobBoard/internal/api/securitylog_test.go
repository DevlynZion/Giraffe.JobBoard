package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func newSecurityLogFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	at := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	err := f.store.SecurityWrite(context.Background(), func(sec *store.Security) error {
		for _, ev := range []store.SecurityEvent{
			{At: at, Event: "restore"},
			{At: at.Add(time.Second), Event: "takeover", AccountID: 1, AccountName: "alice", TokenID: 7, SessionID: 9, Interface: "cli", SourceIP: "127.0.0.1", BoardKey: "GJ", Details: json.RawMessage(`{"ticket":"GJ-1"}`)},
		} {
			if err := sec.AppendEvent(context.Background(), ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := buildHandler(quietLogger(), Deps{SecurityLog: securitylog.New(f.store)}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func TestSecurityLogOverHTTP(t *testing.T) {
	const (
		restore  = `{"id":1,"at":"2026-06-01T12:00:00Z","event":"restore"}`
		takeover = `{"id":2,"at":"2026-06-01T12:00:01Z","event":"takeover","account":"alice","token_id":7,"session_id":9,"interface":"cli","source_ip":"127.0.0.1","board":"GJ","details":{"ticket":"GJ-1"}}`
	)
	f := newSecurityLogFixture(t)
	for query, want := range map[string]string{
		"": `{"data":[` + takeover + `,` + restore + `]}`,
		"?event=takeover&account=alice&board=gj&since=2026-06-01T12:00:01Z": `{"data":[` + takeover + `]}`,
		"?event=restore":              `{"data":[` + restore + `]}`,
		"?account=bob":                `{"data":[]}`,
		"?board=OPS":                  `{"data":[]}`,
		"?since=2026-06-01T12:00:02Z": `{"data":[]}`,
	} {
		rec := f.call(http.MethodGet, securityLogPath+query, boardsBob, "", "")
		if rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
			t.Errorf("%q: status %d, body %s, want %s", query, rec.Code, rec.Body.String(), want)
		}
	}
}

func TestSecurityLogPagesOverHTTP(t *testing.T) {
	f := newSecurityLogFixture(t)
	var page struct {
		Data       []securityEntryView `json:"data"`
		NextCursor string              `json:"next_cursor"`
	}
	read := func(query string) {
		t.Helper()
		page.Data, page.NextCursor = nil, ""
		rec := f.call(http.MethodGet, securityLogPath+query, boardsAlice, "", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || len(page.Data) != 1 {
			t.Fatalf("%q: status %d, body %s", query, rec.Code, rec.Body.String())
		}
	}
	read("?limit=1")
	if page.Data[0].ID != 2 || page.NextCursor == "" {
		t.Fatalf("first page = %+v", page)
	}
	read("?limit=1&cursor=" + page.NextCursor)
	if page.Data[0].ID != 1 || page.NextCursor != "" {
		t.Errorf("last page = %+v", page)
	}
}

func TestSecurityLogRefusalsOverHTTP(t *testing.T) {
	f := newSecurityLogFixture(t)
	for _, c := range []struct {
		account, query string
		status         int
		code           string
	}{
		{boardsRobot, "", http.StatusForbidden, "forbidden"},
		{"", "", http.StatusUnauthorized, "identity_not_resolved"},
		{boardsAlice, "?limit=201", http.StatusBadRequest, "invalid_input"},
		{boardsAlice, "?cursor=x", http.StatusBadRequest, "invalid_input"},
		{boardsAlice, "?since=yesterday", http.StatusBadRequest, "invalid_input"},
		{boardsAlice, "?event=restore&event=takeover", http.StatusBadRequest, "invalid_input"},
	} {
		rec := f.call(http.MethodGet, securityLogPath+c.query, c.account, "", "")
		if rec.Code != c.status || string(decodeErr(t, rec).Error.Code) != c.code {
			t.Errorf("account %q %q: status %d, body %s, want %d %s", c.account, c.query, rec.Code, rec.Body.String(), c.status, c.code)
		}
	}
}

func TestSecurityLogWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, securityLogPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
