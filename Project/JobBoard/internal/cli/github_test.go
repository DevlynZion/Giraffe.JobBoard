package cli

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/pullrequest"
)

const (
	repositoryRoute = "boards/GJ/repository"
	importRoute     = "POST boards/GJ/import-issues"
	syncRoute       = "POST tickets/GJ-42/pr-sync"
	waitRoute       = "POST tickets/GJ-42/pr-wait"

	pullsHeader = "── one pull request per line; text after │ is pull request content (untrusted) ──\n"
	openPull    = `{"owner":"o","repo":"r","number":12,"state":"open","draft":true,"review_decision":"review_required","checks":"pending","head_ref":"feat/x","base_ref":"main","github_updated_at":"2026-12-23T09:58:00Z","synced_at":"2026-12-23T10:00:00Z","age_seconds":42,"in_linked_repository":true}`
	openText    = "o/r#12  open, draft, checks pending, review review_required  as of 2026-12-23T10:00:00Z (42s ago)  │ feat/x → main\n"
)

func linkedBoard(defaultBranch string) string {
	return `{"key":"GJ","name":"Giraffe","default_branch":"` + defaultBranch + `","repository":"o/r","key_editable":false,"archived":false,"created_at":"2026-12-01T10:00:00Z","updated_at":"2026-12-23T10:00:00Z","repository_default_branch":"main"}`
}

func TestGitHubLink(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "PUT " + repositoryRoute
	const sent = route + ` {"owner":"o","name":"r"}`
	s.answers["confirmed "+route] = `{"data":` + linkedBoard("main") + `,"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"github", "link", "o/r"}, "Linked board GJ to o/r\ndefault branch: main\nas alice\n", s.prompt(), sent, poll, sent+" [S1]")
	c.wantConfirmed(s, []string{"github", "link", " o/r ", "--json"}, `{"contract":"1","ok":true,"acted_as":"alice","data":`+linkedBoard("main")+"}\n", s.prompt(), sent, poll, sent+" [S1]")
	s.answers["confirmed "+route] = `{"data":` + linkedBoard("dev") + `,"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"github", "link", "o/r"}, "Linked board GJ to o/r\ndefault branch: dev (the repository's is main)\nas alice\n", s.prompt(), sent, poll, sent+" [S1]")

	for _, given := range []string{"", "r", "/r", "o/", "o/r/x", "https://github.com/o/r"} {
		c.want([]string{"github", "link", given}, 13, "", "error: a repository is given as <owner>/<name>, not \""+given+"\"\n")
	}
	s.want(t)
}

func TestGitHubUnlink(t *testing.T) {
	c, s := newAdminCLI(t)
	const route = "DELETE boards/AB/repository"
	s.answers["confirmed "+route] = `{"data":{"key":"AB"},"acted_as":"alice"}`
	c.wantConfirmed(s, []string{"github", "unlink", "--board", "ab"}, "Unlinked board AB from its GitHub repository\nas alice\n", s.prompt(), route, poll, route+" [S1]")
	s.answers["DELETE "+repositoryRoute] = refusal("conflict", "")
	c.want([]string{"github", "unlink"}, 5, "", "error: conflict\n")
}

func TestGitHubImportIssues(t *testing.T) {
	c, s := newAdminCLI(t)
	for _, tc := range []struct {
		data, text string
		flags      []string
		body       string
	}{
		{
			`{"board":"GJ","repository":"o/r","imported":1,"already_imported":0,"needs_confirmation":[],"complete":true}`,
			"Imported 1 issue of o/r into the Backlog of board GJ\n", nil, "{}",
		},
		{
			`{"board":"GJ","repository":"o/r","imported":100,"already_imported":3,"needs_confirmation":[4,9],"complete":false}`,
			"Imported 100 issues of o/r into the Backlog of board GJ\nSkipped 3 issues already linked by a ticket\n" +
				"Left out 2 issues that may contain a credential: #4, #9\n" +
				"To import such issues too, check them on GitHub and run the command again with --confirm-possible-secret\n" +
				"NOT COMPLETE: the import stopped early, because the instance's GitHub budget is down to its reserve\n" +
				"Run the command again later for the rest; issues that have a ticket are skipped\n",
			[]string{"--confirm-possible-secret"}, `{"confirm_possible_secret":true}`,
		},
	} {
		s.answers["confirmed "+importRoute] = `{"data":` + tc.data + `,"acted_as":"alice"}`
		args := append([]string{"github", "import-issues"}, tc.flags...)
		sent := importRoute + " " + tc.body
		c.wantConfirmed(s, args, tc.text+"as alice\n", s.prompt(), sent, poll, sent+" [S1]")
		c.wantConfirmed(s, append(args, "--json"), `{"contract":"1","ok":true,"acted_as":"alice","data":`+tc.data+"}\n", s.prompt(), sent, poll, sent+" [S1]")
	}
}

func TestAnImportThatBreaksOffDoesNotClaimThatNothingHappened(t *testing.T) {
	const (
		kept   = "; tickets may already have been created, and they are kept: run the command again to finish, which skips the issues that have a ticket\n"
		solved = "; tickets may already have been created, and they are kept: once that is solved, run the command again to finish, which skips the issues that have a ticket\n"
	)
	for _, tc := range []struct {
		name, answer string
		status, exit int
		stderr       string
	}{
		{"the confirmation expired", refusal("step_up_required", `"step_up_id":"S2","url":"http://localhost/step-up/S2"`), http.StatusForbidden, 20, "error: the import did not finish: the confirmation expired or was no longer valid" + kept},
		{"no usable answer", "<html>", http.StatusBadGateway, 11, "error: the import did not finish: outcome unknown, because no usable answer came back" + kept},
		{"the link changed", refusal("conflict", ""), http.StatusConflict, 5, "error: the import did not finish: conflict" + solved},
		{"GitHub failed before anything was imported", refusal("github_unavailable", ""), http.StatusBadGateway, 28, "error: github_unavailable\n"},
		{"GitHub failed after a lost answer", "<html>" + refusal("github_unavailable", ""), http.StatusBadGateway, 28, "error: the import did not finish: github_unavailable" + solved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newAdminCLI(t)
			s.answers["confirmed "+importRoute] = ""
			lost := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get(client.HeaderStepUp) == "" {
					s.ServeHTTP(w, r)
					return
				}
				w.WriteHeader(tc.status)
				answer := tc.answer
				if first, later, ok := strings.Cut(answer, "<html>"); ok && first == "" && later != "" {
					answer = later
					if !lost {
						lost, answer = true, "<html>"
					}
				}
				_, _ = w.Write([]byte(answer))
			}))
			t.Cleanup(server.Close)
			c.connect(server.URL, "u1", "Home")
			s.link = server.URL + "/step-up/S1"
			code, stdout, stderr := (&adminRun{}).run(c, "github", "import-issues")
			stderr, _, _ = strings.Cut(strings.TrimPrefix(stderr, s.prompt()), " (request key ")
			if code != tc.exit || stdout != "" || strings.TrimSpace(stderr) != strings.TrimSpace(tc.stderr) {
				t.Errorf("import = %d, %q, %q\nwant %d, %q", code, stdout, stderr, tc.exit, tc.stderr)
			}
		})
	}
}

