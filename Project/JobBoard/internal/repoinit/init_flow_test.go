package repoinit

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

type fakeHost struct {
	repo     testRepo
	steps    []string
	instance client.Instance
	products []string
	limits   *client.EnrollmentLimits
	fail     map[string]error
	preview  string
	found    []string
}

func (h *fakeHost) step(name string) error {
	h.steps = append(h.steps, name)
	return h.fail[name]
}

func (h *fakeHost) ChooseInstance(_ context.Context, setUp bool) (client.Instance, error) {
	if setUp {
		return h.instance, h.step("the repository's instance")
	}
	return h.instance, h.step("instance")
}

func (h *fakeHost) SignIn(context.Context, client.Instance) error {
	return h.step("sign in")
}

func (h *fakeHost) ChooseBoard(context.Context) (string, error) {
	return "GJ", h.step("board")
}

func (h *fakeHost) ChooseProducts(_ context.Context, found, suggested []string) ([]string, error) {
	h.found = found
	if h.products == nil {
		h.products = suggested
	}
	return h.products, h.step("products")
}

func (h *fakeHost) MissingEnrollment(context.Context, string) (*client.EnrollmentLimits, error) {
	return h.limits, h.step("credential?")
}

func (h *fakeHost) Confirm(_ context.Context, preview InitPreview) error {
	h.preview = preview.Files.Preview()
	if _, written := h.repo.files()[ConfigPath]; written && !preview.Files.Empty() {
		h.repo.Error("files were written before the preview was confirmed")
	}
	return h.step("confirm")
}

func (h *fakeHost) Write(plan Plan) (Plan, []string, error) {
	return plan, nil, errors.Join(h.step("write"), plan.Apply())
}

func (h *fakeHost) CreateEnrollment(_ context.Context, board string, limits client.EnrollmentLimits) error {
	if limits != *h.limits {
		h.repo.Errorf("limits = %+v", limits)
	}
	h.limits = nil
	return h.step("create credential for " + board)
}

func newInit(t *testing.T) (InitRequest, *fakeHost) {
	t.Helper()
	templates, err := Templates()
	if err != nil {
		t.Fatal(err)
	}
	repo := newTestRepo(t)
	return InitRequest{Dir: repo.dir, Templates: templates, Version: testVersion}, &fakeHost{
		repo:     repo,
		instance: client.Instance{Address: "http://localhost:7744", UID: "u1", Name: "Home"},
		limits:   &client.EnrollmentLimits{LifetimeSeconds: 60, MaxUses: 5},
		fail:     map[string]error{},
	}
}

func (h *fakeHost) wantSteps(want ...string) {
	h.repo.Helper()
	if !slices.Equal(h.steps, want) {
		h.repo.Errorf("steps = %q\nwant %q", h.steps, want)
	}
	h.steps = nil
}

