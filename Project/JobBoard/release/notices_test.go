package release_test

import (
	"cmp"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

const (
	licenseFile    = "LICENSE"
	noticesFile    = "THIRD-PARTY-NOTICES.txt"
	updateVariable = "JOBBOARD_UPDATE_NOTICES"
	noticesIntro   = `Third-party notices

The jobboard program contains the third-party software listed below, each under
its own licence. This file is generated: Document/Releasing.md says how.
`
	listFormat = `{{if .Standard}}{{else if .Module.Main}}main|||{{.Dir}}
{{else}}{{.Module.Path}}|{{.Module.Version}}|{{.Module.Dir}}|{{.Dir}}
{{end}}`
)

var (
	releaseTargets  = []string{"windows/amd64", "windows/arm64", "darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"}
	licenceFileName = regexp.MustCompile(`(?i)^(licen[sc]e|copying|copyright|notice|patents|unlicense)([-._].*)?$`)
	vendoredRow     = regexp.MustCompile("(?m)^\\| `assets/[^|]+\\| ([^| ]+) \\| ([^| ]+) \\|[^|]+\\| \\[[^]]+\\]\\(([^)]+)\\)")
	noticeHeading   = regexp.MustCompile(`(?m)^={80}\n(\S.*) (\S+)\n={80}$`)
	headerNotices   = map[string][]string{
		"github.com/lucasb-eyer/go-colorful": {"okhsl.go"},
		"github.com/zalando/go-keyring":      {"keyring_darwin.go"},
	}
)

type component struct {
	name, version string
	texts         []noticeText
}

type noticeText struct {
	file, body string
}

func TestThirdPartyNoticesMatchTheProgram(t *testing.T) {
	t.Parallel()
	components := builtComponents(t)
	want := renderNotices(components)
	path := filepath.Join(repositoryRoot(t), noticesFile)
	if os.Getenv(updateVariable) != "" {
		writeFile(t, path, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := normalised(string(data))
	for _, problem := range compareComponents(components, got) {
		t.Error(problem)
	}
	if !t.Failed() && got != want {
		t.Errorf("a licence text in %s is not the one of the dependency", noticesFile)
	}
	if t.Failed() {
		t.Logf("to regenerate %s, run: %s=1 go test ./release -run TestThirdPartyNotices -count=1", noticesFile, updateVariable)
	}
}

func TestThirdPartyNoticesReportAMissingOrOtherVersion(t *testing.T) {
	t.Parallel()
	text := []noticeText{{"LICENSE", "text"}}
	built := []component{{"example.com/a", "v1.0.0", text}, {"example.com/b", "v2.0.0", text}}
	for name, tc := range map[string]struct {
		listed []component
		want   []string
	}{
		"same":          {built, nil},
		"missing":       {built[:1], []string{"example.com/b v2.0.0 is missing"}},
		"other version": {[]component{built[0], {"example.com/b", "v1.9.0", text}}, []string{"example.com/b v2.0.0 is listed as v1.9.0"}},
		"not built":     {append(slices.Clone(built), component{"example.com/c", "v3.0.0", text}), []string{"example.com/c is not in the program"}},
	} {
		if got := compareComponents(built, renderNotices(tc.listed)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestLicenseIsMIT(t *testing.T) {
	t.Parallel()
	license := normalised(readFile(t, filepath.Join(repositoryRoot(t), licenseFile)))
	if !strings.HasPrefix(license, "MIT License\n\nCopyright (c) 2026 DevlynTheDev\n\nPermission is hereby granted, free of charge,") {
		t.Errorf("%s starts with %.120q", licenseFile, license)
	}
}

func compareComponents(built []component, notices string) []string {
	listed := map[string]string{}
	for _, heading := range noticeHeading.FindAllStringSubmatch(notices, -1) {
		listed[heading[1]] = heading[2]
	}
	var problems []string
	for _, c := range built {
		switch version, found := listed[c.name]; {
		case !found:
			problems = append(problems, fmt.Sprintf("%s %s is missing", c.name, c.version))
		case version != c.version:
			problems = append(problems, fmt.Sprintf("%s %s is listed as %s", c.name, c.version, version))
		}
		delete(listed, c.name)
	}
	for _, name := range slices.Sorted(maps.Keys(listed)) {
		problems = append(problems, name+" is not in the program")
	}
	return problems
}

func renderNotices(components []component) string {
	var out strings.Builder
	out.WriteString(noticesIntro)
	for _, c := range components {
		rule := strings.Repeat("=", 80)
		fmt.Fprintf(&out, "\n%s\n%s %s\n%s\n", rule, c.name, c.version, rule)
		for _, text := range c.texts {
			fmt.Fprintf(&out, "\n--- %s ---\n\n%s\n", text.file, text.body)
		}
	}
	return out.String()
}

func builtComponents(t *testing.T) []component {
	t.Helper()
	module := filepath.Join(repositoryRoot(t), "Project", "JobBoard")
	readFile(t, filepath.Join(module, "go.mod"))
	goRoot := goOutput(t, module, nil, "env", "GOROOT")
	components := []component{{
		name:    "Go standard library",
		version: "go" + goOutput(t, module, nil, "list", "-m", "-f", "{{.GoVersion}}"),
		texts:   licenceTexts(t, goRoot, []string{goRoot}),
	}}

	type builtModule struct {
		version, dir string
		packages     []string
	}
	modules := map[string]*builtModule{}
	for line := range strings.Lines(listTargets(t, module)) {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) != 4 {
			continue
		}
		if fields[0] == "main" {
			trackFolder(t, fields[3])
			continue
		}
		if modules[fields[0]] == nil {
			modules[fields[0]] = &builtModule{version: fields[1], dir: fields[2]}
		}
		modules[fields[0]].packages = append(modules[fields[0]].packages, fields[3])
	}
	for _, name := range slices.Sorted(maps.Keys(modules)) {
		m := modules[name]
		texts := licenceTexts(t, m.dir, m.packages)
		if len(texts) == 0 {
			t.Errorf("%s %s has no licence file", name, m.version)
		}
		for _, file := range headerNotices[name] {
			texts = append(texts, noticeText{file, headerComment(t, filepath.Join(m.dir, file))})
		}
		components = append(components, component{name, m.version, texts})
	}
	return append(components, vendoredAssets(t, filepath.Join(module, "internal", "web"))...)
}

func listTargets(t *testing.T, module string) string {
	t.Helper()
	outputs := make([]string, len(releaseTargets))
	var wait sync.WaitGroup
	for i, target := range releaseTargets {
		goos, goarch, _ := strings.Cut(target, "/")
		wait.Go(func() {
			out, err := goCommand(module, []string{"CGO_ENABLED=0", "GOOS=" + goos, "GOARCH=" + goarch}, "list", "-deps", "-f", listFormat, "./cmd/jobboard").Output()
			if err != nil {
				t.Errorf("go list for %s: %v", target, err)
			}
			outputs[i] = string(out)
		})
	}
	wait.Wait()
	if t.Failed() {
		t.FailNow()
	}
	return strings.Join(outputs, "")
}

func goCommand(dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

func goOutput(t *testing.T, dir string, env []string, args ...string) string {
	t.Helper()
	out, err := goCommand(dir, env, args...).Output()
	if err != nil {
		t.Fatalf("go %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func trackFolder(t *testing.T, dir string) {
	t.Helper()
	folder, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := folder.Close(); err != nil {
		t.Fatal(err)
	}
}

func licenceTexts(t *testing.T, root string, packages []string) []noticeText {
	t.Helper()
	folders := map[string]bool{root: true}
	for _, dir := range packages {
		for ; len(dir) > len(root); dir = filepath.Dir(dir) {
			folders[dir] = true
		}
	}
	var texts []noticeText
	for dir := range folders {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !isLicenceFile(entry) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			name, err := filepath.Rel(root, path)
			if err != nil {
				t.Fatal(err)
			}
			texts = append(texts, noticeText{filepath.ToSlash(name), licenceBody(t, path)})
		}
	}
	slices.SortFunc(texts, func(a, b noticeText) int {
		return cmp.Or(cmp.Compare(strings.Count(a.file, "/"), strings.Count(b.file, "/")), cmp.Compare(a.file, b.file))
	})
	return texts
}

func isLicenceFile(entry fs.DirEntry) bool {
	return !entry.IsDir() && licenceFileName.MatchString(entry.Name()) && filepath.Ext(entry.Name()) != ".go"
}

func headerComment(t *testing.T, path string) string {
	t.Helper()
	var lines []string
	for line := range strings.Lines(normalised(readFile(t, path))) {
		text, isComment := strings.CutPrefix(strings.TrimRight(line, "\n"), "//")
		if !isComment {
			break
		}
		lines = append(lines, strings.TrimPrefix(text, " "))
	}
	if !strings.Contains(strings.Join(lines, "\n"), "Copyright") {
		t.Errorf("%s does not start with a copyright notice", path)
	}
	return strings.Join(lines, "\n")
}

func vendoredAssets(t *testing.T, web string) []component {
	t.Helper()
	var components []component
	for _, row := range vendoredRow.FindAllStringSubmatch(readFile(t, filepath.Join(web, "VENDORED.md")), -1) {
		body := licenceBody(t, filepath.Join(web, filepath.FromSlash(row[3])))
		components = append(components, component{row[1], row[2], []noticeText{{"LICENSE", body}}})
	}
	scripts, err := filepath.Glob(filepath.Join(web, "assets", "*.min.js"))
	if err != nil || len(scripts) == 0 || len(components) != len(scripts) {
		t.Errorf("VENDORED.md describes %d of the %d embedded scripts (%v)", len(components), len(scripts), err)
	}
	return components
}

func licenceBody(t *testing.T, path string) string {
	t.Helper()
	return strings.Trim(normalised(readFile(t, path)), "\n")
}

func normalised(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}