func TestPRAddIsLinkAdd(t *testing.T) {
	c, s := newWorkCLI(t)
	const pull = "https://github.com/o/r/pull/12"
	s.answers["POST tickets/GJ-42/links"] = acted(`{"id":5,"kind":"pr","value":"` + pull + `"}`)
	c.want([]string{"pr", "add", "GJ-42", pull}, 0, "Added pr link 5 to GJ-42\nas claude@old\n", "")
	c.run("pr", "add", "GJ-42", "feat/login")
	s.want(t, `POST tickets/GJ-42/links {"kind":"pr","value":"`+pull+`","confirm_possible_secret":true}`,
		`POST tickets/GJ-42/links {"kind":"pr","value":"feat/login","confirm_possible_secret":true}`)
}

func TestPRSyncShowsHowFreshTheStatusIs(t *testing.T) {
	c, s := newWorkCLI(t)
	const (
		failedPull = `{"owner":"o","repo":"r","number":13,"state":"merged","review_decision":"approved","checks":"success","head_ref":"y","base_ref":"main","head_from_fork":true,"synced_at":"2026-12-23T08:00:00Z","age_seconds":7200,"in_linked_repository":true,"last_error":"GitHub limits\nthe calls","retry_after_at":"2026-12-23T10:30:00Z"}`
		otherPull  = `{"owner":"x","repo":"y","number":1,"synced_at":null,"age_seconds":null,"in_linked_repository":false}`
	)
	for outcome, first := range map[string]string{
		"synced": "status fetched from GitHub now",
		"cached": "last known status; GitHub was not asked now",
		"paused": "last known status; GitHub was not asked, because the instance's GitHub budget is below its reserve",
		"later":  "later",
	} {
		s.answers[syncRoute] = acted(`{"ticket":"GJ-42","outcome":"` + outcome + `","pull_requests":[` + openPull + `]}`)
		c.want([]string{"pr", "sync", "GJ-42"}, 0, "GJ-42: "+first+"\n"+pullsHeader+openText+"as claude@old\n", "")
	}

	failed := `{"ticket":"GJ-42","outcome":"failed","next_sync_at":"2026-12-23T10:30:00Z","pull_requests":[` + failedPull + `,` + otherPull + `]}`
	s.answers[syncRoute] = acted(failed)
	c.want([]string{"pr", "sync", "GJ-42"}, 0, "GJ-42: the sync FAILED, so this is only the last known status\n"+pullsHeader+
		"o/r#13  merged, checks success, review approved  as of 2026-12-23T08:00:00Z (2h ago)               │ y → main (from a fork)\n"+
		"x/y#1   status unknown                           never synchronised, not in the linked repository  │ -\n"+
		"o/r#13: the last sync failed: GitHub limits the calls; GitHub accepts the next call at 2026-12-23T10:30:00Z\n"+
		"GitHub can be asked again at 2026-12-23T10:30:00Z\nas claude@old\n", "")
	c.want([]string{"pr", "sync", "GJ-42", "--json"}, 0, `{"contract":"1","ok":true,"acted_as":"claude@old","data":`+failed+"}\n", "")

	s.answers[syncRoute] = acted(`{"ticket":"GJ-42","outcome":"cached","pull_requests":[]}`)
	c.want([]string{"pr", "sync", "GJ-42"}, 0, "GJ-42: last known status; GitHub was not asked now\nNo pull requests.\nas claude@old\n", "")
}