func TestInitSetsUpARepositoryOnce(t *testing.T) {
	request, host := newInit(t)
	result, err := request.Run(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	host.wantSteps("instance", "sign in", "board", "products", "credential?", "confirm", "write", "create credential for GJ")
	want := Config{Board: "GJ", Instance: "Home", InstanceUID: "u1", Address: "http://localhost:7744", Agents: []string{"claude"}, IntegrationVersion: testVersion}
	if got, found, err := ReadConfig(request.Dir); err != nil || !found || got.Board != want.Board || got.InstanceUID != want.InstanceUID ||
		got.Address != want.Address || !slices.Equal(got.Agents, want.Agents) || got.IntegrationVersion != want.IntegrationVersion {
		t.Errorf("config = %+v, %v, %v", got, found, err)
	}
	if result.SetUp || !result.Enrolled || result.Files.Empty() || !strings.Contains(host.preview, ConfigPath) {
		t.Errorf("result = %+v, preview %s", result, host.preview)
	}

	before := host.repo.files()
	request.Board, request.Products, request.Version = "GJ", []string{"claude"}, "2.0.0"
	result, err = request.Run(t.Context(), host)
	if err != nil || !result.SetUp || result.Enrolled || !result.Files.Empty() {
		t.Errorf("again = %+v, %v", result, err)
	}
	host.wantSteps("the repository's instance", "sign in", "credential?")

	host.limits = &client.EnrollmentLimits{MaxUses: 1}
	if result, err = request.Run(t.Context(), host); err != nil || !result.Enrolled {
		t.Errorf("on another machine = %+v, %v", result, err)
	}
	host.wantSteps("the repository's instance", "sign in", "credential?", "confirm", "create credential for GJ")
	if !maps.Equal(host.repo.files(), before) {
		t.Error("the files of a repository that is set up were changed")
	}
}

func TestInitKeepsACredentialThatWorks(t *testing.T) {
	request, host := newInit(t)
	host.limits = nil
	request.Products = []string{GenericProduct}
	if result, err := request.Run(t.Context(), host); err != nil || result.Enrolled {
		t.Errorf("result = %+v, %v", result, err)
	}
	host.wantSteps("instance", "sign in", "board", "credential?", "confirm", "write")
	if files := host.repo.files(); files["AGENTS.md"] == "" || files["CLAUDE.md"] != "" {
		t.Errorf("files = %q", slices.Sorted(maps.Keys(files)))
	}
}

func TestInitWritesNothingWhenAStepBeforeFails(t *testing.T) {
	for _, step := range []string{"instance", "sign in", "board", "products", "credential?", "confirm"} {
		request, host := newInit(t)
		stopped := errors.New("stopped")
		host.fail[step] = stopped
		if _, err := request.Run(t.Context(), host); !errors.Is(err, stopped) || host.steps[len(host.steps)-1] != step {
			t.Errorf("%s: %v after %q", step, err, host.steps)
		}
		if files := host.repo.files(); len(files) != 0 {
			t.Errorf("%s: wrote %q", step, files)
		}
	}
}

func TestInitAgainAfterTheCredentialWasRejected(t *testing.T) {
	request, host := newInit(t)
	host.fail["create credential for GJ"] = errors.New("rejected")
	if _, err := request.Run(t.Context(), host); err == nil {
		t.Fatal("no error")
	}
	host.fail, host.steps, host.limits = nil, nil, &client.EnrollmentLimits{MaxUses: 1}
	if result, err := request.Run(t.Context(), host); err != nil || !result.Enrolled {
		t.Errorf("again = %+v, %v", result, err)
	}
	host.wantSteps("the repository's instance", "sign in", "credential?", "confirm", "create credential for GJ")
}

func TestInitRefusesToLinkARepositoryDifferently(t *testing.T) {
	for name, change := range map[string]func(*InitRequest, *fakeHost){
		"already set up with board GJ;":                  func(r *InitRequest, _ *fakeHost) { r.Board = "AB" },
		"already set up with the agent products claude;": func(r *InitRequest, _ *fakeHost) { r.Products = []string{ClaudeProduct, GenericProduct} },
		"already set up with instance Home;":             func(_ *InitRequest, h *fakeHost) { h.instance.UID = "u2" },
	} {
		request, host := newInit(t)
		if _, err := request.Run(t.Context(), host); err != nil {
			t.Fatal(err)
		}
		before := host.repo.files()
		host.steps = nil
		change(&request, host)
		_, err := request.Run(t.Context(), host)
		if contract.CodeOf(err) != contract.Conflict || !strings.Contains(err.Error(), name) || slices.Contains(host.steps, "sign in") {
			t.Errorf("%s: %v after %q", name, err, host.steps)
		}
		if !maps.Equal(host.repo.files(), before) {
			t.Errorf("%s: files were changed", name)
		}
	}
}

func TestInitSuggestsTheProductsOfTheRepository(t *testing.T) {
	for _, tc := range []struct{ found, want []string }{
		{nil, []string{ClaudeProduct}},
		{[]string{"CLAUDE.md"}, []string{ClaudeProduct}},
		{[]string{"AGENTS.md"}, []string{GenericProduct}},
		{[]string{".github/copilot-instructions.md", "GEMINI.md"}, []string{GenericProduct}},
		{[]string{"CLAUDE.md", "GEMINI.md"}, []string{ClaudeProduct, GenericProduct}},
	} {
		request, host := newInit(t)
		for _, name := range tc.found {
			host.repo.write(name, "mine\n")
		}
		if _, err := request.Run(t.Context(), host); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(host.products, tc.want) || !slices.Equal(host.found, tc.found) {
			t.Errorf("%q: suggested %q, found %q", tc.found, host.products, host.found)
		}
	}
}

func TestParseProducts(t *testing.T) {
	for text, want := range map[string]string{
		"claude": "claude", " Other , claude,other": "claude,other", "generic": "other",
		"": "", "codex": "", "claude,": "",
	} {
		got, err := ParseProducts(text)
		if want == "" {
			if contract.CodeOf(err) != contract.InvalidInput {
				t.Errorf("%q = %q, %v", text, got, err)
			}
			continue
		}
		if err != nil || ProductList(got) != want {
			t.Errorf("%q = %q, %v; want %s", text, got, err, want)
		}
	}
}

func TestInstalledFiles(t *testing.T) {
	request, host := newInit(t)
	if got, err := InstalledFiles(request.Dir); err != nil || len(got) != 0 {
		t.Errorf("before = %q, %v", got, err)
	}
	host.repo.write(ConfigPath, `{"files":[".jobboard/a.sh","../out","b:c"],"sections":{"CLAUDE.md":"x",".git/config":"x"}}`)
	if got, err := InstalledFiles(request.Dir); err != nil || !slices.Equal(got, []string{".jobboard/a.sh", ConfigPath, "CLAUDE.md"}) {
		t.Errorf("files = %q, %v", got, err)
	}
}
