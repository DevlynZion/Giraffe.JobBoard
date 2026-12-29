package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

type adminUser struct {
	*testCLI
	dir string
	web *webUser
}

func signInToAnInstance(t *testing.T) *adminUser {
	t.Helper()
	dir, port := startInstance(t)
	address := fmt.Sprintf("http://localhost:%d", port)
	bootstrap, _, err := instance.ReadBootstrapCode(dir)
	if err != nil {
		t.Fatal(err)
	}
	web := &webUser{t: t, address: address}
	web.join(port, bootstrap, "alice")
	c := newTestCLI(t)
	c.terminal = true
	if code, _, stderr := c.run("connect", address, "--yes"); code != 0 {
		t.Fatalf("connect: %d, %q", code, stderr)
	}
	a, run := c.app("login")
	a.openBrowser = func(link string) error {
		var decided any
		web.post("/cli-signins/"+link[strings.LastIndex(link, "/")+1:]+"/approve", map[string]string{}, &decided)
		return nil
	}
	if code, _, stderr := run(); code != 0 {
		t.Fatalf("login: %d, %q", code, stderr)
	}
	return &adminUser{testCLI: c, dir: dir, web: web}
}

func (u *adminUser) do(want string, args ...string) string {
	u.t.Helper()
	a, run := u.app(args...)
	a.openBrowser = func(link string) error {
		var decided any
		u.web.post("/step-ups/"+link[strings.LastIndex(link, "/")+1:]+"/approve", map[string]string{}, &decided)
		return nil
	}
	code, stdout, stderr := run()
	if code != 0 || !strings.Contains(stdout, want) {
		u.t.Fatalf("%v = %d, %q, %q\nwant %q", args, code, stdout, stderr, want)
	}
	return stdout
}