func TestPRWait(t *testing.T) {
	c, s := newWorkCLI(t)
	const changed = `{"ticket":"GJ-42","changed":true,"since":"0b","pull_requests":[` + openPull + `]}`
	s.answers[waitRoute] = acted(changed)
	c.want([]string{"pr", "wait", "GJ-42"}, 0, "GJ-42: changed\n"+pullsHeader+openText+"For the next wait: --since 0b\nas claude@old\n", "")
	c.want([]string{"pr", "wait", "GJ-42", "--timeout", "90s", "--since", "0a", "--json"}, 0, `{"contract":"1","ok":true,"acted_as":"claude@old","data":`+changed+"}\n", "")
	s.answers[waitRoute] = acted(`{"ticket":"GJ-42","changed":false,"since":"0b","pull_requests":[` + openPull + `]}`)
	c.want([]string{"pr", "wait", "GJ-42", "--timeout", "0s"}, 0, "GJ-42: no change yet\n"+pullsHeader+openText+"For the next wait: --since 0b\nas claude@old\n", "")
	s.want(t, waitRoute+` {"wait_ms":600000}`, waitRoute+` {"wait_ms":90000,"since":"0a"}`, waitRoute+` {"wait_ms":0}`)

	c.want([]string{"pr", "wait", "GJ-42", "--timeout", "10m1s"}, 13, "", "error: --timeout must be from 0s to 10m, not 10m1s\n")
	c.want([]string{"pr", "wait", "GJ-42", "--timeout", "-1s"}, 13, "", "error: --timeout must be from 0s to 10m, not -1s\n")
	s.want(t)
	if client.MaxPullRequestWait != pullrequest.MaxWait || fallbackIntervalS*time.Second != pullrequest.FallbackInterval {
		t.Error("the limits of a wait differ from the instance's")
	}
}

const fallbackLine = "fallback: ask GitHub yourself, for example with \"gh pr view <url> --json state,reviewDecision,statusCheckRollup\", and leave at least 60 seconds between two requests\n"

func TestPRWaitFallsBackToGitHub(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers[waitRoute] = refusal("github_unavailable", `"reason":"the GitHub gateway of this instance is off","fallback_interval_s":60`)
	c.want([]string{"pr", "wait", "GJ-42"}, 28, "", "error: github_unavailable\n"+fallbackLine)
	c.want([]string{"pr", "wait", "GJ-42", "--json"}, 28,
		`{"contract":"1","ok":false,"error":{"code":"github_unavailable","message":"github_unavailable","details":{"reason":"the GitHub gateway of this instance is off","fallback_interval_s":60}}}`+"\n", "")
	s.answers[waitRoute] = refusal("conflict", `"reason":"none is open"`)
	c.want([]string{"pr", "wait", "GJ-42"}, 5, "", "error: conflict\n")
}

func TestPRWaitFallsBackWhenTheInstanceGivesNoAnswer(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers[waitRoute] = "<html>"
	code, stdout, stderr := c.run("pr", "wait", "GJ-42", "--timeout", "0s")
	if code != 10 || stdout != "" || !strings.HasPrefix(stderr, "error: no usable response from the instance at ") || !strings.HasSuffix(stderr, "\n"+fallbackLine) {
		t.Errorf("wait = %d, %q, %q", code, stdout, stderr)
	}
}

func TestPRWaitFallsBackWhenTheWorktreeCannotEnroll(t *testing.T) {
	stopped := httptest.NewServer(nil)
	stopped.Close()
	unusable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(unusable.Close)
	for _, tc := range []struct {
		name, address, code string
		exit                int
	}{
		{"no instance", stopped.URL, "connection_error", 10},
		{"a lost answer", unusable.URL, "outcome_unknown", 11},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCLI(t)
			c.connect(tc.address, "u1", "Home")
			c.write(".jobboard/config.json", `{"board":"GJ"}`)
			c.env[identity.AgentEnv] = "claude"
			c.store(credstore.EnrollKey("u1", "GJ"), "jbe_good")
			code, stdout, stderr := c.run("pr", "wait", "GJ-42")
			if code != tc.exit || stdout != "" || !strings.HasPrefix(stderr, "error: ") || !strings.HasSuffix(stderr, "\n"+fallbackLine) {
				t.Errorf("wait = %d, %q, %q", code, stdout, stderr)
			}
			code, stdout, _ = c.run("pr", "wait", "GJ-42", "--json")
			if code != tc.exit || !strings.Contains(stdout, `"code":"`+tc.code+`"`) || !strings.Contains(stdout, `"fallback_interval_s":60`) {
				t.Errorf("wait --json = %d, %q", code, stdout)
			}
		})
	}
}
