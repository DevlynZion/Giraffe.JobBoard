package tui

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/golden"
	"github.com/charmbracelet/x/exp/teatest/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type liveAPI struct {
	*fakeAPI
	opened chan *fakeStream
}

func (a liveAPI) Events(context.Context, string, string) (Stream, error) {
	stream := &fakeStream{wait: make(chan struct{}, 1)}
	a.opened <- stream
	return stream, nil
}

type inspected struct{ *model }

type inspectMsg chan string

func (i inspected) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if reply, ok := msg.(inspectMsg); ok {
		reply <- shown(i.model)
		return i, nil
	}
	_, cmd := i.model.Update(msg)
	return i, cmd
}

func snapshotBoard() *fakeAPI {
	api := withTicket("GJ-12")
	urgent := listed("GJ-7", "in_progress")
	urgent.Title, urgent.Priority, urgent.Epic, urgent.Labels = "Résumé 日本語 upload fails", "urgent", "GJ-E1", []string{"bug"}
	urgent.Holder = &client.Person{Name: "claude@upload", Kind: "agent"}
	urgent.PullRequests = []client.PullRequestStatus{{Number: 31, State: "open", Checks: "failure", SyncedAt: testNow.Add(-20 * time.Minute)}}
	blocked := listed("GJ-12", "backlog")
	blocked.Title, blocked.Priority, blocked.Blocked, blocked.Attention = "Fix login", "high", true, true
	blocked.Assignee = &client.Person{Name: "alice", Kind: "human"}
	api.tickets = []client.ListedTicket{blocked, listed("GJ-2", "ready"), listed("GJ-3", "ready"), urgent, listed("GJ-1", "done")}
	login := epic("GJ-E1", 1, 7, 12)
	login.Title = "Login revamp with a new and rather long title"
	api.epics = []client.EpicSummary{login, epic("GJ-E2", 2, 0, 0)}
	return api
}

func groupByEpic(t *testing.T, tm *teatest.TestModel) {
	t.Helper()
	tm.Send(press("g"))
	waitFor(t, tm, "No epic (3)")
}

func TestSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ascii  bool
		width  int
		during func(tm *teatest.TestModel, api liveAPI, stream *fakeStream)
	}{
		{"board", false, 120, nil},
		{"board_ascii_narrow", true, 60, nil},
		{"detail", false, 100, func(tm *teatest.TestModel, _ liveAPI, _ *fakeStream) {
			tm.Send(press("down"))
			tm.Send(press("enter"))
			waitFor(t, tm, "Changed the title")
		}},
		{"live_move", false, 120, func(tm *teatest.TestModel, api liveAPI, stream *fakeStream) {
			api.mu.Lock()
			api.tickets[1].Column = "review"
			api.mu.Unlock()
			stream.mu.Lock()
			stream.events = append(stream.events, client.BoardEvent{Name: client.EventChange, Entity: "ticket", Change: []byte(`{"id":"GJ-2","column":"review"}`)})
			stream.mu.Unlock()
			stream.wait <- struct{}{}
			waitFor(t, tm, "Review (1)")
		}},
		{"epics", false, 120, func(tm *teatest.TestModel, _ liveAPI, _ *fakeStream) { groupByEpic(t, tm) }},
		{"epics_ascii_narrow", true, 60, func(tm *teatest.TestModel, _ liveAPI, _ *fakeStream) { groupByEpic(t, tm) }},
		{"claim_refused", false, 80, func(tm *teatest.TestModel, api liveAPI, _ *fakeStream) {
			api.mu.Lock()
			api.fail["claim"] = refusal(contract.AlreadyClaimed, client.Details{Holder: "claude@feat-login", Since: testNow.Add(-2 * time.Minute)})
			api.mu.Unlock()
			tm.Send(press("right"))
			tm.Send(press("down"))
			tm.Send(press("]"))
			waitFor(t, tm, "2 min ago")
		}},
		{"prompt_ascii_narrow", true, 60, func(tm *teatest.TestModel, api liveAPI, _ *fakeStream) {
			api.mu.Lock()
			api.fail["comment"] = secret()
			api.mu.Unlock()
			tm.Send(press("down"))
			tm.Send(press("c"))
			tm.Send(tea.PasteMsg{Content: "ghp_x"})
			tm.Send(press("enter"))
			waitFor(t, tm, "Possible secret")
		}},
		{"disconnected", false, 80, func(tm *teatest.TestModel, _ liveAPI, stream *fakeStream) {
			stream.mu.Lock()
			stream.err = lost
			stream.mu.Unlock()
			stream.wait <- struct{}{}
			waitFor(t, tm, "Connection lost")
			tm.Send(press("?"))
			waitFor(t, tm, "previous group")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := liveAPI{snapshotBoard(), make(chan *fakeStream, 8)}
			m := testModel(t, api, tc.ascii)
			m.after = func(delay time.Duration, msg tea.Msg) tea.Cmd {
				if _, ok := msg.(flushMsg); !ok {
					return nil
				}
				return sendAfter(min(delay, time.Millisecond), msg)
			}
			tm := teatest.NewTestModel(t, inspected{m}, teatest.WithInitialTermSize(tc.width, 22))
			waitFor(t, tm, "In Progress (1)")
			if tc.during != nil {
				tc.during(tm, api, <-api.opened)
			}
			screen := inspect(tm)
			if err := tm.Quit(); err != nil {
				t.Fatal(err)
			}
			tm.WaitFinished(t, teatest.WithFinalTimeout(10*time.Second))
			m.stopLive()
			golden.RequireEqual(t, screen)
		})
	}
}

func inspect(tm *teatest.TestModel) string {
	reply := make(inspectMsg, 1)
	tm.Send(reply)
	return <-reply
}

func waitFor(t *testing.T, tm *teatest.TestModel, text string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(inspect(tm), text) {
		if time.Now().After(deadline) {
			t.Fatalf("the screen never showed %q:\n%s", text, inspect(tm))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunShowsTheBoardUntilItIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	api := liveAPI{oneInEach(), make(chan *fakeStream, 8)}
	go func() {
		<-api.opened
		cancel()
	}()
	if err := run(ctx, Options{API: api}, tea.WithInput(nil), tea.WithOutput(io.Discard)); err != nil {
		t.Errorf("Run after a cancel = %v, want no error", err)
	}
	if !strings.Contains(shown(testModel(t, oneInEach(), false)), "GJ Giraffe  Home  connecting, read-only") {
		t.Error("the header lacks the board, the instance or the state")
	}
}
