package settings

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func securityEvents(t *testing.T, st *store.Store) []store.SecurityEvent {
	t.Helper()
	var events []store.SecurityEvent
	err := st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		events, err = sec.Events(context.Background())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestPolicyChangeIsInTheSecurityLog(t *testing.T) {
	for _, key := range []string{PolicyAgentsApproveReady, PolicyAgentsRaisePrio} {
		s, st := openService(t)
		board := addBoard(t, st, "ABC")
		by := write.Meta{ActorID: 7, Interface: write.InterfaceAPI}
		for _, value := range []string{"false", "true", "true", "false"} {
			if err := s.Set(context.Background(), BoardScope(board), key, json.RawMessage(value), by); err != nil {
				t.Fatalf("Set(%s, %s): %v", key, value, err)
			}
		}
		events := securityEvents(t, st)
		want := []string{
			`{"key":"` + key + `","old":false,"new":true}`,
			`{"key":"` + key + `","old":true,"new":false}`,
		}
		if len(events) != len(want) {
			t.Fatalf("%s: %d security events, want %d: %+v", key, len(events), len(want), events)
		}
		for i, e := range events {
			if string(e.Details) != want[i] {
				t.Errorf("details = %s, want %s", e.Details, want[i])
			}
			if e.Event != "policy.change" || e.AccountID != 7 || e.AccountName != "alice" || e.Interface != "api" || e.BoardKey != "ABC" || !e.At.Equal(now) {
				t.Errorf("event = %+v", e)
			}
		}
	}
}

func TestOnlyPolicyKeysAreInTheSecurityLog(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	mustSet(t, s, BoardScope(board), ReviewModel, `"mixed"`)
	mustSet(t, s, InstanceScope(), MaxActiveClaimsPerAgent, "2")
	if events := securityEvents(t, st); len(events) != 0 {
		t.Errorf("security events = %+v, want none", events)
	}
}

func TestPolicyIsNotChangedWhenTheSecurityLogRefuses(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	if _, err := st.Security.Writer.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON security_event BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Set(context.Background(), BoardScope(board), PolicyAgentsApproveReady, json.RawMessage("true"), alice); err == nil {
		t.Fatal("policy changed without a security event")
	}
	if got := mustGet(t, s, board, PolicyAgentsApproveReady); got != false {
		t.Errorf("policy = %v, want false", got)
	}
}

func TestSystemPolicyChangeHasNoAccount(t *testing.T) {
	s, st := openService(t)
	board := addBoard(t, st, "ABC")
	if err := s.Set(context.Background(), BoardScope(board), PolicyAgentsRaisePrio, json.RawMessage("true"), write.Meta{}); err != nil {
		t.Fatal(err)
	}
	events := securityEvents(t, st)
	if len(events) != 1 || events[0].AccountID != 0 || events[0].AccountName != "" || events[0].Interface != "system" {
		t.Errorf("events = %+v", events)
	}
}
