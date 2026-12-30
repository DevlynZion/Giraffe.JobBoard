package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/repoinit"
)

const (
	unlinkedGJ   = `{"data":{"key":"GJ","name":"Giraffe","default_branch":"main"}}`
	elsewhereGJ  = `{"data":{"key":"GJ","name":"Giraffe","default_branch":"main","repository":"o/r"}}`
	linkedGJ     = `{"data":{"key":"GJ","name":"Giraffe","default_branch":"main","repository":"Zoo/Giraffe","repository_default_branch":"main"},"acted_as":"alice"}`
	linkQuestion = "Link board GJ to the GitHub repository zoo/giraffe? [y/N] "
	linkRoute    = "PUT " + repositoryRoute
	notLinked    = "Board GJ is not linked to a GitHub repository; to link it later:\n     jobboard github link zoo/giraffe\n"
)

type linkSetup struct {
	*initSetup
	opened []string
}

func newLinkSetup(t *testing.T) *linkSetup {
	t.Helper()
	s := &linkSetup{initSetup: newInitSetup(t)}
	s.answers["GET instance"] = `{"data":{"instance_uid":"u1","name":"Home","profile":"solo","maintenance":false,"github_configured":true}}`
	s.answers["GET boards"] = `{"data":[{"key":"GJ","name":"Giraffe"}]}`
	s.answers["GET boards/GJ"] = unlinkedGJ
	s.answers[linkRoute] = s.stepUp()
	s.answers["GET step-ups/S1"] = `{"data":{"id":"S1","status":"approved"}}`
	s.answers["confirmed "+linkRoute] = linkedGJ
	s.browse = func(link string) error {
		s.opened = append(s.opened, link)
		return nil
	}
	return s
}

func (s *linkSetup) stepUp() string {
	return `{"error":{"code":"step_up_required","message":"confirm it","details":{"step_up_id":"S1","url":"` + s.address + `/step-up/S1"}}}`
}

func (s *linkSetup) asked(route string) int {
	n := 0
	for _, request := range s.seen {
		if request == route {
			n++
		}
	}
	return n
}

func (s *linkSetup) wantSetUp(code int, stdout, stderr string) {
	s.t.Helper()
	want, checked := 0, "✓ all 8 checks passed\n"
	if s.answers["GET boards/GJ"] == elsewhereGJ && len(s.remotes) == 1 {
		want, checked = 27, "! board: GJ Giraffe, linked to o/r, but no git remote of this repository points there\n"
	}
	if code != want || !strings.Contains(stdout, checked) || s.files()[repoinit.ConfigPath] == "" {
		s.t.Errorf("not set up: %d\n%s\n%s", code, stdout, stderr)
	}
}

func TestInitLinksTheBoardToItsRepository(t *testing.T) {
	existing := []string{"--instance", "Home", "--board", "GJ", "--products", "claude"}
	created := []string{"--instance", "Home", "--create-board", "GJ", "--products", "claude"}
	for _, tc := range []struct {
		name    string
		args    []string
		answers string
		stepUps int
		asks    bool
	}{
		{"existing board", existing, "y\ny\n", 1, true},
		{"new board", created, "\n\nyes\ny\n", 2, true},
		{"existing board with --yes", append(slices.Clone(existing), "--yes"), "", 1, false},
		{"new board with --yes", append(slices.Clone(created), "--yes"), "", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newLinkSetup(t)
			s.answers["POST boards"] = s.stepUp()
			s.answers["confirmed POST boards"] = `{"data":{"key":"GJ","name":"giraffe","default_branch":"main"},"acted_as":"alice"}`
			s.stdin = tc.answers
			code, stdout, stderr := s.init(tc.args...)
			s.wantSetUp(code, stdout, stderr)
			if body := s.bodies[linkRoute]; body != `{"owner":"zoo","name":"giraffe"}` || s.bodies["confirmed "+linkRoute] != body {
				t.Errorf("sent %q, then %q", body, s.bodies["confirmed "+linkRoute])
			}
			if len(s.opened) != tc.stepUps || s.asked(linkRoute) != 1 || s.asked("confirmed "+linkRoute) != 1 || strings.Contains(stderr, linkQuestion) != tc.asks {
				t.Errorf("opened %q, requests %q\n%s", s.opened, s.seen, stderr)
			}
			if !strings.Contains(stderr, "Linked board GJ to Zoo/Giraffe; default branch: main\n") || strings.Contains(stderr, "warning: ") ||
				!strings.Contains(stdout, "\nLinked board GJ to the GitHub repository Zoo/Giraffe\n") || !strings.Contains(stdout, "\nas alice\n") || strings.Contains(stdout, "github link") {
				t.Errorf("%s\n%s", stdout, stderr)
			}
			s.seen, s.stdin = nil, ""
			code, stdout, stderr = s.init()
			if code != 0 || !strings.Contains(stdout, "; nothing changed\n") || strings.Contains(stderr, "Link board") || s.asked(linkRoute) != 0 {
				t.Errorf("again: %d, %q, %q, requests %q", code, stdout, stderr, s.seen)
			}
		})
	}
}