func TestAdministrationOfARealInstance(t *testing.T) {
	u := signInToAnInstance(t)
	u.do("Created board GJ\nas alice\n", "board", "create", "gj", "--name", "Giraffe")
	u.do("Changed board GJ\n", "board", "edit", "gj", "--name", "Giraffe Board", "--default-branch", "dev")
	u.do("GJ Giraffe Board\ndefault branch: dev\n", "board", "show", "gj")
	u.do("Created board AB\n", "board", "create", "AB", "--name", "Other")
	u.do("Changed board AB, now ABC\n", "board", "edit", "ab", "--key", "abc")
	u.do("Archived board ABC\n", "board", "archive", "abc")
	u.do("archived: ", "board", "show", "abc")
	if stdout := u.do("│ Giraffe Board\n", "board", "list"); strings.Contains(stdout, "ABC") {
		t.Errorf("the archived board is among the active ones: %q", stdout)
	}
	if stdout := u.do("│ Other\n", "board", "list", "--archived"); strings.Contains(stdout, "GJ") {
		t.Errorf("the active board is among the archived ones: %q", stdout)
	}
	u.do("Restored board ABC\n", "board", "restore", "abc")
	u.do("Deleted board ABC\n", "board", "delete", "abc")

	u.do("Set auto_close_after_ms to 12h for the whole instance\n", "settings", "set", "auto_close_after_ms", "12h")
	u.do("Set auto_close_after_ms to 7d for board GJ\n", "settings", "set", "auto_close_after_ms", "7d", "--board", "gj")
	u.do("Set review_model to mixed for board GJ\n", "settings", "set", "review_model", "mixed", "--board", "gj")
	u.do("Set agent_idle_disable to false for the whole instance\n", "settings", "set", "agent_idle_disable", "false")
	u.do("auto_close_after_ms  7d  board\n", "settings", "get", "auto_close_after_ms", "--board", "gj")
	u.do("Removed auto_close_after_ms from board GJ; now 12h (instance)\n", "settings", "unset", "auto_close_after_ms", "--board", "gj")
	u.do("\nbackup_schedule ", "settings", "get")

	u.do("Added AI product aider\n", "catalogue", "add", "aider", "--name", "Aider", "--detect-env", "AIDER")
	u.do("Added AI model one of aider\n", "catalogue", "add", "aider", "one", "--name", "One")
	u.do("Changed AI product aider\n", "catalogue", "edit", "aider", "--detect-env", "")
	u.do("Changed AI model one of aider\n", "catalogue", "edit", "aider", "one", "--name", "Uno")
	if stdout := u.do("", "catalogue", "list"); !strings.Contains(stdout, " Aider\n") || !strings.Contains(stdout, " Uno\n") || !strings.Contains(stdout, "claude ") {
		t.Errorf("catalogue = %q", stdout)
	}
	u.do("Retired AI model one of aider\n", "catalogue", "retire", "aider", "one")
	u.do("Retired AI product aider\n", "catalogue", "retire", "aider")

	u.do("Created GJ-1", "ticket", "create", "--title", "One", "--board", "gj", "--description-file", u.file("one.md", "secret words"))
	const pull = "https://github.com/o/r/pull/12"
	u.do("Added pr link 1 to gj-1\n", "pr", "add", "gj-1", pull)
	if code, _, stderr := u.run("pr", "wait", "gj-1"); code != 28 || stderr != "error: GitHub unavailable: the GitHub gateway of this instance is off; ask GitHub directly, at most once every 60 seconds\n"+fallbackLine {
		t.Errorf("waiting without a gateway = %d, %q", code, stderr)
	}
	for _, args := range [][]string{{"pr", "sync", "gj-1"}, {"github", "link", "o/r", "--board", "gj"}, {"github", "unlink", "--board", "gj"}, {"github", "import-issues", "--board", "gj"}} {
		if code, _, stderr := u.run(args...); code != 5 || !strings.HasPrefix(stderr, "error: conflict: ") {
			t.Errorf("%v = %d, %q", args, code, stderr)
		}
	}
	u.do("", "epic", "create", "--title", "Epic", "--board", "gj", "--description-file", u.file("epic.md", "more words"))
	commented := u.do("", "comment", "gj-1", "-m", "private", "--json")
	var comment struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(commented), &comment); err != nil {
		t.Fatal(err)
	}
	u.do(fmt.Sprintf("Redacted comment %d of GJ-1\n", comment.Data.ID), "redact", fmt.Sprint(comment.Data.ID), "--reason", "private")
	redacted := u.do(`"tombstone":"redacted by alice, reason: private"`, "redact", "gj-1", "--description", "--reason", "private", "--json")
	if strings.Contains(redacted, "secret words") {
		t.Errorf("the answer quotes the content: %q", redacted)
	}
	u.do("Redacted a description of GJ-E1\n", "redact", "gj-e1", "--description", "--reason", "private")
	var entry int64
	st, err := store.Open(context.Background(), u.dir, store.Options{ExistingOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	err = st.Task.Reader.QueryRow(`SELECT MIN(id) FROM activity WHERE redacted_at IS NULL AND ticket_id IS NOT NULL`).Scan(&entry)
	_ = st.Close()
	if err != nil {
		t.Fatal(err)
	}
	u.do(fmt.Sprintf("Redacted history entry %d of GJ-1\n", entry), "redact", fmt.Sprint(entry), "--activity", "--reason", "private")

	choice := []string{"--all", "--board", "gj"}
	u.do("Nothing to clear out on board GJ\n", append([]string{"clearout", "run"}, choice...)...)
	u.do("Closed GJ-1", "ticket", "close", "gj-1")
	u.do("Nothing to clear out on board GJ, closed before ", "clearout", "preview", "--older-than", "6m", "--board", "gj")
	u.do("Clear out 1 closed ticket on board GJ, whenever they were closed\noldest closed ", append([]string{"clearout", "preview"}, choice...)...)
	u.do("Cleared out 1 ticket of board GJ as clear-out 1\nFor 7d of running time, ", append([]string{"clearout", "run"}, choice...)...)
	u.do("Undid clear-out 1: brought back 1 ticket of board GJ\n", "clearout", "undo", "1")
	u.do("Cleared out 1 ticket of board GJ as clear-out 2\n", "clearout", "run", "--before", "2100-01-01", "--board", "gj")
	if code, _, stderr := u.run("board", "delete", "gj"); code != 5 {
		t.Errorf("deleting a board with tickets = %d, %q", code, stderr)
	}

	u.do("board GJ  │ {\"clearout\":2,", "security-log", "--event", "clearout", "--board", "gj", "--account", "alice", "--since", "2026-01-01")
	if first := u.do("More events: next cursor ", "security-log", "--limit", "1"); strings.Count(first, "\n") != 3 {
		t.Errorf("one event = %q", first)
	}
}