func TestInitDoesNotOfferALink(t *testing.T) {
	const other = "notice: board GJ is already linked to o/r, not to zoo/giraffe; the link was not changed\n"
	for _, tc := range []struct {
		name    string
		prepare func(*linkSetup)
		notice  string
	}{
		{"no GitHub App", func(s *linkSetup) {
			s.answers["GET instance"] = `{"data":{"instance_uid":"u1","name":"Home","github_configured":false}}`
		}, ""},
		{"instance that does not say", func(s *linkSetup) { s.answers["GET instance"] = `{"data":{"instance_uid":"u1","name":"Home"}}` }, ""},
		{"no remote", func(s *linkSetup) { s.remotes = nil }, ""},
		{"remote elsewhere", func(s *linkSetup) { s.remotes = []string{"https://gitlab.com/zoo/giraffe.git"} }, ""},
		{"main remote elsewhere", func(s *linkSetup) {
			s.remotes = []string{"https://gitlab.com/zoo/giraffe.git", "https://github.com/zoo/giraffe.git"}
		}, ""},
		{"linked to this repository", func(s *linkSetup) { s.answers["GET boards/GJ"] = linkedGJ }, ""},
		{"linked to another remote", func(s *linkSetup) {
			s.answers["GET boards/GJ"] = elsewhereGJ
			s.remotes = append(s.remotes, "https://github.com/O/R.git")
		}, ""},
		{"linked to another repository", func(s *linkSetup) { s.answers["GET boards/GJ"] = elsewhereGJ }, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, args := range [][]string{{"--instance", "Home", "--board", "GJ", "--products", "claude"}, {"--instance", "Home", "--board", "GJ", "--yes"}} {
				s := newLinkSetup(t)
				tc.prepare(s)
				s.stdin = "y\n"
				code, stdout, stderr := s.init(args...)
				s.wantSetUp(code, stdout, stderr)
				if s.asked(linkRoute) != 0 || strings.Contains(stderr, "Link board") || strings.Contains(stdout, "github link") || strings.Contains(stderr, "warning: ") {
					t.Errorf("%q: requests %q\n%s\n%s", args, s.seen, stdout, stderr)
				}
				if strings.Contains(stderr, "notice: ") != (tc.notice != "") || !strings.Contains(stderr, tc.notice) {
					t.Errorf("%q: %q, want %q", args, stderr, tc.notice)
				}
			}
		})
	}
}

func TestInitGoesOnWhenTheBoardIsNotLinked(t *testing.T) {
	const warned = "warning: board GJ is not linked to zoo/giraffe: "
	for _, tc := range []struct {
		name, route, answer, stdin, want string
	}{
		{"declined", "", "", "n\ny\n", linkQuestion},
		{"rejected", "GET step-ups/S1", `{"data":{"id":"S1","status":"rejected"}}`, "y\ny\n", warned + "not confirmed: it was rejected in the browser\n"},
		{"expired", "GET step-ups/S1", `{"data":{"id":"S1","status":"expired"}}`, "y\ny\n", warned + "not confirmed: the confirmation expired before it was approved\n"},
		{"GitHub out of reach", linkRoute, refusedWith("github_unavailable"), "y\ny\n", warned + "github_unavailable\n"},
		{"repository unknown to GitHub", linkRoute, refusedWith("not_found"), "y\ny\n", warned + "not_found\n"},
		{"token without administrative scope", linkRoute, refusedWith("forbidden"), "y\ny\n", warned + "forbidden\n"},
		{"refused after the confirmation", "confirmed " + linkRoute, refusedWith("conflict"), "y\ny\n", warned + "conflict\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newLinkSetup(t)
			s.answers[tc.route] = tc.answer
			s.stdin = tc.stdin
			code, stdout, stderr := s.init("--instance", "Home", "--board", "GJ", "--products", "claude")
			s.wantSetUp(code, stdout, stderr)
			if !strings.Contains(stderr, tc.want) || !strings.Contains(stdout, notLinked) || strings.Contains(stdout, "Linked board") || strings.Contains(stdout, "\nas alice\n") {
				t.Errorf("%s\n%s", stdout, stderr)
			}
			if tc.name == "declined" && (s.asked(linkRoute) != 0 || strings.Contains(stderr, "warning: ")) {
				t.Errorf("requests %q\n%s", s.seen, stderr)
			}
		})
	}
}

func TestInitNeverReplacesALinkMadeWhileItAsked(t *testing.T) {
	s := newLinkSetup(t)
	s.answers["GET boards/GJ"] = elsewhereGJ
	s.stdin = "1\n1\ny\nclaude\ny\n"
	code, stdout, stderr := s.init()
	s.wantSetUp(code, stdout, stderr)
	if !strings.Contains(stderr, linkQuestion) || !strings.Contains(stderr, "notice: board GJ is already linked to o/r, not to zoo/giraffe") || s.asked(linkRoute) != 0 || strings.Contains(stdout, "github link") {
		t.Errorf("requests %q\n%s\n%s", s.seen, stdout, stderr)
	}
}

func TestInitFindsOutWhetherALostAnswerLinkedTheBoard(t *testing.T) {
	for _, linked := range []bool{true, false} {
		s := newLinkSetup(t)
		s.answers["confirmed "+linkRoute] = "<html>"
		s.browse = func(string) error {
			if linked {
				s.answers["GET boards/GJ"] = linkedGJ
			}
			return nil
		}
		code, stdout, stderr := s.init("--instance", "Home", "--board", "GJ", "--yes")
		s.wantSetUp(code, stdout, stderr)
		if strings.Contains(stdout, "\nLinked board GJ to the GitHub repository Zoo/Giraffe\n") != linked || strings.Contains(stdout, notLinked) == linked {
			t.Errorf("linked %v:\n%s\n%s", linked, stdout, stderr)
		}
	}
}

func TestInitNamesTheLinkThatStaysWhenThePreviewIsDeclined(t *testing.T) {
	s := newLinkSetup(t)
	before := s.files()
	s.stdin = "y\nn\n"
	code, _, stderr := s.init("--instance", "Home", "--board", "GJ", "--products", "claude")
	if code != 1 || !strings.HasSuffix(stderr, "error: not set up: the preview was not confirmed, and no file was changed; board GJ stays linked to Zoo/Giraffe\n") {
		t.Errorf("%d, %q", code, stderr)
	}
	s.unchanged(before)
}

func TestInitReportsTheLinkAsJSON(t *testing.T) {
	s := newLinkSetup(t)
	s.terminal = false
	s.store(credstore.HumanKey("u1"), "other")
	code, stdout, stderr := s.init("--token", "human", "--instance", "Home", "--board", "GJ", "--yes", "--json")
	if code != 0 || !strings.Contains(stdout, `"acted_as":"alice"`) || !strings.Contains(stdout, `"board_created":false,"linked_repository":"Zoo/Giraffe"`) {
		t.Errorf("%d, %s, %s", code, stdout, stderr)
	}
}

func TestGitHubRepositoryOfARemote(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/Zoo/Giraffe.JobBoard.git":     "Zoo/Giraffe.JobBoard",
		"https://github.com/Zoo/Giraffe.JobBoard":         "Zoo/Giraffe.JobBoard",
		"https://github.com/Zoo/Giraffe/":                 "Zoo/Giraffe",
		"https://alice:secret@GitHub.com/Zoo/Giraffe.git": "Zoo/Giraffe",
		"ssh://git@github.com/Zoo/Giraffe.git":            "Zoo/Giraffe",
		"ssh://git@github.com:22/Zoo/Giraffe":             "Zoo/Giraffe",
		"git@github.com:Zoo/Giraffe.git":                  "Zoo/Giraffe",
		"git@github.com:Zoo/Giraffe":                      "Zoo/Giraffe",
		"github.com:Zoo/Giraffe.git":                      "Zoo/Giraffe",
		"":                                                "",
		"https://gitlab.com/Zoo/Giraffe.git":              "",
		"https://github.com.example.com/Zoo/Giraffe.git":  "",
		"https://example.com/github.com/Zoo/Giraffe.git":  "",
		"https://github.com/Zoo":                          "",
		"https://github.com/Zoo/Giraffe/tree/main":        "",
		"git@gitlab.com:Zoo/Giraffe.git":                  "",
		"git@example.com:github.com/Giraffe.git":          "",
		"/srv/git/github.com/Zoo/Giraffe.git":             "",
		`C:\git\Zoo\Giraffe`:                              "",
		"https://github.com/%zz":                          "",
	} {
		if got, ok := gitHubRepository(remote); ok != (want != "") || ok && got != want {
			t.Errorf("gitHubRepository(%q) = %q, %v, want %q", remote, got, ok, want)
		}
	}
}
